package agenthub

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	stderrors "errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"time"

	"github.com/oekit/concurrency/async"
	"github.com/oekit/logx"
	"github.com/oekit/pkg/errors"
	"github.com/zy84338719/ikuai-agent/agentrpc"
	agent "github.com/zy84338719/ikuai-agent/agentrpc/kitex_gen/agent"
	ikuaiapi "github.com/zy84338719/ikuai-api"
	"github.com/zy84338719/ikuai-tools-service/internal/ikuai"
	"github.com/zy84338719/ikuai-tools-service/internal/repo/db"
	"github.com/zy84338719/ikuai-tools-service/internal/repo/db/model"
	"gorm.io/gorm"
)

// TelemetryEvent is pushed to SSE subscribers whenever an Agent reports fresh telemetry.
type TelemetryEvent struct {
	RouterName string                 `json:"router_name"`
	AgentID    string                 `json:"agent_id"`
	Backfill   bool                   `json:"backfill"`
	Sample     *model.TelemetrySample `json:"sample"`
}

type pendingCall struct {
	ch chan *agent.RPCResponse
}

type liveSession struct {
	agentID        string
	routerName     string
	secretKey      string
	localMode      agent.PermissionMode
	effectiveMode  agent.PermissionMode
	sendMu         sync.Mutex
	stream         agent.AgentGatewayService_ConnectServer
	lastViewerHint time.Time
}

// Hub implements CloudWeGo Kitex AgentGatewayService and serves as the central
// router/gateway for cross-network ikuai-agent connections.
type Hub struct {
	defaultIntervalSec int
	viewerIntervalSec  int
	rpcTimeout         time.Duration
	logger             logx.Logger

	mu       sync.RWMutex
	sessions map[string]*liveSession                     // agentID -> live session
	byRouter map[string]string                           // routerName -> agentID
	pending  map[string]*pendingCall                     // reqID -> response waiter
	subs     map[string]map[chan TelemetryEvent]struct{} // routerName -> subscribers
}

// New creates a Hub and wires it into ikuai.SetAgentDispatcher.
func New(defaultIntervalSec, viewerIntervalSec, rpcTimeoutSec int) *Hub {
	if defaultIntervalSec <= 0 {
		defaultIntervalSec = 15
	}
	if viewerIntervalSec <= 0 {
		viewerIntervalSec = 5
	}
	if rpcTimeoutSec <= 0 {
		rpcTimeoutSec = 20
	}
	h := &Hub{
		defaultIntervalSec: defaultIntervalSec,
		viewerIntervalSec:  viewerIntervalSec,
		rpcTimeout:         time.Duration(rpcTimeoutSec) * time.Second,
		logger:             logx.NewStdLogger("ikuai-agent-hub", logx.WithStdLevel(logx.LevelInfo)),
		sessions:           make(map[string]*liveSession),
		byRouter:           make(map[string]string),
		pending:            make(map[string]*pendingCall),
		subs:               make(map[string]map[chan TelemetryEvent]struct{}),
	}
	ikuai.SetAgentDispatcher(h)
	return h
}

// Connect handles one long-lived Kitex bidirectional stream from an ikuai-agent.
func (h *Hub) Connect(stream agent.AgentGatewayService_ConnectServer) error {
	first, err := stream.Recv()
	if err != nil {
		return errors.Wrap(err, "agent stream initial recv")
	}
	reg := first.GetRegister()
	if reg == nil {
		_ = stream.Send(&agent.ServerEnvelope{
			Payload: &agent.ServerEnvelope_Ack{
				Ack: &agent.RegisterAck{Ok: false, Msg: "first frame must be AgentRegister"},
			},
		})
		return errors.New("missing AgentRegister frame")
	}

	ag, plainSecret, isNew, err := h.authenticateOrEnroll(stream.Context(), reg)
	if err != nil {
		h.logger.Warn("agent register rejected", "hostname", reg.Hostname, "router", reg.RouterName, "err", err)
		_ = stream.Send(&agent.ServerEnvelope{
			Payload: &agent.ServerEnvelope_Ack{
				Ack: &agent.RegisterAck{Ok: false, Msg: err.Error()},
			},
		})
		return err
	}

	localMode := agentrpc.NormalizePermission(reg.PermissionMode, agent.PermissionMode_PERMISSION_MODE_REPORT_ONLY)
	serverMode := agentrpc.NormalizePermission(agentrpc.PermissionModeFromString(ag.PermissionMode), agent.PermissionMode_PERMISSION_MODE_READ_PROXY)
	effMode := agentrpc.EffectivePermission(localMode, serverMode)

	sess := &liveSession{
		agentID:       ag.ID,
		routerName:    ag.RouterName,
		secretKey:     plainSecret,
		localMode:     localMode,
		effectiveMode: effMode,
		stream:        stream,
	}

	// Replace any stale session for the same agentID.
	h.mu.Lock()
	old := h.sessions[ag.ID]
	h.sessions[ag.ID] = sess
	h.byRouter[ag.RouterName] = ag.ID
	h.mu.Unlock()
	if old != nil && old != sess {
		_ = old.stream.Close()
	}
	if gdb := db.GetDB(); gdb != nil && ag.RouterName != "" {
		gdb.WithContext(stream.Context()).Model(&model.Router{}).
			Where("name = ?", ag.RouterName).
			Updates(map[string]any{"last_status": "online", "last_seen_at": time.Now()})
	}

	defer func() {
		h.mu.Lock()
		if cur := h.sessions[ag.ID]; cur == sess {
			delete(h.sessions, ag.ID)
			if h.byRouter[ag.RouterName] == ag.ID {
				delete(h.byRouter, ag.RouterName)
			}
		}
		h.mu.Unlock()
		if gdb := db.GetDB(); gdb != nil && ag.RouterName != "" && !h.IsAgentOnline(ag.ID) {
			gdb.Model(&model.Router{}).
				Where("name = ?", ag.RouterName).
				Updates(map[string]any{"last_status": "offline", "updated_at": time.Now()})
		}
		if gdb := db.GetDB(); gdb != nil {
			gdb.Model(&model.Agent{}).Where("id = ?", ag.ID).Updates(map[string]any{
				"router_online": false,
				"updated_at":    time.Now(),
			})
			gdb.Model(&model.Router{}).Where("name = ?", ag.RouterName).Updates(map[string]any{
				"last_status": "offline",
				"updated_at":  time.Now(),
			})
		}
		h.logger.Info("agent disconnected", "agent_id", ag.ID, "router", ag.RouterName)
	}()

	ackSecret := ""
	if isNew {
		ackSecret = plainSecret
	}
	if err := sess.send(&agent.ServerEnvelope{
		Payload: &agent.ServerEnvelope_Ack{
			Ack: &agent.RegisterAck{
				Ok:                  true,
				Msg:                 "registered",
				AgentId:             ag.ID,
				RouterId:            ag.RouterName,
				SecretKey:           ackSecret,
				ReportIntervalSec:   int32(ag.ReportIntervalSec),
				EffectivePermission: effMode,
			},
		},
	}); err != nil {
		return errors.Wrap(err, "send register ack")
	}

	h.logger.Info("agent connected",
		"agent_id", ag.ID,
		"router", ag.RouterName,
		"hostname", ag.Hostname,
		"local_mode", agentrpc.PermissionModeString(localMode),
		"effective_mode", agentrpc.PermissionModeString(effMode),
		"is_new", isNew,
	)

	for {
		env, err := stream.Recv()
		if err != nil {
			if stderrors.Is(err, io.EOF) {
				return nil
			}
			return err
		}
		switch p := env.GetPayload().(type) {
		case *agent.AgentEnvelope_Telemetry:
			h.handleTelemetry(stream.Context(), sess, p.Telemetry)
		case *agent.AgentEnvelope_Heartbeat:
			h.handleHeartbeat(stream.Context(), sess, p.Heartbeat)
		case *agent.AgentEnvelope_RpcResp:
			h.handleRPCResponse(p.RpcResp)
		}
	}
}

func (s *liveSession) send(env *agent.ServerEnvelope) error {
	s.sendMu.Lock()
	defer s.sendMu.Unlock()
	return s.stream.Send(env)
}

func (h *Hub) authenticateOrEnroll(ctx context.Context, reg *agent.AgentRegister) (*model.Agent, string, bool, error) {
	gdb := db.GetDB()
	if gdb == nil {
		return nil, "", false, errors.New("database not initialized")
	}

	// Case 1: Reconnect with existing agent_id + HMAC signature.
	if strings.TrimSpace(reg.AgentId) != "" {
		var ag model.Agent
		if err := gdb.WithContext(ctx).Where("id = ?", reg.AgentId).First(&ag).Error; err != nil {
			return nil, "", false, fmt.Errorf("unknown agent_id %q", reg.AgentId)
		}
		secret, err := ag.PlainSecret()
		if err != nil {
			return nil, "", false, errors.Wrap(err, "decrypt agent secret")
		}
		if !agentrpc.VerifyRegister(secret, reg, time.Now().Unix(), 300) {
			return nil, "", false, errors.New("invalid agent register HMAC signature")
		}
		if reg.Seq > 0 && ag.LastSeq > 0 && reg.Seq < ag.LastSeq {
			return nil, "", false, fmt.Errorf("replayed register seq %d < %d", reg.Seq, ag.LastSeq)
		}
		now := time.Now()
		localStr := agentrpc.PermissionModeString(agentrpc.NormalizePermission(reg.PermissionMode, agent.PermissionMode_PERMISSION_MODE_REPORT_ONLY))
		serverMode := agentrpc.NormalizePermission(agentrpc.PermissionModeFromString(ag.PermissionMode), agent.PermissionMode_PERMISSION_MODE_READ_PROXY)
		effStr := agentrpc.PermissionModeString(agentrpc.EffectivePermission(reg.PermissionMode, serverMode))
		updates := map[string]any{
			"hostname":              reg.Hostname,
			"version":               reg.Version,
			"local_permission_mode": localStr,
			"effective_permission":  effStr,
			"last_seq":              reg.Seq,
			"last_seen_at":          now,
			"updated_at":            now,
		}
		if err := gdb.WithContext(ctx).Model(&ag).Updates(updates).Error; err != nil {
			return nil, "", false, err
		}
		ag.Hostname = reg.Hostname
		ag.Version = reg.Version
		ag.LocalPermissionMode = localStr
		ag.EffectivePermission = effStr
		return &ag, secret, false, nil
	}

	// Case 2: First-time pairing using a one-time EnrollmentToken.
	enrollTok := strings.TrimSpace(reg.EnrollmentToken)
	if enrollTok == "" {
		return nil, "", false, errors.New("enrollment_token or signed agent_id required")
	}
	tokHash := sha256Hex(enrollTok)

	var createdAgent *model.Agent
	var plainSecret string

	err := gdb.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var rec model.AgentEnrollmentToken
		if err := tx.Where("token_hash = ?", tokHash).First(&rec).Error; err != nil {
			return errors.New("invalid enrollment token")
		}
		if rec.UsedAt != nil {
			return errors.New("enrollment token already used")
		}
		if !rec.ExpiresAt.IsZero() && time.Now().After(rec.ExpiresAt) {
			return errors.New("enrollment token expired")
		}

		agentID := "ag_" + randomHex(8)
		routerName := strings.TrimSpace(reg.RouterName)
		if routerName == "" {
			routerName = strings.TrimSpace(rec.Name)
		}
		if routerName == "" {
			routerName = "agent-" + agentID[3:9]
		}
		// Ensure unique router_name if an existing router has the same name.
		var dupCount int64
		tx.Model(&model.Router{}).Where("name = ?", routerName).Count(&dupCount)
		if dupCount > 0 {
			routerName = fmt.Sprintf("%s-%s", routerName, agentID[3:7])
		}

		plainSecret = randomHex(32)
		ag := &model.Agent{
			ID:                agentID,
			RouterName:        routerName,
			Hostname:          reg.Hostname,
			Version:           reg.Version,
			PermissionMode:    rec.PermissionMode,
			ReportIntervalSec: h.defaultIntervalSec,
			LastSeq:           reg.Seq,
			LastSeenAt:        time.Now(),
		}
		if ag.PermissionMode == "" {
			ag.PermissionMode = "read_proxy"
		}
		localStr := agentrpc.PermissionModeString(agentrpc.NormalizePermission(reg.PermissionMode, agent.PermissionMode_PERMISSION_MODE_REPORT_ONLY))
		effStr := agentrpc.PermissionModeString(agentrpc.EffectivePermission(reg.PermissionMode, agentrpc.PermissionModeFromString(ag.PermissionMode)))
		ag.LocalPermissionMode = localStr
		ag.EffectivePermission = effStr
		if err := ag.SetSecret(plainSecret); err != nil {
			return err
		}

		rt := &model.Router{
			Name:          routerName,
			Mode:          model.RouterModeAgent,
			AgentID:       agentID,
			Comment:       strings.TrimSpace(rec.RouterComment),
			Status:        1,
			LastStatus:    "online",
			LastSeenAt:    time.Now(),
			RouterVersion: reg.RouterVersion,
		}
		if err := tx.Create(rt).Error; err != nil {
			return err
		}
		ag.RouterID = rt.ID
		if err := tx.Create(ag).Error; err != nil {
			return err
		}

		now := time.Now()
		if err := tx.Model(&rec).Updates(map[string]any{
			"used_at":          &now,
			"used_by_agent_id": agentID,
		}).Error; err != nil {
			return err
		}
		createdAgent = ag
		return nil
	})
	if err != nil {
		return nil, "", false, err
	}

	// Register an Agent-backed Manager in the live Router Registry immediately.
	ikuai.GetRegistry().Add(createdAgent.RouterName, ikuai.BuildAgentManager(createdAgent.RouterName, createdAgent.ID))
	return createdAgent, plainSecret, true, nil
}

func (h *Hub) handleTelemetry(ctx context.Context, sess *liveSession, batch *agent.TelemetryBatch) {
	samples, err := agentrpc.DecodeTelemetryBatch(batch)
	if err != nil {
		h.logger.Warn("decode telemetry batch failed", "agent_id", sess.agentID, "err", err)
		return
	}
	gdb := db.GetDB()
	if gdb == nil || len(samples) == 0 {
		return
	}
	now := time.Now()
	rows := make([]*model.TelemetrySample, 0, len(samples))
	for _, s := range samples {
		ts := now
		if s.CollectedAtUnix > 0 {
			ts = time.Unix(s.CollectedAtUnix, 0)
		}
		row := &model.TelemetrySample{
			RouterName:         sess.routerName,
			AgentID:            sess.agentID,
			CollectedAt:        ts,
			IsBackfill:         batch.IsBackfill,
			SystemJSON:         s.SystemJson,
			ResourcesJSON:      s.ResourcesJson,
			InterfacesJSON:     s.InterfacesJson,
			ClientsSummaryJSON: s.ClientsSummaryJson,
			TopClientsJSON:     s.TopClientsJson,
			ProtocolsJSON:      s.ProtocolsJson,
			NoticesJSON:        s.NoticesJson,
			HomepageJSON:       s.HomepageJson,
			HealthScoreJSON:    s.HealthScoreJson,
		}
		rows = append(rows, row)
	}
	if err := gdb.WithContext(ctx).Create(&rows).Error; err != nil {
		h.logger.Warn("persist telemetry samples failed", "router", sess.routerName, "err", err)
		return
	}

	latest := rows[len(rows)-1]
	rVer := ""
	if len(samples) > 0 {
		rVer = samples[len(samples)-1].RouterVersion
	}
	rtUpdates := map[string]any{
		"last_status":  "online",
		"last_seen_at": now,
		"updated_at":   now,
	}
	if rVer != "" {
		rtUpdates["router_version"] = rVer
	}
	gdb.Model(&model.Router{}).Where("name = ?", sess.routerName).Updates(rtUpdates)
	gdb.Model(&model.Agent{}).Where("id = ?", sess.agentID).Updates(map[string]any{
		"last_seq":     batch.Seq,
		"last_seen_at": now,
		"updated_at":   now,
	})

	if !batch.IsBackfill {
		h.broadcast(sess.routerName, TelemetryEvent{
			RouterName: sess.routerName,
			AgentID:    sess.agentID,
			Backfill:   false,
			Sample:     latest,
		})
	}
}

func (h *Hub) handleHeartbeat(ctx context.Context, sess *liveSession, hb *agent.AgentHeartbeat) {
	if hb == nil {
		return
	}
	now := time.Now()
	if gdb := db.GetDB(); gdb != nil {
		updates := map[string]any{
			"router_online":     hb.RouterOnline,
			"router_latency_ms": hb.RouterLatencyMs,
			"buffered_reports":  int(hb.BufferedReports),
			"uptime_sec":        hb.UptimeSec,
			"last_seen_at":      now,
			"updated_at":        now,
		}
		if hb.RouterVersion != "" {
			updates["router_version"] = hb.RouterVersion
		}
		gdb.Model(&model.Agent{}).Where("id = ?", sess.agentID).Updates(updates)

		st := "online"
		if !hb.RouterOnline {
			st = "degraded"
		}
		rtUpdates := map[string]any{
			"last_status":  st,
			"last_latency": hb.RouterLatencyMs,
			"last_seen_at": now,
			"updated_at":   now,
		}
		if hb.RouterVersion != "" {
			rtUpdates["router_version"] = hb.RouterVersion
		}
		gdb.Model(&model.Router{}).Where("name = ?", sess.routerName).Updates(rtUpdates)
	}
}

func (h *Hub) handleRPCResponse(resp *agent.RPCResponse) {
	if resp == nil || resp.ReqId == "" {
		return
	}
	h.mu.RLock()
	pc, ok := h.pending[resp.ReqId]
	h.mu.RUnlock()
	if ok {
		select {
		case pc.ch <- resp:
		default:
		}
	}
}

// --- ikuai.AgentDispatcher implementation ---

func (h *Hub) IsAgentOnline(agentID string) bool {
	h.mu.RLock()
	_, ok := h.sessions[agentID]
	h.mu.RUnlock()
	return ok
}

func (h *Hub) IsRouterOnline(routerName string) bool {
	h.mu.RLock()
	agID, ok := h.byRouter[routerName]
	h.mu.RUnlock()
	if !ok {
		return false
	}
	return h.IsAgentOnline(agID)
}

func (h *Hub) CallRPC(
	ctx context.Context,
	agentID string,
	method string,
	path string,
	query map[string]string,
	body any,
	timeoutMs int32,
	dryRun bool,
) (json.RawMessage, error) {
	h.mu.RLock()
	sess := h.sessions[agentID]
	h.mu.RUnlock()
	if sess == nil {
		return nil, ikuaiapi.NewError(
			fmt.Sprintf("agent %q is offline", agentID),
			ikuaiapi.WithCode(50301),
			ikuaiapi.WithHTTPStatus(503),
		)
	}

	reqID := "rpc_" + randomHex(8)
	now := time.Now().Unix()
	if timeoutMs <= 0 {
		timeoutMs = int32(h.rpcTimeout.Milliseconds())
	}
	if timeoutMs <= 0 {
		timeoutMs = 20000
	}

	qJSON := ""
	if len(query) > 0 {
		b, _ := json.Marshal(query)
		qJSON = string(b)
	}
	bJSON := ""
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return nil, errors.Wrap(err, "marshal rpc body")
		}
		bJSON = string(b)
	}

	req := &agent.RPCRequest{
		ReqId:         reqID,
		Method:        strings.ToUpper(strings.TrimSpace(method)),
		Group:         "v4",
		Operation:     "raw",
		Path:          path,
		QueryJson:     qJSON,
		BodyJson:      bJSON,
		TimeoutMs:     timeoutMs,
		DryRun:        dryRun,
		TimestampUnix: now,
		Signature:     agentrpc.SignRPCRequest(sess.secretKey, reqID, method, "v4", "raw", path, now),
	}

	pc := &pendingCall{ch: make(chan *agent.RPCResponse, 1)}
	h.mu.Lock()
	h.pending[reqID] = pc
	h.mu.Unlock()
	defer func() {
		h.mu.Lock()
		delete(h.pending, reqID)
		h.mu.Unlock()
	}()

	if err := sess.send(&agent.ServerEnvelope{
		Payload: &agent.ServerEnvelope_RpcReq{RpcReq: req},
	}); err != nil {
		return nil, errors.Wrap(err, "send rpc to agent")
	}

	timer := time.NewTimer(time.Duration(timeoutMs)*time.Millisecond + 2*time.Second)
	defer timer.Stop()

	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-timer.C:
		return nil, ikuaiapi.NewError("agent rpc timeout", ikuaiapi.WithCode(50400), ikuaiapi.WithHTTPStatus(504))
	case resp := <-pc.ch:
		if !resp.Ok {
			st := int(resp.HttpStatus)
			if st == 0 {
				st = 502
			}
			return nil, ikuaiapi.NewError(resp.Msg, ikuaiapi.WithCode(int(resp.IkuaiCode)), ikuaiapi.WithHTTPStatus(st))
		}
		raw := json.RawMessage(resp.BodyJson)
		if len(raw) == 0 {
			return json.RawMessage(`{}`), nil
		}
		return raw, nil
	}
}

// --- Enrollment token & management helpers ---

// CreateEnrollmentToken mints a one-time pairing token valid for ttl.
func (h *Hub) CreateEnrollmentToken(ctx context.Context, name, routerComment, permissionMode string, ttl time.Duration) (string, *model.AgentEnrollmentToken, error) {
	gdb := db.GetDB()
	if gdb == nil {
		return "", nil, errors.New("database not initialized")
	}
	if ttl <= 0 {
		ttl = 24 * time.Hour
	}
	perm := agentrpc.PermissionModeString(agentrpc.PermissionModeFromString(permissionMode))
	if perm == "unspecified" {
		perm = "read_proxy"
	}
	plain := "ikag_enr_" + randomHex(20)
	rec := &model.AgentEnrollmentToken{
		Name:           strings.TrimSpace(name),
		RouterComment:  strings.TrimSpace(routerComment),
		TokenPrefix:    plain[:14],
		TokenHash:      sha256Hex(plain),
		PermissionMode: perm,
		ExpiresAt:      time.Now().Add(ttl),
	}
	if err := gdb.WithContext(ctx).Create(rec).Error; err != nil {
		return "", nil, err
	}
	return plain, rec, nil
}

// ListEnrollmentTokens returns recently created enrollment tokens (hashes omitted).
func (h *Hub) ListEnrollmentTokens(ctx context.Context) ([]model.AgentEnrollmentToken, error) {
	gdb := db.GetDB()
	var out []model.AgentEnrollmentToken
	err := gdb.WithContext(ctx).Order("id DESC").Limit(50).Find(&out).Error
	return out, err
}

// ListAgents returns all registered agents annotated with live online state.
func (h *Hub) ListAgents(ctx context.Context) ([]model.Agent, error) {
	gdb := db.GetDB()
	var list []model.Agent
	if err := gdb.WithContext(ctx).Order("created_at DESC").Find(&list).Error; err != nil {
		return nil, err
	}
	h.mu.RLock()
	defer h.mu.RUnlock()
	for i := range list {
		_, list[i].Online = h.sessions[list[i].ID]
	}
	return list, nil
}

// UpdateAgent updates server-side permission_mode, report_interval_sec, or paused
// and pushes a live ConfigUpdate down the active stream.
func (h *Hub) UpdateAgent(ctx context.Context, agentID string, permissionMode *string, intervalSec *int, paused *bool) (*model.Agent, error) {
	gdb := db.GetDB()
	var ag model.Agent
	if err := gdb.WithContext(ctx).Where("id = ?", agentID).First(&ag).Error; err != nil {
		return nil, err
	}
	updates := map[string]any{"updated_at": time.Now()}
	if permissionMode != nil {
		perm := agentrpc.PermissionModeString(agentrpc.PermissionModeFromString(*permissionMode))
		if perm == "unspecified" {
			return nil, errors.New("invalid permission_mode")
		}
		ag.PermissionMode = perm
		updates["permission_mode"] = perm
		eff := agentrpc.EffectivePermission(agentrpc.PermissionModeFromString(ag.LocalPermissionMode), agentrpc.PermissionModeFromString(perm))
		ag.EffectivePermission = agentrpc.PermissionModeString(eff)
		updates["effective_permission"] = ag.EffectivePermission
	}
	if intervalSec != nil {
		v := *intervalSec
		if v < 5 {
			v = 5
		}
		if v > 3600 {
			v = 3600
		}
		ag.ReportIntervalSec = v
		updates["report_interval_sec"] = v
	}
	if paused != nil {
		ag.Paused = *paused
		updates["paused"] = *paused
	}
	if err := gdb.WithContext(ctx).Model(&ag).Updates(updates).Error; err != nil {
		return nil, err
	}
	if err := h.pushConfig(agentID); err != nil {
		h.logger.Debug("push config skipped (agent offline)", "agent_id", agentID, "err", err)
	}
	return &ag, nil
}

// DeleteAgent unpairs an agent and closes its active stream.
func (h *Hub) DeleteAgent(ctx context.Context, agentID string) error {
	gdb := db.GetDB()
	var ag model.Agent
	if err := gdb.WithContext(ctx).Where("id = ?", agentID).First(&ag).Error; err != nil {
		return err
	}
	h.Disconnect(agentID)
	if ag.RouterName != "" {
		ikuai.GetRegistry().Remove(ag.RouterName)
		_ = gdb.WithContext(ctx).Where("name = ? AND mode = ?", ag.RouterName, model.RouterModeAgent).Delete(&model.Router{}).Error
	}
	return gdb.WithContext(ctx).Delete(&ag).Error
}

// Disconnect closes the active Kitex stream for an agent if connected.
func (h *Hub) Disconnect(agentID string) {
	h.mu.RLock()
	sess := h.sessions[agentID]
	h.mu.RUnlock()
	if sess != nil {
		_ = sess.stream.Close()
	}
}

// Subscribe registers an SSE listener for live telemetry updates of routerName
// and automatically boosts that Agent's reporting rate while viewers are active.
func (h *Hub) Subscribe(routerName string) (ch chan TelemetryEvent, unsubscribe func()) {
	c := make(chan TelemetryEvent, 8)
	h.mu.Lock()
	if h.subs[routerName] == nil {
		h.subs[routerName] = make(map[chan TelemetryEvent]struct{})
	}
	h.subs[routerName][c] = struct{}{}
	agID := h.byRouter[routerName]
	h.mu.Unlock()

	if agID != "" {
		async.GoSafe(func() {
			_ = h.pushConfig(agID)
		})
	}

	var once sync.Once
	unsubscribe = func() {
		once.Do(func() {
			h.mu.Lock()
			if m := h.subs[routerName]; m != nil {
				delete(m, c)
				if len(m) == 0 {
					delete(h.subs, routerName)
				}
			}
			curAgID := h.byRouter[routerName]
			h.mu.Unlock()
			close(c)
			if curAgID != "" {
				async.GoSafe(func() {
					_ = h.pushConfig(curAgID)
				})
			}
		})
	}
	return c, unsubscribe
}

func (h *Hub) broadcast(routerName string, ev TelemetryEvent) {
	h.mu.RLock()
	m := h.subs[routerName]
	listeners := make([]chan TelemetryEvent, 0, len(m))
	for ch := range m {
		listeners = append(listeners, ch)
	}
	h.mu.RUnlock()

	for _, ch := range listeners {
		select {
		case ch <- ev:
		default:
		}
	}
}

func (h *Hub) pushConfig(agentID string) error {
	gdb := db.GetDB()
	if gdb == nil {
		return errors.New("database not initialized")
	}
	var ag model.Agent
	if err := gdb.Where("id = ?", agentID).First(&ag).Error; err != nil {
		return err
	}
	h.mu.RLock()
	sess := h.sessions[agentID]
	viewers := len(h.subs[ag.RouterName])
	h.mu.RUnlock()
	if sess == nil {
		return errors.New("agent offline")
	}
	interval := ag.ReportIntervalSec
	if interval <= 0 {
		interval = h.defaultIntervalSec
	}
	// Boost reporting cadence when a user is actively viewing this router's live UI.
	if viewers > 0 && interval > h.viewerIntervalSec {
		interval = h.viewerIntervalSec
	}
	eff := agentrpc.EffectivePermission(sess.localMode, agentrpc.PermissionModeFromString(ag.PermissionMode))
	return sess.send(&agent.ServerEnvelope{
		Payload: &agent.ServerEnvelope_Config{
			Config: &agent.ConfigUpdate{
				ReportIntervalSec:   int32(interval),
				Paused:              ag.Paused,
				EffectivePermission: eff,
			},
		},
	})
}

// CleanupOldSamples deletes archived telemetry samples older than retentionDays.
func (h *Hub) CleanupOldSamples(ctx context.Context, retentionDays int) error {
	if retentionDays <= 0 {
		retentionDays = 7
	}
	gdb := db.GetDB()
	if gdb == nil {
		return nil
	}
	cutoff := time.Now().AddDate(0, 0, -retentionDays)
	return gdb.WithContext(ctx).Where("collected_at < ?", cutoff).Delete(&model.TelemetrySample{}).Error
}

func sha256Hex(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

func randomHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}
