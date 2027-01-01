package handler

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cloudwego/hertz/pkg/app/server"
	"github.com/mark3labs/mcp-go/client"
	"github.com/mark3labs/mcp-go/client/transport"
	"github.com/mark3labs/mcp-go/mcp"
	"github.com/zy84338719/ikuai-tools-service/internal/conf"
	"github.com/zy84338719/ikuai-tools-service/internal/ikuai"
	"github.com/zy84338719/ikuai-tools-service/internal/repo/db"
	"github.com/zy84338719/ikuai-tools-service/internal/repo/db/model"
	"github.com/zy84338719/ikuai-tools-service/internal/transport/http/middleware"
)

func startTestHertzServer(t *testing.T, apiKey string) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen ephemeral port: %v", err)
	}
	addr := ln.Addr().String()

	h := server.New(server.WithListener(ln))
	h.Use(middleware.SecurityHeaders())
	h.Use(middleware.CORS(nil))
	h.Use(middleware.Auth(func() string { return apiKey }))
	h.Use(middleware.Audit())

	mcpH := MCPServerHandler()
	h.GET("/api/v1/mcp", mcpH)
	h.POST("/api/v1/mcp", mcpH)
	h.DELETE("/api/v1/mcp", mcpH)
	h.GET("/api/v1/mcp/info", GetMCPInfo)
	h.POST("/api/v1/mcp/selfcheck", RunMCPSelfCheck)

	go h.Spin()
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = h.Shutdown(ctx)
	})
	return "http://" + addr
}

func TestMCPToolCatalogAndPolicy(t *testing.T) {
	entries, entryMap := buildMCPToolEntries()
	if len(entries) != 24 {
		t.Fatalf("expected 24 MCP tools, got %d", len(entries))
	}
	if len(entryMap) != 24 {
		t.Fatalf("expected 24 entries in map, got %d", len(entryMap))
	}

	readCount, writeCount := 0, 0
	for _, e := range entries {
		if e.Spec.Name == "" || e.Title == "" || e.Spec.Description == "" {
			t.Fatalf("incomplete MCP tool entry: %#v", e)
		}
		var schema map[string]any
		if err := json.Unmarshal(e.RawSchema, &schema); err != nil {
			t.Fatalf("tool %s has invalid JSON schema: %v", e.Spec.Name, err)
		}
		if schema["type"] != "object" {
			t.Fatalf("tool %s schema type = %v, want object", e.Spec.Name, schema["type"])
		}
		props, _ := schema["properties"].(map[string]any)
		if e.Scope == "router" {
			if _, ok := props["router_id"]; !ok {
				t.Fatalf("router-scoped tool %s missing router_id property in schema", e.Spec.Name)
			}
		}
		if e.Spec.RiskLevel == "read" {
			readCount++
		} else if e.Spec.RiskLevel == "write" {
			writeCount++
		} else {
			t.Fatalf("unexpected risk level %q for tool %s", e.Spec.RiskLevel, e.Spec.Name)
		}
	}
	if readCount != 18 || writeCount != 6 {
		t.Fatalf("expected 18 read + 6 write tools, got %d read + %d write", readCount, writeCount)
	}

	p := buildMCPPolicy(entries)
	if p == nil || len(p.Rules) < 2 {
		t.Fatalf("expected MCP policy with read & write rules, got %#v", p)
	}
}

func TestMCPStreamableHTTPAndHumanApprovalGate(t *testing.T) {
	dir := t.TempDir()
	if err := db.Init(&conf.DatabaseConfig{Driver: "sqlite", DBName: dir + "/mcp_test.db"}); err != nil {
		t.Fatalf("db init: %v", err)
	}
	defer func() { _ = db.Close() }()

	var writeHit atomic.Int32
	mockRouter := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Method == http.MethodPost || r.Method == http.MethodPut || r.Method == http.MethodDelete {
			writeHit.Add(1)
		}
		switch r.URL.Path {
		case "/api/v4.0/interfaces/wan-config":
			_ = json.NewEncoder(w).Encode(map[string]any{"data": []map[string]any{{"interface": "wan1", "ip_addr": "100.64.1.10", "gateway": "100.64.1.1", "status": 1}}})
		case "/api/v4.0/interfaces/lan-config":
			_ = json.NewEncoder(w).Encode(map[string]any{"data": []map[string]any{{"interface": "lan1", "ip_addr": "10.10.30.254", "netmask": "255.255.255.0"}}})
		case "/api/v4.0/monitoring/system":
			_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"cpu": map[string]any{"usage": 12}, "memory": map[string]any{"used": 40, "total": 100}}})
		case "/Action/call":
			_ = json.NewEncoder(w).Encode(map[string]any{"Result": 10000, "Data": map[string]any{
				"cpu":      map[string]any{"used": 12},
				"memory":   map[string]any{"used": 40, "total": 100},
				"terminal": map[string]any{"connect_num": 5, "online_num": 8},
				"stream":   map[string]any{"upload": 1024, "download": 4096},
			}})
		default:
			_ = json.NewEncoder(w).Encode(map[string]any{"data": []any{}})
		}
	}))
	defer mockRouter.Close()

	m, err := ikuai.BuildFromRouter(ikuai.RouterSpec{
		Name:     "zy-test",
		Mode:     "direct",
		BaseURL:  mockRouter.URL,
		Token:    "secret-router-token-do-not-leak",
		Insecure: true,
		Timeout:  5,
	})
	if err != nil {
		t.Fatalf("build manager: %v", err)
	}
	ikuai.GetRegistry().Add("zy-test", m)
	defer ikuai.GetRegistry().Remove("zy-test")

	baseURL := startTestHertzServer(t, "")

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	mcpClient, err := client.NewStreamableHttpClient(baseURL + mcpEndpointPath)
	if err != nil {
		t.Fatalf("create streamable http mcp client: %v", err)
	}
	defer func() { _ = mcpClient.Close() }()

	initRes, err := mcpClient.Initialize(ctx, mcp.InitializeRequest{
		Params: mcp.InitializeParams{
			ProtocolVersion: mcp.LATEST_LEGACY_PROTOCOL_VERSION,
			ClientInfo:      mcp.Implementation{Name: "test-client", Version: "1.0.0"},
		},
	})
	if err != nil {
		t.Fatalf("MCP initialize failed: %v", err)
	}
	if initRes.ServerInfo.Name != mcpServerName {
		t.Fatalf("serverInfo.name = %q, want %q", initRes.ServerInfo.Name, mcpServerName)
	}

	toolsRes, err := mcpClient.ListTools(ctx, mcp.ListToolsRequest{})
	if err != nil {
		t.Fatalf("MCP ListTools failed: %v", err)
	}
	if len(toolsRes.Tools) != 24 {
		t.Fatalf("expected 24 tools from tools/list, got %d", len(toolsRes.Tools))
	}

	// Read tool 1: list_routers must succeed and NEVER leak router token.
	lrRes, err := mcpClient.CallTool(ctx, mcp.CallToolRequest{
		Params: mcp.CallToolParams{Name: "list_routers", Arguments: map[string]any{}},
	})
	if err != nil || lrRes.IsError {
		t.Fatalf("list_routers failed: err=%v isError=%v content=%v", err, lrRes.IsError, lrRes.Content)
	}
	lrText := extractToolText(lrRes)
	if strings.Contains(lrText, "secret-router-token-do-not-leak") {
		t.Fatalf("list_routers leaked router token: %s", lrText)
	}
	if !strings.Contains(lrText, "zy-test") {
		t.Fatalf("list_routers output missing registered router: %s", lrText)
	}

	// Read tool 2: list_network_interfaces routed via explicit router_id.
	niRes, err := mcpClient.CallTool(ctx, mcp.CallToolRequest{
		Params: mcp.CallToolParams{Name: "list_network_interfaces", Arguments: map[string]any{"router_id": "zy-test"}},
	})
	if err != nil || niRes.IsError {
		t.Fatalf("list_network_interfaces failed: err=%v isError=%v content=%v", err, niRes.IsError, niRes.Content)
	}
	if !strings.Contains(extractToolText(niRes), "wan1") || !strings.Contains(extractToolText(niRes), "lan1") {
		t.Fatalf("unexpected list_network_interfaces output: %s", extractToolText(niRes))
	}

	// Write tool with invalid args must fail at validation and NOT create a pending action.
	badRes, err := mcpClient.CallTool(ctx, mcp.CallToolRequest{
		Params: mcp.CallToolParams{Name: "block_client", Arguments: map[string]any{"router_id": "zy-test"}},
	})
	if err != nil {
		t.Fatalf("block_client invalid call transport error: %v", err)
	}
	if !badRes.IsError {
		t.Fatalf("expected invalid block_client call to set isError=true, got: %v", badRes)
	}

	// Write tool with valid args MUST pass through ToolChain redline + human_approval_gate,
	// persist a durable AIPendingAction, and NEVER mutate the router directly.
	blkRes, err := mcpClient.CallTool(ctx, mcp.CallToolRequest{
		Params: mcp.CallToolParams{
			Name: "block_client",
			Arguments: map[string]any{
				"router_id": "zy-test",
				"mac":       "aa:bb:cc:dd:ee:ff",
				"minutes":   30,
				"reason":    "mcp gate test",
			},
		},
	})
	if err != nil || blkRes.IsError {
		t.Fatalf("block_client proposal failed: err=%v isError=%v text=%s", err, blkRes.IsError, extractToolText(blkRes))
	}
	blkText := extractToolText(blkRes)
	if !strings.Contains(blkText, "pending_human_confirmation") {
		t.Fatalf("expected pending_human_confirmation in write tool response, got: %s", blkText)
	}
	if writeHit.Load() != 0 {
		t.Fatalf("MCP write tool directly mutated router (%d write requests hit mock router)!", writeHit.Load())
	}

	// Verify durable AIPendingAction row in SQLite.
	var pendingRows []model.AIPendingAction
	if err := db.GetDB().Where("tool_name = ? AND router_id = ?", "block_client", "zy-test").Find(&pendingRows).Error; err != nil {
		t.Fatalf("query pending actions: %v", err)
	}
	if len(pendingRows) != 1 || pendingRows[0].Status != "pending" {
		t.Fatalf("expected 1 pending AIPendingAction for block_client, got %d (%#v)", len(pendingRows), pendingRows)
	}

	// Verify AIInvocationLog recorded caller="mcp" and status="pending_approval".
	var invRows []model.AIInvocationLog
	if err := db.GetDB().Where("caller = ? AND tool_name = ?", "mcp", "block_client").Order("id DESC").Limit(5).Find(&invRows).Error; err != nil {
		t.Fatalf("query AIInvocationLog: %v", err)
	}
	foundPendingLog := false
	for _, r := range invRows {
		if !r.Allowed && r.Status == "pending_approval" {
			foundPendingLog = true
		}
	}
	if !foundPendingLog {
		t.Fatalf("expected AIInvocationLog with caller=mcp & status=pending_approval, got: %#v", invRows)
	}

	// Verify list_pending_actions queries the created proposal back through MCP.
	paRes, err := mcpClient.CallTool(ctx, mcp.CallToolRequest{
		Params: mcp.CallToolParams{Name: "list_pending_actions", Arguments: map[string]any{"router_id": "zy-test", "status": "pending"}},
	})
	if err != nil || paRes.IsError {
		t.Fatalf("list_pending_actions failed: err=%v isError=%v", err, paRes.IsError)
	}
	if !strings.Contains(extractToolText(paRes), pendingRows[0].ID) {
		t.Fatalf("list_pending_actions missing created action %s: %s", pendingRows[0].ID, extractToolText(paRes))
	}
}

func TestMCPHertzRoutesAuthInfoAndSelfCheck(t *testing.T) {
	dir := t.TempDir()
	if err := db.Init(&conf.DatabaseConfig{Driver: "sqlite", DBName: dir + "/hertz_mcp.db"}); err != nil {
		t.Fatalf("db init: %v", err)
	}
	defer func() { _ = db.Close() }()

	mockRouter := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/Action/call" {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"Result": 10000,
				"Data": map[string]any{
					"cpu":      map[string]any{"used": 9},
					"memory":   map[string]any{"used": 33, "total": 100},
					"terminal": map[string]any{"connect_num": 14, "online_num": 18},
					"stream":   map[string]any{"upload": 2048, "download": 8192},
				},
			})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{}})
	}))
	defer mockRouter.Close()

	m, err := ikuai.BuildFromRouter(ikuai.RouterSpec{
		Name: "selfcheck-r", Mode: "direct", BaseURL: mockRouter.URL, Token: "tok", Insecure: true, Timeout: 5,
	})
	if err != nil {
		t.Fatalf("build manager: %v", err)
	}
	ikuai.GetRegistry().Add("selfcheck-r", m)
	defer ikuai.GetRegistry().Remove("selfcheck-r")

	baseURL := startTestHertzServer(t, "secret-mcp-api-key")

	// 1. Without API key -> 401 on /api/v1/mcp and /api/v1/mcp/info.
	unauthResp, err := http.Post(baseURL+"/api/v1/mcp", "application/json", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"ping"}`))
	if err != nil {
		t.Fatalf("unauth request: %v", err)
	}
	_ = unauthResp.Body.Close()
	if unauthResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 without API key, got %d", unauthResp.StatusCode)
	}

	// 2. With X-API-Key -> /api/v1/mcp/info returns 24 tools & metadata.
	infoReq, _ := http.NewRequest(http.MethodGet, baseURL+"/api/v1/mcp/info", nil)
	infoReq.Header.Set("X-API-Key", "secret-mcp-api-key")
	infoHTTPResp, err := http.DefaultClient.Do(infoReq)
	if err != nil {
		t.Fatalf("GET /api/v1/mcp/info: %v", err)
	}
	infoBytes, _ := io.ReadAll(infoHTTPResp.Body)
	_ = infoHTTPResp.Body.Close()
	if infoHTTPResp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/v1/mcp/info status = %d, body = %s", infoHTTPResp.StatusCode, string(infoBytes))
	}
	var infoEnv struct {
		Code int `json:"code"`
		Data struct {
			Enabled        bool   `json:"enabled"`
			EndpointPath   string `json:"endpoint_path"`
			ToolCount      int    `json:"tool_count"`
			ReadToolCount  int    `json:"read_tool_count"`
			WriteToolCount int    `json:"write_tool_count"`
			WritePolicy    string `json:"write_policy"`
		} `json:"data"`
	}
	if err := json.Unmarshal(infoBytes, &infoEnv); err != nil {
		t.Fatalf("decode /api/v1/mcp/info: %v", err)
	}
	if infoEnv.Code != 0 || !infoEnv.Data.Enabled || infoEnv.Data.ToolCount != 24 || infoEnv.Data.ReadToolCount != 18 || infoEnv.Data.WriteToolCount != 6 || infoEnv.Data.WritePolicy != "human_approval_required" {
		t.Fatalf("unexpected /api/v1/mcp/info payload: %+v", infoEnv)
	}

	// 3. With Bearer token -> real MCP Streamable HTTP client initializes and lists tools.
	httpClient := &http.Client{
		Transport: bearerRoundTripper{token: "secret-mcp-api-key", base: http.DefaultTransport},
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	mcpClient, err := client.NewStreamableHttpClient(baseURL+mcpEndpointPath, transport.WithHTTPBasicClient(httpClient))
	if err != nil {
		t.Fatalf("create authed mcp client: %v", err)
	}
	defer func() { _ = mcpClient.Close() }()

	initRes, err := mcpClient.Initialize(ctx, mcp.InitializeRequest{
		Params: mcp.InitializeParams{
			ProtocolVersion: mcp.LATEST_LEGACY_PROTOCOL_VERSION,
			ClientInfo:      mcp.Implementation{Name: "authed-client", Version: "1.0.0"},
		},
	})
	if err != nil {
		t.Fatalf("authed initialize failed: %v", err)
	}
	if initRes.ServerInfo.Name != mcpServerName {
		t.Fatalf("unexpected serverInfo: %+v", initRes.ServerInfo)
	}
	toolsRes, err := mcpClient.ListTools(ctx, mcp.ListToolsRequest{})
	if err != nil || len(toolsRes.Tools) != 24 {
		t.Fatalf("authed ListTools failed: err=%v count=%d", err, len(toolsRes.Tools))
	}

	// 4. POST /api/v1/mcp/selfcheck runs all 5 steps end-to-end and returns ok=true.
	scReq, _ := http.NewRequest(http.MethodPost, baseURL+"/api/v1/mcp/selfcheck", nil)
	scReq.Header.Set("Authorization", "Bearer secret-mcp-api-key")
	scHTTPResp, err := http.DefaultClient.Do(scReq)
	if err != nil {
		t.Fatalf("POST /api/v1/mcp/selfcheck: %v", err)
	}
	scBytes, _ := io.ReadAll(scHTTPResp.Body)
	_ = scHTTPResp.Body.Close()
	if scHTTPResp.StatusCode != http.StatusOK {
		t.Fatalf("POST /api/v1/mcp/selfcheck status = %d, body = %s", scHTTPResp.StatusCode, string(scBytes))
	}
	var scEnv struct {
		Code int `json:"code"`
		Data struct {
			OK         bool `json:"ok"`
			ToolCount  int  `json:"tool_count"`
			ReadCount  int  `json:"read_tool_count"`
			WriteCount int  `json:"write_tool_count"`
			Steps      []struct {
				Name   string `json:"name"`
				Status string `json:"status"`
			} `json:"steps"`
		} `json:"data"`
	}
	if err := json.Unmarshal(scBytes, &scEnv); err != nil {
		t.Fatalf("decode /api/v1/mcp/selfcheck: %v", err)
	}
	if scEnv.Code != 0 || !scEnv.Data.OK || scEnv.Data.ToolCount != 24 || len(scEnv.Data.Steps) != 5 {
		t.Fatalf("unexpected selfcheck payload: %s", string(scBytes))
	}
	for _, step := range scEnv.Data.Steps {
		if step.Status != "ok" {
			t.Fatalf("expected selfcheck step %s to be ok, got %+v", step.Name, step)
		}
	}
}

type bearerRoundTripper struct {
	token string
	base  http.RoundTripper
}

func (rt bearerRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	clone := req.Clone(req.Context())
	clone.Header = req.Header.Clone()
	clone.Header.Set("Authorization", "Bearer "+rt.token)
	return rt.base.RoundTrip(clone)
}

func extractToolText(res *mcp.CallToolResult) string {
	var buf bytes.Buffer
	for _, c := range res.Content {
		if tc, ok := c.(mcp.TextContent); ok {
			buf.WriteString(tc.Text)
		}
	}
	return buf.String()
}
