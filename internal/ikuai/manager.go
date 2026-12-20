package ikuai

import (
	"context"
	"encoding/json"
	stderrors "errors"
	"fmt"
	"net/url"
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
	name         string
	mode         string // "direct" | "agent"
	agentID      string
	baseURL      string
	token        string
	client       *ikuaiapi.Client
	api          *service.APIClient
	actionClient *ikuaiapi.ActionClient
	breaker      breaker.Breaker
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

// Init seeds the registry from the legacy single-router config block if token or web credentials are set.
func Init(cfg *conf.IKuaiConfig) error {
	if cfg.Token != "" || (cfg.BaseURL != "" && cfg.Username != "" && cfg.Password != "") {
		m, err := buildDirectManager("default", cfg.BaseURL, cfg.Token, cfg.Username, cfg.Password, cfg.Insecure, cfg.Timeout)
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

func buildDirectManager(name, baseURL, token, username, password string, insecure bool, timeoutSec int) (*Manager, error) {
	baseURL = strings.TrimSpace(baseURL)
	// Guard against SSRF exotic literals while permitting LAN RFC1918 addresses.
	if err := routerURLGuard.CheckURL(baseURL); err != nil {
		return nil, fmt.Errorf("invalid router base_url: %w", err)
	}
	timeout := time.Duration(timeoutSec) * time.Second
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	var (
		client *ikuaiapi.Client
		err    error
	)
	if strings.TrimSpace(token) != "" {
		client, err = ikuaiapi.NewClient(baseURL,
			ikuaiapi.WithToken(token),
			ikuaiapi.WithTimeout(timeout),
			ikuaiapi.WithInsecureSkipVerify(insecure),
		)
		if err != nil {
			return nil, err
		}
	}
	actionClient, err := ikuaiapi.NewActionClient(baseURL,
		ikuaiapi.WithActionCredentials(username, password),
		ikuaiapi.WithActionTokenFallback(strings.TrimSpace(token)),
		ikuaiapi.WithActionTimeout(timeout),
		ikuaiapi.WithActionInsecureSkipVerify(insecure),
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
		name:         name,
		mode:         "direct",
		baseURL:      baseURL,
		token:        strings.TrimSpace(token),
		client:       client,
		actionClient: actionClient,
		breaker:      br,
	}
	if client != nil {
		m.api = service.NewAPIClient(client)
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
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, m := range r.managers {
		if m != nil {
			m.Close()
		}
	}
	r.managers = map[string]*Manager{}
	r.default_ = ""
}

func baseHost(rawURL string) string {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return ""
	}
	return u.Hostname()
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
	return m.api != nil || m.HasWebCredentials()
}

// BaseHost returns the router IP/hostname (used by VM VNC console hints).
func (m *Manager) BaseHost() string {
	if m == nil || m.actionClient == nil {
		return baseHost(m.baseURL)
	}
	return m.actionClient.BaseHost()
}

// HasWebCredentials reports whether web admin username/password are configured for /Action/login.
func (m *Manager) HasWebCredentials() bool {
	return m != nil && m.actionClient != nil && m.actionClient.HasWebCredentials()
}

// ActionCaller exposes this manager as a standardized service.ActionCaller so
// service.DockerService and service.VMService work identically in Direct and Agent modes.
func (m *Manager) ActionCaller() service.ActionCaller {
	return service.ActionCallerFunc(func(ctx context.Context, funcName, action string, param any) (json.RawMessage, error) {
		return m.SessionActionCall(ctx, funcName, action, param, false)
	})
}

// Docker returns the standardized ikuai-api DockerService bound to this router manager.
func (m *Manager) Docker() *service.DockerService {
	if m == nil {
		return nil
	}
	return service.NewDockerService(m.ActionCaller())
}

// VM returns the standardized ikuai-api VMService bound to this router manager.
func (m *Manager) VM() *service.VMService {
	if m == nil {
		return nil
	}
	return service.NewVMService(m.ActionCaller())
}

// Disk returns the standardized ikuai-api DiskService bound to this router manager.
func (m *Manager) Disk() *service.DiskService {
	if m == nil {
		return nil
	}
	return service.NewDiskService(m.ActionCaller())
}

// Admin returns the standardized ikuai-api AdminService bound to this router manager.
func (m *Manager) Admin() *service.AdminService {
	if m == nil {
		return nil
	}
	return service.NewAdminService(m.ActionCaller())
}

// Storage returns the standardized ikuai-api StorageService bound to this router manager.
func (m *Manager) Storage() *service.StorageService {
	if m == nil {
		return nil
	}
	return service.NewStorageService(m.ActionCaller())
}

// Tools returns the standardized ikuai-api ToolsService bound to this router manager.
func (m *Manager) Tools() *service.ToolsService {
	if m == nil {
		return nil
	}
	return service.NewToolsService(m.ActionCaller())
}

// NetOps returns the standardized ikuai-api NetworkOpsService bound to this router manager.
func (m *Manager) NetOps() *service.NetworkOpsService {
	if m == nil {
		return nil
	}
	return service.NewNetworkOpsService(m.ActionCaller())
}

func (m *Manager) Close() {
	if m == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if m.client != nil {
		_ = m.client.Close(ctx)
	}
	if m.actionClient != nil {
		_ = m.actionClient.Close(ctx)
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

	var (
		out           json.RawMessage
		nonBreakerErr error
	)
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
		if callErr != nil {
			var apiErr *ikuaiapi.APIError
			if stderrors.As(callErr, &apiErr) && apiErr.IsNotFound() {
				// Never trip the router-wide circuit breaker for an unsupported endpoint (404).
				nonBreakerErr = callErr
				return nil
			}
		}
		return callErr
	})
	if err != nil {
		return nil, err
	}
	if nonBreakerErr != nil {
		return nil, nonBreakerErr
	}
	return out, nil
}

// SessionActionCall invokes POST /Action/call (required for iKuai 4.0 Docker & QEMU Virtual Machine
// modules). In direct mode it authenticates via ikuaiapi.ActionClient (POST /Action/login session
// cookies with automatic re-login on code=1008). In cross-network Agent mode it proxies through
// AgentDispatcher.CallRPC and validates the returned envelope uniformly.
func (m *Manager) SessionActionCall(ctx context.Context, funcName, action string, param any, dryRun bool) (json.RawMessage, error) {
	if m == nil {
		return nil, ErrNotConnected
	}
	if param == nil {
		param = map[string]any{}
	}
	if m.mode == "agent" {
		d := getAgentDispatcher()
		if d == nil {
			return nil, fmt.Errorf("agent hub not initialized")
		}
		raw, err := d.CallRPC(ctx, m.agentID, "POST", "/Action/call", nil, map[string]any{
			"func_name": funcName,
			"action":    action,
			"param":     param,
		}, 0, dryRun)
		if err != nil || dryRun {
			return raw, err
		}
		if err := ikuaiapi.ParseActionEnvelope(raw); err != nil {
			return nil, err
		}
		return raw, nil
	}
	if dryRun {
		b, _ := json.Marshal(map[string]any{
			"dry_run":   true,
			"mode":      "direct",
			"path":      "/Action/call",
			"func_name": funcName,
			"action":    action,
			"param":     param,
		})
		return b, nil
	}
	if m.actionClient == nil {
		return nil, ErrNotConnected
	}
	var (
		raw           json.RawMessage
		nonBreakerErr error
	)
	err := m.breaker.Do(ctx, func() error {
		var callErr error
		raw, callErr = m.actionClient.CallAction(ctx, funcName, action, param)
		if callErr != nil {
			var apiErr *ikuaiapi.APIError
			if stderrors.As(callErr, &apiErr) && apiErr.IsNotFound() {
				// Never trip the router-wide circuit breaker for an unsupported endpoint (404).
				nonBreakerErr = callErr
				return nil
			}
		}
		return callErr
	})
	if err != nil {
		return nil, err
	}
	return raw, nonBreakerErr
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
	Username string
	Password string
	Insecure bool
	Timeout  int
}

// BuildFromRouter constructs a Manager from a RouterSpec.
func BuildFromRouter(s RouterSpec) (*Manager, error) {
	if s.Mode == "agent" {
		return BuildAgentManager(s.Name, s.AgentID), nil
	}
	return buildDirectManager(s.Name, s.BaseURL, s.Token, s.Username, s.Password, s.Insecure, s.Timeout)
}

func (r *Registry) LoadAll(specs []RouterSpec) {
	for _, s := range specs {
		if s.Mode == "agent" {
			r.Add(s.Name, BuildAgentManager(s.Name, s.AgentID))
			continue
		}
		if (s.Token == "" && (s.Username == "" || s.Password == "")) || s.BaseURL == "" {
			continue
		}
		m, err := BuildFromRouter(s)
		if err != nil {
			logx.Warn("skip router on load", "name", s.Name, logx.ErrKey, err)
			continue
		}
		r.Add(s.Name, m)
	}
}
