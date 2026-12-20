package handler

import (
	"context"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/google/uuid"
	"github.com/oagentkit/guardx/fence"
	"github.com/oagentkit/guardx/invoke"
	"github.com/oagentkit/guardx/toolfail"
	"github.com/oagentkit/promptx/sysprompt"
	"github.com/oekit/logx"
	"github.com/zy84338719/ikuai-api/service"
	"github.com/zy84338719/ikuai-tools-service/internal/agentcore"
	"github.com/zy84338719/ikuai-tools-service/internal/ikuai"
	"github.com/zy84338719/ikuai-tools-service/internal/pkg/resp"
	"github.com/zy84338719/ikuai-tools-service/internal/repo/db"
	"github.com/zy84338719/ikuai-tools-service/internal/repo/db/model"
	"gorm.io/gorm"
)

// ── Overview & 1h Resource Trends (Direct + Agent unified) ────────────────────

func GetOverview(ctx context.Context, c *app.RequestContext) {
	m := managerFor(c)
	if m == nil {
		return
	}
	b, err := buildOverviewPayload(ctx, m)
	if err != nil {
		handleRawError(c, err)
		return
	}
	var out map[string]any
	_ = json.Unmarshal(b, &out)
	resp.Success(c, out)
}

func buildOverviewPayload(ctx context.Context, m *ikuai.Manager) ([]byte, error) {
	if m.IsAgent() {
		gdb := db.GetDB()
		if gdb != nil {
			var latest model.TelemetrySample
			if err := gdb.Where("router_name = ?", m.Name()).Order("collected_at DESC").First(&latest).Error; err == nil {
				return assembleOverviewFromSample(m, &latest)
			}
		}
	}

	// Direct mode: fetch live endpoints via RawCall (works with breaker + dry_run).
	sysRaw, err := m.RawCall(ctx, "GET", "/monitoring/system", nil, nil, false)
	if err != nil {
		// Fallback to latest archived telemetry if router is temporarily unreachable.
		if gdb := db.GetDB(); gdb != nil {
			var latest model.TelemetrySample
			if err2 := gdb.Where("router_name = ?", m.Name()).Order("collected_at DESC").First(&latest).Error; err2 == nil {
				return assembleOverviewFromSample(m, &latest)
			}
		}
		return nil, err
	}
	resRaw, _ := fetchDirectResources(ctx, m, "hour", time.Now().Unix()-3600, time.Now().Unix())
	ifacesRaw, _ := m.RawCall(ctx, "GET", "/monitoring/interfaces-traffic", nil, nil, false)
	wanRaw, _ := m.RawCall(ctx, "GET", "/interfaces/wan-config", nil, nil, false)
	lanRaw, _ := m.RawCall(ctx, "GET", "/interfaces/lan-config", nil, nil, false)
	clientsRaw, _ := m.RawCall(ctx, "GET", "/monitoring/clients-online", map[string]string{"limit": "200"}, nil, false)
	protosRaw, _ := m.RawCall(ctx, "GET", "/monitoring/protocols", nil, nil, false)
	noticesRaw, _ := m.RawCall(ctx, "GET", "/log/notice", map[string]string{"limit": "5", "order": "desc", "order_by": "id"}, nil, false)

	sum, top := summarizeClientList(clientsRaw)
	combinedIfaces, _ := json.Marshal(map[string]any{
		"traffic": parseJSONAny(stringOrEmpty(ifacesRaw)),
		"wans":    parseJSONAny(stringOrEmpty(wanRaw)),
		"lans":    parseJSONAny(stringOrEmpty(lanRaw)),
	})
	snap := &model.TelemetrySample{
		RouterName:         m.Name(),
		CollectedAt:        time.Now(),
		SystemJSON:         stringOrEmpty(sysRaw),
		ResourcesJSON:      stringOrEmpty(resRaw),
		InterfacesJSON:     string(combinedIfaces),
		ClientsSummaryJSON: sum,
		TopClientsJSON:     top,
		ProtocolsJSON:      stringOrEmpty(protosRaw),
		NoticesJSON:        stringOrEmpty(noticesRaw),
	}
	// Archive sample so 1h trend charts work consistently for both Direct & Agent routers.
	if gdb := db.GetDB(); gdb != nil {
		cp := *snap
		cp.ID = 0
		go func(s model.TelemetrySample) {
			_ = gdb.Create(&s).Error
		}(cp)
	}
	return assembleOverviewFromSample(m, snap)
}

func fetchDirectResources(ctx context.Context, m *ikuai.Manager, rangeKey string, start, end int64) (json.RawMessage, error) {
	cpuRaw, _ := m.RawCall(ctx, "GET", "/monitoring/cpu", map[string]string{
		"datetype": rangeKey, "start_time": fmt.Sprint(start), "end_time": fmt.Sprint(end), "math": "avg",
	}, nil, false)
	_ = start
	memRaw, _ := m.RawCall(ctx, "GET", "/monitoring/memory", map[string]string{
		"datetype": rangeKey, "start_time": fmt.Sprint(start), "end_time": fmt.Sprint(end), "math": "avg",
	}, nil, false)
	tempRaw, _ := m.RawCall(ctx, "GET", "/monitoring/cputemp", map[string]string{
		"datetype": rangeKey, "start_time": fmt.Sprint(start), "end_time": fmt.Sprint(end), "math": "avg",
	}, nil, false)
	return json.Marshal(map[string]json.RawMessage{
		"cpu":    rawOrDefault(cpuRaw),
		"memory": rawOrDefault(memRaw),
		"temp":   rawOrDefault(tempRaw),
	})
}

func assembleOverviewFromSample(m *ikuai.Manager, s *model.TelemetrySample) ([]byte, error) {
	payload := map[string]any{
		"router_id":       m.Name(),
		"mode":            m.Mode(),
		"agent_id":        m.AgentID(),
		"online":          m.IsConnected(),
		"updated_at":      s.CollectedAt,
		"system":          parseJSONAny(s.SystemJSON),
		"resources":       parseJSONAny(s.ResourcesJSON),
		"interfaces":      parseJSONAny(s.InterfacesJSON),
		"clients_summary": parseJSONAny(s.ClientsSummaryJSON),
		"top_clients":     parseJSONAny(s.TopClientsJSON),
		"protocols":       parseJSONAny(s.ProtocolsJSON),
		"notices":         parseJSONAny(s.NoticesJSON),
		"homepage":        parseJSONAny(s.HomepageJSON),
		"health_score":    parseJSONAny(s.HealthScoreJSON),
	}
	return json.Marshal(payload)
}

// GetMonitorResources returns 1h CPU/memory/temp time-series (live or archived).
func GetMonitorResources(ctx context.Context, c *app.RequestContext) {
	m := managerFor(c)
	if m == nil {
		return
	}
	rangeKey := string(c.DefaultQuery("range", "hour"))
	end := time.Now().Unix()
	start := end - 3600
	if rangeKey == "day" {
		start = end - 86400
	} else if rangeKey == "week" {
		start = end - 7*86400
	}
	if !m.IsAgent() {
		if res, err := fetchDirectResources(ctx, m, rangeKey, start, end); err == nil && len(res) > 2 {
			writeRawJSON(c, res)
			return
		}
	}
	gdb := db.GetDB()
	var latest model.TelemetrySample
	if gdb != nil && gdb.Where("router_name = ?", m.Name()).Order("collected_at DESC").First(&latest).Error == nil {
		writeRawJSON(c, json.RawMessage(latest.ResourcesJSON))
		return
	}
	resp.Success(c, map[string]any{"cpu": []any{}, "memory": []any{}, "temp": []any{}})
}

// GetWall serves a compact read-only monitoring payload for the /wall display.
func GetWall(ctx context.Context, c *app.RequestContext) {
	GetOverview(ctx, c)
}

// ── Clients, Kick, Convert-to-Static ──────────────────────────────────────────

func ListClientsIPv4Online(ctx context.Context, c *app.RequestContext) {
	rawCall(ctx, c, "GET", "/monitoring/clients-online", queryParamsMap(c), nil)
}

func ListClientsIPv4Offline(ctx context.Context, c *app.RequestContext) {
	rawCall(ctx, c, "GET", "/monitoring/clients-offline", queryParamsMap(c), nil)
}

func ListClientsIPv6Online(ctx context.Context, c *app.RequestContext) {
	rawCall(ctx, c, "GET", "/monitoring/clients-ip6-online", queryParamsMap(c), nil)
}

func ListClientsIPv6Offline(ctx context.Context, c *app.RequestContext) {
	rawCall(ctx, c, "GET", "/monitoring/clients-ip6-offline", queryParamsMap(c), nil)
}

func ListClientsTop(ctx context.Context, c *app.RequestContext) {
	rawCall(ctx, c, "GET", "/monitoring/clients-traffic-summary", queryParamsMap(c), nil)
}

func ListAuthOnline(ctx context.Context, c *app.RequestContext) {
	rawCall(ctx, c, "GET", "/auth/online-users", queryParamsMap(c), nil)
}

func KickClient(ctx context.Context, c *app.RequestContext) {
	var req map[string]any
	if err := c.BindAndValidate(&req); err != nil {
		resp.BadRequest(c, err.Error())
		return
	}
	rawCall(ctx, c, "POST", "/auth/online-users/kick", nil, req)
}

func ConvertClientStaticDHCP(ctx context.Context, c *app.RequestContext) {
	var req map[string]any
	if err := c.BindAndValidate(&req); err != nil {
		resp.BadRequest(c, err.Error())
		return
	}
	rawCall(ctx, c, "POST", "/network/dhcp/static", nil, req)
}

// ── NAS Linkage: Snapshot / Diagnostic / Export CSV ──────────────────────────

var (
	nasMu       sync.RWMutex
	nasSettings = map[string]any{
		"auto_snapshot":   true,
		"interval_hours":  6,
		"keep_snapshots":  20,
	}
)

func nasDataDir() string {
	dir := os.Getenv("IKUAI_NAS_DATA_DIR")
	if dir == "" {
		dir = "data/nas-exports"
	}
	_ = os.MkdirAll(filepath.Join(dir, "snapshots"), 0o750)
	_ = os.MkdirAll(filepath.Join(dir, "reports"), 0o750)
	return dir
}

func GetNASStatus(ctx context.Context, c *app.RequestContext) {
	dir := nasDataDir()
	var snaps []map[string]any
	entries, _ := os.ReadDir(filepath.Join(dir, "snapshots"))
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		info, _ := e.Info()
		var size int64
		var mod time.Time
		if info != nil {
			size = info.Size()
			mod = info.ModTime()
		}
		snaps = append(snaps, map[string]any{
			"name":       e.Name(),
			"path":       filepath.Join("snapshots", e.Name()),
			"size_bytes": size,
			"created_at": mod,
		})
	}
	var reports []map[string]any
	rentries, _ := os.ReadDir(filepath.Join(dir, "reports"))
	for _, e := range rentries {
		if e.IsDir() {
			continue
		}
		info, _ := e.Info()
		var size int64
		var mod time.Time
		if info != nil {
			size = info.Size()
			mod = info.ModTime()
		}
		reports = append(reports, map[string]any{
			"name":       e.Name(),
			"path":       filepath.Join("reports", e.Name()),
			"size_bytes": size,
			"created_at": mod,
		})
	}
	hostname, _ := os.Hostname()
	nasMu.RLock()
	cfgCopy := map[string]any{}
	for k, v := range nasSettings {
		cfgCopy[k] = v
	}
	nasMu.RUnlock()
	resp.Success(c, map[string]any{
		"share": map[string]any{
			"dir":     dir,
			"writable": true,
		},
		"nas": map[string]any{
			"hostname": hostname,
		},
		"settings":  cfgCopy,
		"snapshots": snaps,
		"reports":   reports,
	})
}

func UpdateNASSettings(ctx context.Context, c *app.RequestContext) {
	var req map[string]any
	if err := c.BindAndValidate(&req); err != nil {
		resp.BadRequest(c, err.Error())
		return
	}
	nasMu.Lock()
	for k, v := range req {
		nasSettings[k] = v
	}
	out := map[string]any{}
	for k, v := range nasSettings {
		out[k] = v
	}
	nasMu.Unlock()
	resp.Success(c, out)
}

func CreateNASSnapshot(ctx context.Context, c *app.RequestContext) {
	m := managerFor(c)
	if m == nil {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	snap := map[string]any{
		"router_id": m.Name(),
		"mode":      m.Mode(),
		"created_at": time.Now(),
	}
	for k, p := range map[string]string{
		"system":     "/monitoring/system",
		"wan":        "/interfaces/wan-config",
		"lan":        "/interfaces/lan-config",
		"dns":        "/network/dns/config",
		"dhcp":       "/network/dhcp/services",
		"dhcp_static": "/network/dhcp/static",
		"routes":     "/routing/static",
		"dnat":       "/network/dnat/rules",
	} {
		if raw, err := m.RawCall(ctx, "GET", p, nil, nil, false); err == nil {
			snap[k] = parseJSONAny(string(raw))
		}
	}
	fname := fmt.Sprintf("snapshot_%s_%s.json", sanitizeFilename(m.Name()), time.Now().Format("20060102_150405"))
	full := filepath.Join(nasDataDir(), "snapshots", fname)
	b, _ := json.MarshalIndent(snap, "", "  ")
	if err := os.WriteFile(full, b, 0o640); err != nil {
		resp.InternalError(c, err.Error())
		return
	}
	resp.Success(c, map[string]any{"name": fname, "path": full, "size_bytes": len(b)})
}

func CreateNASDiagnostic(ctx context.Context, c *app.RequestContext) {
	m := managerFor(c)
	if m == nil {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	diag := map[string]any{
		"router_id":  m.Name(),
		"mode":       m.Mode(),
		"created_at": time.Now(),
	}
	for k, p := range map[string]string{
		"system":      "/monitoring/system",
		"interfaces":  "/monitoring/interfaces-traffic",
		"physical":    "/monitoring/interfaces-physical",
		"online":      "/monitoring/clients-online",
		"connections": "/monitoring/connections",
		"logs":        "/log/system",
	} {
		if raw, err := m.RawCall(ctx, "GET", p, map[string]string{"limit": "50"}, nil, false); err == nil {
			diag[k] = parseJSONAny(string(raw))
		}
	}
	fname := fmt.Sprintf("diag_%s_%s.json", sanitizeFilename(m.Name()), time.Now().Format("20060102_150405"))
	full := filepath.Join(nasDataDir(), "reports", fname)
	b, _ := json.MarshalIndent(diag, "", "  ")
	if err := os.WriteFile(full, b, 0o640); err != nil {
		resp.InternalError(c, err.Error())
		return
	}
	resp.Success(c, map[string]any{"name": fname, "path": full, "size_bytes": len(b)})
}

func ExportClientsCSV(ctx context.Context, c *app.RequestContext) {
	m := managerFor(c)
	if m == nil {
		return
	}
	raw, err := m.RawCall(ctx, "GET", "/monitoring/clients-online", map[string]string{"limit": "500"}, nil, false)
	if err != nil {
		handleRawError(c, err)
		return
	}
	var clients []map[string]any
	_ = json.Unmarshal(raw, &clients)
	fname := fmt.Sprintf("clients_%s_%s.csv", sanitizeFilename(m.Name()), time.Now().Format("20060102_150405"))
	full := filepath.Join(nasDataDir(), "reports", fname)
	f, err := os.Create(full)
	if err != nil {
		resp.InternalError(c, err.Error())
		return
	}
	w := csv.NewWriter(f)
	_ = w.Write([]string{"ip_addr", "mac", "hostname", "termname", "comment", "interface", "upload", "download", "connect_num"})
	for _, cl := range clients {
		_ = w.Write([]string{
			fmt.Sprint(cl["ip_addr"]),
			fmt.Sprint(cl["mac"]),
			fmt.Sprint(cl["hostname"]),
			fmt.Sprint(cl["termname"]),
			fmt.Sprint(cl["comment"]),
			fmt.Sprint(cl["interface"]),
			fmt.Sprint(cl["upload"]),
			fmt.Sprint(cl["download"]),
			fmt.Sprint(cl["connect_num"]),
		})
	}
	w.Flush()
	_ = f.Close()
	resp.Success(c, map[string]any{"name": fname, "path": full, "rows": len(clients)})
}

// DownloadNASFile safely serves a generated snapshot/report file with path-traversal protection.
func DownloadNASFile(_ context.Context, c *app.RequestContext) {
	kind := strings.TrimSpace(string(c.Param("kind")))
	name := strings.TrimSpace(string(c.Param("name")))
	if (kind != "snapshots" && kind != "reports") || name == "" || strings.Contains(name, "/") || strings.Contains(name, "..") || strings.Contains(name, "\\") {
		resp.BadRequest(c, "invalid file path")
		return
	}
	full := filepath.Join(nasDataDir(), kind, name)
	st, err := os.Stat(full)
	if err != nil || st.IsDir() {
		resp.NotFound(c, "file not found")
		return
	}
	c.Header("Content-Disposition", fmt.Sprintf("attachment; filename=%q", name))
	c.File(full)
}

// ── Audit Logs & Command Whitelist ────────────────────────────────────────────

func ListAuditLogs(ctx context.Context, c *app.RequestContext) {
	gdb := db.GetDB()
	if gdb == nil {
		resp.Success(c, []any{})
		return
	}
	limit := 100
	if raw := string(c.Query("limit")); raw != "" {
		_, _ = fmt.Sscanf(raw, "%d", &limit)
	}
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	var rows []model.AuditLog
	if err := gdb.WithContext(ctx).Order("id DESC").Limit(limit).Find(&rows).Error; err != nil {
		resp.InternalError(c, err.Error())
		return
	}
	resp.Success(c, rows)
}

func GetCommandWhitelist(ctx context.Context, c *app.RequestContext) {
	eps := service.Endpoints()
	read := make([]string, 0, len(eps))
	for _, ep := range eps {
		for _, m := range ep.Methods {
			if m == "GET" {
				read = append(read, strings.TrimPrefix(ep.Path, "/"))
				break
			}
		}
	}
	sort.Strings(read)
	write := []string{
		"/network/dhcp/services", "/network/dhcp/static", "/network/dns/config",
		"/network/vlan", "/network/pppoe/services", "/network/dnat/rules", "/network/nat/rules", "/network/dmz/rules",
		"/network/qos/ip", "/network/qos/mac",
		"/security/acl-rules", "/security/mac-rules", "/security/app-protocols/professional/rules",
		"/security/domain-blacklist/rules", "/security/url-black/rules", "/security/url-keywords/rules",
		"/security/url-redirect/rules", "/security/url-replace/rules", "/security/peerconn/rules", "/security/terminals",
		"/routing/static-routes", "/routing/domain-rules", "/routing/five-tuple-rules",
		"/routing/app-protocols", "/routing/load-balance-rules", "/routing/updown",
		"/ip-objects", "/mac-objects", "/port-objects", "/domain-objects",
		"/ip6-objects", "/proto-objects", "/time-objects",
		"/vpn/pptp/clients", "/vpn/l2tp/clients", "/vpn/openvpn/clients", "/vpn/ikev2/clients", "/vpn/ipsec/clients",
		"/wireless/vlan/rules", "/wireless/access-control/rules",
		"/auth/web/services", "/auth/packages", "/auth/users",
		"/system/basic/config", "/system/alg", "/system/kernel-params",
		"/system/remote-access", "/system/reboot-schedules", "/system/backup", "/system/backup-auto",
		"/advanced-service/ftp-config", "/advanced-service/samba-config", "/advanced-service/snmpd-config",
	}
	resp.Success(c, map[string]any{
		"sdk_endpoint_count": len(eps),
		"read":               read,
		"write":              write,
	})
}

// ── AI Assistant (OpenAI-compatible SSE + Action Confirmation) ────────────────

func GetLLMConfig(ctx context.Context, c *app.RequestContext) {
	gdb := db.GetDB()
	var cfg model.LLMConfig
	if gdb != nil {
		_ = gdb.WithContext(ctx).First(&cfg).Error
	}
	resp.Success(c, map[string]any{
		"configured":      cfg.BaseURL != "" && cfg.APIKeyEnc != "",
		"base_url":        cfg.BaseURL,
		"model":           cfg.Model,
		"fallback_models": cfg.FallbackModels,
		"api_key":         cfg.APIKeyMask,
	})
}

func UpdateLLMConfig(ctx context.Context, c *app.RequestContext) {
	var req struct {
		BaseURL        string `json:"base_url"`
		Model          string `json:"model"`
		FallbackModels string `json:"fallback_models"`
		APIKey         string `json:"api_key"`
	}
	if err := c.BindAndValidate(&req); err != nil {
		resp.BadRequest(c, err.Error())
		return
	}
	gdb := db.GetDB()
	if gdb == nil {
		resp.InternalError(c, "database not initialized")
		return
	}
	var cfg model.LLMConfig
	if err := gdb.WithContext(ctx).First(&cfg).Error; err != nil {
		cfg = model.LLMConfig{
			BaseURL:        strings.TrimSpace(req.BaseURL),
			Model:          strings.TrimSpace(req.Model),
			FallbackModels: strings.TrimSpace(req.FallbackModels),
		}
		if req.APIKey != "" && !strings.Contains(req.APIKey, "****") {
			if err := cfg.SetAPIKey(strings.TrimSpace(req.APIKey)); err != nil {
				resp.InternalError(c, err.Error())
				return
			}
		}
		if err := gdb.WithContext(ctx).Create(&cfg).Error; err != nil {
			resp.InternalError(c, err.Error())
			return
		}
	} else {
		cfg.BaseURL = strings.TrimSpace(req.BaseURL)
		if req.Model != "" {
			cfg.Model = strings.TrimSpace(req.Model)
		}
		cfg.FallbackModels = strings.TrimSpace(req.FallbackModels)
		if req.APIKey != "" && !strings.Contains(req.APIKey, "****") {
			if err := cfg.SetAPIKey(strings.TrimSpace(req.APIKey)); err != nil {
				resp.InternalError(c, err.Error())
				return
			}
		}
		if err := gdb.WithContext(ctx).Save(&cfg).Error; err != nil {
			resp.InternalError(c, err.Error())
			return
		}
	}
	resp.Success(c, map[string]any{
		"configured":      cfg.BaseURL != "" && cfg.APIKeyEnc != "",
		"base_url":        cfg.BaseURL,
		"model":           cfg.Model,
		"fallback_models": cfg.FallbackModels,
		"api_key":         cfg.APIKeyMask,
	})
}

func FetchLLMModels(ctx context.Context, c *app.RequestContext) {
	gdb := db.GetDB()
	var cfg model.LLMConfig
	if gdb == nil || gdb.WithContext(ctx).First(&cfg).Error != nil || cfg.BaseURL == "" {
		resp.BadRequest(c, "请先配置 AI 模型地址")
		return
	}
	key, _ := cfg.PlainAPIKey()
	u := strings.TrimRight(cfg.BaseURL, "/") + "/models"
	httpReq, _ := http.NewRequestWithContext(ctx, "GET", u, nil)
	if key != "" {
		httpReq.Header.Set("Authorization", "Bearer "+key)
	}
	cli := &http.Client{Timeout: 15 * time.Second}
	res, err := cli.Do(httpReq)
	if err != nil {
		resp.BadRequest(c, err.Error())
		return
	}
	defer func() { _ = res.Body.Close() }()
	raw, _ := io.ReadAll(io.LimitReader(res.Body, 2<<20))
	var parsed struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		resp.BadRequest(c, fmt.Sprintf("解析模型列表失败 (HTTP %d)", res.StatusCode))
		return
	}
	models := make([]string, 0, len(parsed.Data))
	for _, m := range parsed.Data {
		if m.ID != "" {
			models = append(models, m.ID)
		}
	}
	sort.Strings(models)
	resp.Success(c, map[string]any{"models": models})
}

func ListChatSessions(ctx context.Context, c *app.RequestContext) {
	gdb := db.GetDB()
	var sessions []model.ChatSession
	if gdb != nil {
		q := gdb.WithContext(ctx).Order("updated_at DESC").Limit(30)
		if r := routerIDFromCtx(c); r != "" {
			q = q.Where("router_name = ?", r)
		}
		_ = q.Find(&sessions).Error
	}
	resp.Success(c, sessions)
}

func GetChatMessages(ctx context.Context, c *app.RequestContext) {
	sid := string(c.Param("id"))
	gdb := db.GetDB()
	var msgs []model.ChatMessage
	if gdb != nil {
		_ = gdb.WithContext(ctx).Where("session_id = ?", sid).Order("id ASC").Find(&msgs).Error
	}
	resp.Success(c, msgs)
}

func syspromptBlocksToStrings(blocks []sysprompt.Block) []string {
	out := make([]string, 0, len(blocks))
	for _, b := range blocks {
		if strings.TrimSpace(b.Content) != "" {
			out = append(out, b.Content)
		}
	}
	return out
}

// ChatStream streams an OpenAI-compatible multi-turn tool-calling chat response
// via SSE using oagentkit/promptx/sysprompt + guardx/fence + guardx/invoke.Chain +
// guardx/toolfail + runtime/pacer + goagent-runtime/chat multi-model fallback.
func ChatStream(ctx context.Context, c *app.RequestContext) {
	var req struct {
		SessionID string `json:"session_id"`
		RouterID  string `json:"router_id"`
		Message   string `json:"message"`
	}
	if err := c.BindAndValidate(&req); err != nil || strings.TrimSpace(req.Message) == "" {
		resp.BadRequest(c, "message is required")
		return
	}
	gdb := db.GetDB()
	var cfg model.LLMConfig
	if gdb == nil || gdb.WithContext(ctx).First(&cfg).Error != nil || cfg.BaseURL == "" {
		resp.BadRequest(c, "尚未配置 AI 模型，请前往设置填写兼容 OpenAI 协议的地址与密钥")
		return
	}
	apiKey, _ := cfg.PlainAPIKey()
	routerName := req.RouterID
	if routerName == "" {
		routerName = routerIDFromCtx(c)
	}

	// Build cache-friendly system prompt with injectband + fence protection.
	routerCtx := "当前无路由器实时数据"
	if m := ikuai.GetRegistry().Get(routerName); m != nil {
		if raw, err := buildOverviewPayload(ctx, m); err == nil {
			routerCtx = string(raw)
		}
	}
	assembledPrompt := agentcore.BuildRouterSystemPrompt(routerName, routerCtx, time.Now())

	sid := req.SessionID
	if sid == "" {
		sid = "chat_" + uuid.NewString()[:12]
		if gdb != nil {
			title := req.Message
			if len([]rune(title)) > 24 {
				title = string([]rune(title)[:24]) + "…"
			}
			_ = gdb.WithContext(ctx).Create(&model.ChatSession{ID: sid, RouterName: routerName, Title: title}).Error
		}
	}
	if gdb != nil {
		_ = gdb.WithContext(ctx).Create(&model.ChatMessage{SessionID: sid, Role: "user", Content: req.Message}).Error
	}

	var history []model.ChatMessage
	if gdb != nil {
		_ = gdb.WithContext(ctx).Where("session_id = ?", sid).Order("id DESC").Limit(12).Find(&history).Error
		for i, j := 0, len(history)-1; i < j; i, j = i + 1, j - 1 {
			history[i], history[j] = history[j], history[i]
		}
	}

	oaiMsgs := make([]map[string]any, 0, len(history))
	for _, hm := range history {
		oaiMsgs = append(oaiMsgs, map[string]any{"role": hm.Role, "content": hm.Content})
	}

	c.SetContentType("text/event-stream; charset=utf-8")
	c.Response.Header.Set("Cache-Control", "no-cache")
	_, _ = fmt.Fprintf(c, "event: meta\ndata: {\"session_id\":%q}\n\n", sid)
	c.Flush()

	llmModel := agentcore.NewOpenAIChatModel(cfg.BaseURL, apiKey, cfg.Model, cfg.FallbackModels)
	chain := getAgentToolChain()
	var fullReply strings.Builder

	// Multi-turn ReAct tool-calling loop (up to 4 rounds).
	for round := 0; round < 4; round++ {
		turnRes, err := llmModel.StreamTurn(ctx, agentcore.StreamTurnRequest{
			SystemBlocks: syspromptBlocksToStrings(assembledPrompt.System),
			Messages:     oaiMsgs,
			Tools:        aiToolDefinitions(),
			OnDelta: func(delta string) {
				b, _ := json.Marshal(map[string]string{"delta": delta})
				_, _ = fmt.Fprintf(c, "event: delta\ndata: %s\n\n", b)
				c.Flush()
			},
		})
		if err != nil {
			b, _ := json.Marshal(map[string]string{"error": err.Error()})
			_, _ = fmt.Fprintf(c, "event: error\ndata: %s\n\n", b)
			c.Flush()
			return
		}
		if len(turnRes.FallbackHops) > 0 {
			mb, _ := json.Marshal(map[string]any{"model": turnRes.ModelUsed, "fallback_hops": turnRes.FallbackHops})
			_, _ = fmt.Fprintf(c, "event: model_info\ndata: %s\n\n", mb)
			c.Flush()
		}
		if turnRes.Text != "" {
			fullReply.WriteString(turnRes.Text)
		}
		if len(turnRes.ToolCalls) == 0 {
			break
		}

		assistantToolCalls := make([]map[string]any, 0, len(turnRes.ToolCalls))
		for _, tc := range turnRes.ToolCalls {
			assistantToolCalls = append(assistantToolCalls, map[string]any{
				"id":   tc.ID,
				"type": "function",
				"function": map[string]any{
					"name":      tc.Name,
					"arguments": tc.Args,
				},
			})
		}
		oaiMsgs = append(oaiMsgs, map[string]any{
			"role":       "assistant",
			"content":    turnRes.Text,
			"tool_calls": assistantToolCalls,
		})

		for _, tc := range turnRes.ToolCalls {
			if isWriteAITool(tc.Name) {
				act, propErr := proposeWriteTool(ctx, sid, routerName, tc.Name, tc.Args)
				if propErr != nil {
					resText := "工具参数校验失败: " + propErr.Error()
					rb, _ := json.Marshal(map[string]any{"id": tc.ID, "name": tc.Name, "ok": false, "failure_class": "invalid_argument", "summary": resText})
					_, _ = fmt.Fprintf(c, "event: tool_result\ndata: %s\n\n", rb)
					c.Flush()
					oaiMsgs = append(oaiMsgs, map[string]any{"role": "tool", "tool_call_id": tc.ID, "content": resText})
					continue
				}
				ab, _ := json.Marshal(act)
				_, _ = fmt.Fprintf(c, "event: action\ndata: %s\n\n", ab)
				c.Flush()
				oaiMsgs = append(oaiMsgs, map[string]any{
					"role":         "tool",
					"tool_call_id": tc.ID,
					"content":      fmt.Sprintf("已生成持久化待用户确认卡片（%s: %s，幂等键 %s），尚未执行。请提醒用户核对并点击卡片上的「确认执行」按钮。", act.ID, act.Title, act.IdempotencyKey),
				})
				continue
			}

			// Read-only tool execution through non-bypassable oagentkit/guardx/invoke.Chain!
			tb, _ := json.Marshal(map[string]any{"id": tc.ID, "name": tc.Name, "risk_level": "read", "status": "running"})
			_, _ = fmt.Fprintf(c, "event: tool_call\ndata: %s\n\n", tb)
			c.Flush()

			toolCtx, cancel := context.WithTimeout(ctx, 12*time.Second)
			toolCtx = agentcore.WithExecMeta(toolCtx, &agentcore.ExecutionContext{
				CallID:    tc.ID,
				SessionID: sid,
				RouterID:  routerName,
				Caller:    "llm_react",
			})
			callStart := time.Now()
			res, _, execErr := chain.Do(toolCtx, invoke.Call{Server: routerName, Name: tc.Name, Args: tc.Args})
			cancel()
			durMs := time.Since(callStart).Milliseconds()

			outText := res.Text
			failClass := ""
			retryable := false
			summary := fmt.Sprintf("已完成 (%dms, %dB)", durMs, len(outText))
			if execErr != nil {
				failClass = string(toolfail.Classify(execErr))
				retryable = toolfail.Retryable(execErr)
				outText = fmt.Sprintf("执行失败 [%s]: %s", failClass, execErr.Error())
				summary = execErr.Error()
			}
			rb, _ := json.Marshal(map[string]any{
				"id":                     tc.ID,
				"name":                   tc.Name,
				"ok":                     execErr == nil,
				"duration_ms":            durMs,
				"failure_class":          failClass,
				"retryable":              retryable,
				"neutralized_injections": agentcore.ExecMetaFrom(toolCtx).NeutralizedInjections,
				"summary":                summary,
			})
			_, _ = fmt.Fprintf(c, "event: tool_result\ndata: %s\n\n", rb)
			c.Flush()
			oaiMsgs = append(oaiMsgs, map[string]any{"role": "tool", "tool_call_id": tc.ID, "content": outText})
		}
	}

	if gdb != nil && fullReply.Len() > 0 {
		_ = gdb.WithContext(ctx).Create(&model.ChatMessage{
			SessionID: sid,
			Role:      "assistant",
			Content:   fullReply.String(),
		}).Error
		_ = gdb.WithContext(ctx).Model(&model.ChatSession{}).Where("id = ?", sid).Update("updated_at", time.Now()).Error
	}
	_, _ = fmt.Fprintf(c, "event: done\ndata: {}\n\n")
	c.Flush()
}

// RunAgentWorkflow executes a deterministic Go-orchestrated diagnostic SOP
// ("编排是代码，LLM 只做单环节"), checkpoints every step to SQLite AIWorkflowRun,
// streams step progress + LLM root-cause synthesis + write-action confirmation cards.
func RunAgentWorkflow(ctx context.Context, c *app.RequestContext) {
	wfID := strings.TrimSpace(string(c.Param("id")))
	wf, ok := agentcore.FindWorkflow(wfID)
	if !ok {
		resp.NotFound(c, "workflow not found")
		return
	}
	var req struct {
		SessionID string `json:"session_id"`
		RouterID  string `json:"router_id"`
		Target    string `json:"target"`
	}
	_ = c.BindAndValidate(&req)

	gdb := db.GetDB()
	var cfg model.LLMConfig
	if gdb == nil || gdb.WithContext(ctx).First(&cfg).Error != nil || cfg.BaseURL == "" {
		resp.BadRequest(c, "尚未配置 AI 模型，请前往设置填写兼容 OpenAI 协议的地址与密钥")
		return
	}
	apiKey, _ := cfg.PlainAPIKey()
	routerName := req.RouterID
	if routerName == "" {
		routerName = routerIDFromCtx(c)
	}

	sid := req.SessionID
	if sid == "" {
		sid = "chat_" + uuid.NewString()[:12]
		if gdb != nil {
			_ = gdb.WithContext(ctx).Create(&model.ChatSession{ID: sid, RouterName: routerName, Title: "SOP: " + wf.Title}).Error
		}
	}

	c.SetContentType("text/event-stream; charset=utf-8")
	c.Response.Header.Set("Cache-Control", "no-cache")
	_, _ = fmt.Fprintf(c, "event: meta\ndata: {\"session_id\":%q,\"workflow_id\":%q,\"workflow_title\":%q}\n\n", sid, wf.ID, wf.Title)
	c.Flush()

	chain := getAgentToolChain()
	runID, evidencePrompt, err := agentcore.RunWorkflow(ctx, *wf, routerName, sid, req.Target, chain, probeWorkflowExtra, func(ev agentcore.WorkflowStepEvent) {
		b, _ := json.Marshal(ev)
		_, _ = fmt.Fprintf(c, "event: workflow_step\ndata: %s\n\n", b)
		c.Flush()
	})
	if err != nil {
		b, _ := json.Marshal(map[string]string{"error": err.Error()})
		_, _ = fmt.Fprintf(c, "event: error\ndata: %s\n\n", b)
		c.Flush()
		return
	}
	rb, _ := json.Marshal(map[string]any{"run_id": runID, "workflow_id": wf.ID, "status": "collected"})
	_, _ = fmt.Fprintf(c, "event: workflow_done\ndata: %s\n\n", rb)
	c.Flush()

	// Hand deterministic fenced evidence to LLM for synthesis + optional write-action proposals.
	routerCtx := "SOP evidence ready"
	if m := ikuai.GetRegistry().Get(routerName); m != nil {
		if raw, ovErr := buildOverviewPayload(ctx, m); ovErr == nil {
			routerCtx = string(raw)
		}
	}
	assembledPrompt := agentcore.BuildRouterSystemPrompt(routerName, routerCtx, time.Now())
	llmModel := agentcore.NewOpenAIChatModel(cfg.BaseURL, apiKey, cfg.Model, cfg.FallbackModels)
	oaiMsgs := []map[string]any{
		{"role": "user", "content": evidencePrompt},
	}
	var fullReply strings.Builder
	for round := 0; round < 3; round++ {
		turnRes, turnErr := llmModel.StreamTurn(ctx, agentcore.StreamTurnRequest{
			SystemBlocks: syspromptBlocksToStrings(assembledPrompt.System),
			Messages:     oaiMsgs,
			Tools:        aiToolDefinitions(),
			OnDelta: func(delta string) {
				dbBytes, _ := json.Marshal(map[string]string{"delta": delta})
				_, _ = fmt.Fprintf(c, "event: delta\ndata: %s\n\n", dbBytes)
				c.Flush()
			},
		})
		if turnErr != nil {
			eb, _ := json.Marshal(map[string]string{"error": turnErr.Error()})
			_, _ = fmt.Fprintf(c, "event: error\ndata: %s\n\n", eb)
			c.Flush()
			return
		}
		if turnRes.Text != "" {
			fullReply.WriteString(turnRes.Text)
		}
		if len(turnRes.ToolCalls) == 0 {
			break
		}
		assistantToolCalls := make([]map[string]any, 0, len(turnRes.ToolCalls))
		for _, tc := range turnRes.ToolCalls {
			assistantToolCalls = append(assistantToolCalls, map[string]any{
				"id": tc.ID, "type": "function",
				"function": map[string]any{"name": tc.Name, "arguments": tc.Args},
			})
		}
		oaiMsgs = append(oaiMsgs, map[string]any{"role": "assistant", "content": turnRes.Text, "tool_calls": assistantToolCalls})
		for _, tc := range turnRes.ToolCalls {
			if isWriteAITool(tc.Name) {
				act, propErr := proposeWriteTool(ctx, sid, routerName, tc.Name, tc.Args)
				if propErr != nil {
					oaiMsgs = append(oaiMsgs, map[string]any{"role": "tool", "tool_call_id": tc.ID, "content": "参数校验失败: " + propErr.Error()})
					continue
				}
				ab, _ := json.Marshal(act)
				_, _ = fmt.Fprintf(c, "event: action\ndata: %s\n\n", ab)
				c.Flush()
				oaiMsgs = append(oaiMsgs, map[string]any{
					"role": "tool", "tool_call_id": tc.ID,
					"content": fmt.Sprintf("已生成待确认卡片 %s (%s)，请提示用户点击确认。", act.ID, act.Title),
				})
				continue
			}
			toolCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
			toolCtx = agentcore.WithExecMeta(toolCtx, &agentcore.ExecutionContext{
				CallID: tc.ID, SessionID: sid, RouterID: routerName, Caller: "sop_workflow",
			})
			res, _, execErr := chain.Do(toolCtx, invoke.Call{Server: routerName, Name: tc.Name, Args: tc.Args})
			cancel()
			if execErr != nil {
				oaiMsgs = append(oaiMsgs, map[string]any{"role": "tool", "tool_call_id": tc.ID, "content": execErr.Error()})
			} else {
				oaiMsgs = append(oaiMsgs, map[string]any{"role": "tool", "tool_call_id": tc.ID, "content": res.Text})
			}
		}
	}

	if gdb != nil && fullReply.Len() > 0 {
		_ = gdb.WithContext(ctx).Create(&model.ChatMessage{SessionID: sid, Role: "assistant", Content: fullReply.String()}).Error
		_ = gdb.WithContext(ctx).Model(&model.ChatSession{}).Where("id = ?", sid).Update("updated_at", time.Now()).Error
		_ = gdb.WithContext(ctx).Model(&model.AIWorkflowRun{}).Where("run_id = ?", runID).Updates(map[string]any{
			"status":     "completed",
			"summary_md": fullReply.String(),
		}).Error
	}
	_, _ = fmt.Fprintf(c, "event: done\ndata: {}\n\n")
	c.Flush()
}

// probeWorkflowExtra runs deterministic domain-specific probes used by the client
// troubleshooting and port-security audit SOPs.
func probeWorkflowExtra(ctx context.Context, routerID, probeName, target string) (string, error) {
	m := ikuai.GetRegistry().Get(routerID)
	if m == nil {
		return "router offline or not found", fmt.Errorf("router %q not found", routerID)
	}
	target = strings.ToLower(strings.TrimSpace(target))
	pullJSON := func(path string, q map[string]string) any {
		raw, err := m.RawCall(ctx, "GET", path, q, nil, false)
		if err != nil {
			return map[string]any{"error": err.Error()}
		}
		return parseJSONAny(string(raw))
	}

	switch probeName {
	case "probe_client":
		online := pullJSON("/monitoring/clients-online", map[string]string{"limit": "200"})
		offline := pullJSON("/monitoring/clients-offline", map[string]string{"limit": "100"})
		filter := func(v any) any {
			if target == "" {
				return v
			}
			b, _ := json.Marshal(v)
			if strings.Contains(strings.ToLower(string(b)), target) {
				return v
			}
			return map[string]any{"note": "no direct match in sample", "target": target}
		}
		b, _ := json.Marshal(map[string]any{
			"target":         target,
			"online_clients": filter(online),
			"offline_clients": filter(offline),
			"events":         pullJSON("/tools/events", nil),
		})
		return string(b), nil

	case "probe_client_policy":
		b, _ := json.Marshal(map[string]any{
			"target":        target,
			"qos_ip":        pullJSON("/network/qos/ip-limits", map[string]string{"limit": "100"}),
			"qos_mac":       pullJSON("/network/qos/mac-limits", map[string]string{"limit": "100"}),
			"mac_mode":      pullJSON("/security/mac-mode", nil),
			"mac_rules":     pullJSON("/security/mac-rules", map[string]string{"limit": "100"}),
			"timed_blocks":  func() any {
				gdb := db.GetDB()
				var rows []model.TimedClientBlock
				if gdb != nil {
					_ = gdb.WithContext(ctx).Where("router_name = ? AND status = 'active'", routerID).Limit(50).Find(&rows).Error
				}
				return rows
			}(),
		})
		return string(b), nil

	case "probe_security_posture":
		b, _ := json.Marshal(map[string]any{
			"dmz_rules":      pullJSON("/network/dmz/rules", nil),
			"acl_rules":      pullJSON("/security/acl-rules", map[string]string{"limit": "100"}),
			"mac_mode":       pullJSON("/security/mac-mode", nil),
			"mac_rules":      pullJSON("/security/mac-rules", map[string]string{"limit": "100"}),
			"port_conflicts": func() any {
				// Quick port conflict count from managed ledger helper if DB available.
				return pullJSON("/network/dnat/rules", map[string]string{"limit": "100"})
			}(),
		})
		return string(b), nil

	default:
		return "", fmt.Errorf("unknown workflow probe: %s", probeName)
	}
}

// Keep unused fence guard clean in ikuai_modules.go when only transitive callers need it.
var _ = fence.Data

// ── Helpers ───────────────────────────────────────────────────────────────────

func rawOrDefault(r json.RawMessage) json.RawMessage {
	if len(r) == 0 {
		return json.RawMessage(`{}`)
	}
	return r
}

func stringOrEmpty(r json.RawMessage) string {
	if len(r) == 0 {
		return "{}"
	}
	return string(r)
}

func parseJSONAny(s string) any {
	if strings.TrimSpace(s) == "" {
		return map[string]any{}
	}
	var v any
	if err := json.Unmarshal([]byte(s), &v); err != nil {
		return s
	}
	return v
}

func sanitizeFilename(s string) string {
	var out strings.Builder
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' {
			out.WriteRune(r)
		} else {
			out.WriteByte('_')
		}
	}
	if out.Len() == 0 {
		return "router"
	}
	return out.String()
}

func summarizeClientList(raw json.RawMessage) (summaryJSON string, topJSON string) {
	var clients []map[string]any
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &clients); err != nil {
			var wrapped struct {
				Data []map[string]any `json:"data"`
			}
			if err2 := json.Unmarshal(raw, &wrapped); err2 == nil {
				clients = wrapped.Data
			}
		}
	}
	wired, wireless := 0, 0
	type ranked struct {
		Name string         `json:"name"`
		IP   string         `json:"ip"`
		MAC  string         `json:"mac"`
		Rate float64        `json:"rate"`
		Raw  map[string]any `json:"raw"`
	}
	list := make([]ranked, 0, len(clients))
	for _, cl := range clients {
		if iface, _ := cl["interface"].(string); iface == "wireless" || iface == "wifi" {
			wireless++
		} else {
			wired++
		}
		name := firstNonEmpty(
			fmt.Sprint(cl["comment"]),
			fmt.Sprint(cl["termname"]),
			fmt.Sprint(cl["hostname"]),
			fmt.Sprint(cl["ip_addr"]),
			fmt.Sprint(cl["ip"]),
		)
		if name == "<nil>" {
			name = "unknown"
		}
		ip := firstNonEmpty(fmt.Sprint(cl["ip_addr"]), fmt.Sprint(cl["ip"]))
		mac := fmt.Sprint(cl["mac"])
		r := anyNum(cl["upload_rate"]) + anyNum(cl["download_rate"]) + anyNum(cl["upload"]) + anyNum(cl["download"])
		list = append(list, ranked{Name: name, IP: ip, MAC: mac, Rate: r, Raw: cl})
	}
	sort.Slice(list, func(i, j int) bool { return list[i].Rate > list[j].Rate })
	if len(list) > 10 {
		list = list[:10]
	}
	sb, _ := json.Marshal(map[string]int{"total": len(clients), "wired": wired, "wireless": wireless})
	tb, _ := json.Marshal(list)
	return string(sb), string(tb)
}

func anyNum(v any) float64 {
	switch n := v.(type) {
	case float64:
		return n
	case int:
		return float64(n)
	case int64:
		return float64(n)
	default:
		return 0
	}
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if v != "" && v != "<nil>" {
			return v
		}
	}
	return ""
}

// Keep unused logx import guard clean when logx isn't used directly.
var _ = logx.Info
var _ = gorm.ErrRecordNotFound
