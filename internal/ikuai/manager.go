package ikuai

import (
	"context"
	"encoding/json"
	stderrors "errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/oekit/concurrency/breaker"
	"github.com/oekit/logx"
	"github.com/oekit/pkg/cache"
	"github.com/oekit/pkg/urlguard"
	ikuaiapi "github.com/zy84338719/ikuai-api"
	"github.com/zy84338719/ikuai-api/service"
	"github.com/zy84338719/ikuai-tools-service/internal/conf"
	"github.com/zy84338719/ikuai-tools-service/internal/pkg/logger"
)

var (
	ErrRouterNotFound = stderrors.New("ikuai router not found")
	ErrNotConnected   = stderrors.New("ikuai client not connected")
)

// AgentDispatcher is the bridge interface implemented by internal/agenthub so
// ikuai.Manager can transparently proxy HTTP calls over a Kitex bidi-stream.
type AgentDispatcher interface {
	CallRPC(
		ctx context.Context,
		agentID string,
		method string,
		path string,
		query map[string]string,
		body any,
		timeoutMs int32,
		dryRun bool,
	) (json.RawMessage, error)
	IsAgentOnline(agentID string) bool
}

var (
	dispatcherMu sync.RWMutex
	dispatcher   AgentDispatcher
)

// SetAgentDispatcher registers the global AgentHub dispatcher.
func SetAgentDispatcher(d AgentDispatcher) {
	dispatcherMu.Lock()
	dispatcher = d
	dispatcherMu.Unlock()
}

func getAgentDispatcher() AgentDispatcher {
	dispatcherMu.RLock()
	defer dispatcherMu.RUnlock()
	return dispatcher
}

// Manager wraps either a direct v4 SDK client or an Agent-backed router reference.
type Manager struct {
	name    string
	mode    string // "direct" | "agent"
	agentID string
	client  *ikuaiapi.Client
	api     *service.APIClient
	breaker breaker.Breaker
}

// Registry holds the set of managers, one per configured router.
type Registry struct {
	mu       sync.RWMutex
	managers map[string]*Manager
	default_ string
}

var globalRegistry = &Registry{managers: map[string]*Manager{}}

func GetRegistry() *Registry { return globalRegistry }

func Get() *Manager { return globalRegistry.Default() }

// Init seeds the registry from the legacy single-router config block if token is set.
func Init(cfg *conf.IKuaiConfig) error {
	if cfg.Token != "" {
		m, err := buildDirectManager("default", cfg.BaseURL, cfg.Token, cfg.Insecure, cfg.Timeout)
		if err != nil {
			return fmt.Errorf("init default router: %w", err)
		}
		globalRegistry.Add("default", m)
		logger.Info("iKuai default router connected", "mode", "direct")
	}
	return nil
}

var routerURLGuard = func() *urlguard.Guard {
	g, _ := urlguard.New(urlguard.WithAllowPrivate(), urlguard.WithAllowedSchemes("http", "https"))
	return g
}()

// OverviewCoalescer collapses concurrent upstream overview polls from multiple browser tabs,
// SSE streams, and AI agent tools targeting the same router within a short 300ms window.
var OverviewCoalescer = cache.NewSingleFlightCache(cache.NewLocalCache[json.RawMessage](cache.LocalConfig[json.RawMessage]{
	TTL:               300 * time.Millisecond,
	MaxSize:           128,
	NoBackgroundSweep: true,
	EvictPolicy:       cache.EvictLRU,
	CloneOnRead: func(src *json.RawMessage) *json.RawMessage {
		if src == nil {
			return nil
		}
		cp := make(json.RawMessage, len(*src))
		copy(cp, *src)
		return &cp
	},
}))

func buildDirectManager(name, baseURL, token string, insecure bool, timeoutSec int) (*Manager, error) {
	baseURL = strings.TrimSpace(baseURL)
	// Guard against SSRF exotic literals while permitting LAN RFC1918 addresses.
	if err := routerURLGuard.CheckURL(baseURL); err != nil {
		return nil, fmt.Errorf("invalid router base_url: %w", err)
	}
	timeout := time.Duration(timeoutSec) * time.Second
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	client, err := ikuaiapi.NewClient(baseURL,
		ikuaiapi.WithToken(token),
		ikuaiapi.WithTimeout(timeout),
		ikuaiapi.WithInsecureSkipVerify(insecure),
	)
	if err != nil {
		return nil, err
	}
	br := breaker.NewBreaker(
		"ikuai:"+name,
		breaker.WithConsecutiveFailures(5),
		breaker.WithCooldown(15*time.Second),
		breaker.WithProbeTimeout(20*time.Second),
	)
	m := &Manager{
		name:    name,
		mode:    "direct",
		client:  client,
		api:     service.NewAPIClient(client),
		breaker: br,
	}
	return m, nil
}

// BuildAgentManager constructs a Manager backed by a cross-network ikuai-agent.
func BuildAgentManager(name, agentID string) *Manager {
	return &Manager{
		name:    name,
		mode:    "agent",
		agentID: agentID,
	}
}

// Add registers (or replaces) a manager under the given name.
func (r *Registry) Add(name string, m *Manager) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.default_ == "" {
		r.default_ = name
	}
	r.managers[name] = m
}

func (r *Registry) Remove(name string) {
	r.mu.Lock()
	m := r.managers[name]
	delete(r.managers, name)
	if r.default_ == name {
		r.default_ = ""
		for n := range r.managers {
			r.default_ = n
			break
		}
	}
	r.mu.Unlock()
	if m != nil {
		m.Close()
	}
}

func (r *Registry) Get(name string) *Manager {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.managers[name]
}

func (r *Registry) Default() *Manager {
	r.mu.RLock()
	defer r.mu.RUnlock()
	if r.default_ == "" {
		return nil
	}
	return r.managers[r.default_]
}

func (r *Registry) Names() []string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]string, 0, len(r.managers))
	for n := range r.managers {
		out = append(out, n)
	}
	return out
}

func (r *Registry) Close() {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, m := range r.managers {
		if m != nil {
			_ = m.client.Close(ctx)
		}
	}
	r.managers = map[string]*Manager{}
	r.default_ = ""
}

// --- per-manager accessors ---

func (m *Manager) Name() string    { return m.name }
func (m *Manager) Mode() string    { return m.mode }
func (m *Manager) AgentID() string { return m.agentID }
func (m *Manager) IsAgent() bool   { return m != nil && m.mode == "agent" }

func (m *Manager) API() *service.APIClient { return m.api }
func (m *Manager) Client() *ikuaiapi.Client { return m.client }

// IsConnected reports whether this manager can currently serve API requests.
func (m *Manager) IsConnected() bool {
	if m == nil {
		return false
	}
	if m.mode == "agent" {
		if m.agentID == "" {
			return false
		}
		d := getAgentDispatcher()
		if d == nil {
			return false
		}
		return d.IsAgentOnline(m.agentID)
	}
	return m.api != nil
}

func (m *Manager) Close() {
	if m != nil && m.client != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = m.client.Close(ctx)
	}
}

// RawCall executes a v4 HTTP request transparently over Direct mode (with circuit
// breaker) or via the paired cross-network ikuai-agent bidirectional stream.
func (m *Manager) RawCall(
	ctx context.Context,
	method string,
	path string,
	params map[string]string,
	body any,
	dryRun bool,
) (json.RawMessage, error) {
	if m == nil {
		return nil, ErrNotConnected
	}
	method = strings.ToUpper(strings.TrimSpace(method))
	if method == "" {
		method = "GET"
	}

	if m.mode == "agent" {
		d := getAgentDispatcher()
		if d == nil {
			return nil, fmt.Errorf("agent hub not initialized")
		}
		return d.CallRPC(ctx, m.agentID, method, path, params, body, 0, dryRun)
	}

	if m.client == nil {
		return nil, ErrNotConnected
	}

	var out json.RawMessage
	err := m.breaker.Do(ctx, func() error {
		callCtx := ctx
		if dryRun {
			b, _ := json.Marshal(map[string]any{
				"dry_run": true,
				"mode":    "direct",
				"method":  method,
				"path":    path,
				"params":  params,
				"body":    body,
			})
			out = b
			return nil
		}
		var callErr error
		switch method {
		case "GET":
			out, callErr = m.client.Get(callCtx, path, params)
		case "POST":
			out, callErr = m.client.Post(callCtx, path, body)
		case "PUT":
			out, callErr = m.client.Put(callCtx, path, body)
		case "PATCH":
			out, callErr = m.client.Patch(callCtx, path, body)
		case "DELETE":
			out, callErr = m.client.Delete(callCtx, path, body)
		default:
			return fmt.Errorf("unsupported method %s", method)
		}
		return callErr
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// ActionCall posts a legacy /Action/call RPC request (supports both Direct & Agent).
func (m *Manager) ActionCall(ctx context.Context, funcName, action string, param any) (json.RawMessage, error) {
	if m == nil {
		return nil, ErrNotConnected
	}
	var paramRaw json.RawMessage
	if param != nil {
		b, err := json.Marshal(param)
		if err != nil {
			return nil, fmt.Errorf("marshal param: %w", err)
		}
		paramRaw = b
	}
	body := struct {
		FuncName string          `json:"func_name"`
		Action   string          `json:"action"`
		Param    json.RawMessage `json:"param"`
	}{FuncName: funcName, Action: action, Param: paramRaw}

	raw, err := m.RawCall(ctx, "POST", "/Action/call", nil, body, false)
	if err != nil {
		return nil, err
	}
	var resp struct {
		Result int             `json:"Result"`
		ErrMSG string          `json:"ErrMsg"`
		Data   json.RawMessage `json:"Data"`
	}
	if err := json.Unmarshal(raw, &resp); err != nil {
		return nil, fmt.Errorf("decode /Action/call response: %w", err)
	}
	if resp.Result != 30000 && resp.Result != 10000 {
		return nil, fmt.Errorf("/Action/call %s/%s failed: Result=%d %s", funcName, action, resp.Result, resp.ErrMSG)
	}
	return resp.Data, nil
}

// EnsureRouterByName resolves a manager by name.
func EnsureRouterByName(name string) (*Manager, error) {
	m := GetRegistry().Get(name)
	if m == nil {
		return nil, fmt.Errorf("%w: %q", ErrRouterNotFound, name)
	}
	return m, nil
}

// RouterSpec carries the fields needed to build a Manager.
type RouterSpec struct {
	Name     string
	Mode     string // "direct" | "agent"
	AgentID  string
	BaseURL  string
	Token    string
	Insecure bool
	Timeout  int
}

// BuildFromRouter constructs a Manager from a RouterSpec.
func BuildFromRouter(s RouterSpec) (*Manager, error) {
	if s.Mode == "agent" {
		return BuildAgentManager(s.Name, s.AgentID), nil
	}
	return buildDirectManager(s.Name, s.BaseURL, s.Token, s.Insecure, s.Timeout)
}

func (r *Registry) LoadAll(specs []RouterSpec) {
	for _, s := range specs {
		if s.Mode == "agent" {
			r.Add(s.Name, BuildAgentManager(s.Name, s.AgentID))
			continue
		}
		if s.Token == "" || s.BaseURL == "" {
			continue
		}
		m, err := BuildFromRouter(s)
		if err != nil {
			logx.Warn("skip router on load", "name", s.Name, "err", err)
			continue
		}
		r.Add(s.Name, m)
	}
}
