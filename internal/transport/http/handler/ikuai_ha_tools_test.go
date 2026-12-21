package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/zy84338719/ikuai-tools-service/internal/conf"
	"github.com/zy84338719/ikuai-tools-service/internal/ikuai"
	"github.com/zy84338719/ikuai-tools-service/internal/repo/db"
)

func TestNormalizeMACAndBlockTag(t *testing.T) {
	cases := map[string]string{
		"aa:bb:cc:dd:ee:ff": "aa:bb:cc:dd:ee:ff",
		"AA-BB-CC-DD-EE-FF": "aa:bb:cc:dd:ee:ff",
		"aabb.ccdd.eeff":    "aa:bb:cc:dd:ee:ff",
		"aabbccddeeff":      "aa:bb:cc:dd:ee:ff",
		"invalid":           "",
	}
	for in, want := range cases {
		if got := normalizeMAC(in); got != want {
			t.Fatalf("normalizeMAC(%q) = %q, want %q", in, got, want)
		}
	}
	if tag := blockRuleTag("aa:bb:cc:dd:ee:ff"); tag != "IK_BLK_DDEEFF" {
		t.Fatalf("unexpected tag: %s", tag)
	}
}

func TestTimedClientBlockAndAutoExpiry(t *testing.T) {
	dir := t.TempDir()
	if err := db.Init(&conf.DatabaseConfig{Driver: "sqlite", DBName: dir + "/test.db"}); err != nil {
		t.Fatalf("db init: %v", err)
	}
	defer func() { _ = db.Close() }()

	macMode := 0
	rules := []map[string]any{}
	nextID := 1

	mockRouter := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.URL.Path == "/api/v4.0/security/mac-mode":
			_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"mode": macMode}})
		case r.URL.Path == "/api/v4.0/security/mac-rules" && r.Method == http.MethodGet:
			_ = json.NewEncoder(w).Encode(map[string]any{"data": rules})
		case r.URL.Path == "/api/v4.0/security/mac-rules" && r.Method == http.MethodPost:
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			body["id"] = nextID
			nextID++
			rules = append(rules, body)
			_ = json.NewEncoder(w).Encode(map[string]any{"rowid": body["id"], "message": "Success"})
		case strings.HasPrefix(r.URL.Path, "/api/v4.0/security/mac-rules/") && r.Method == http.MethodDelete:
			idStr := strings.TrimPrefix(r.URL.Path, "/api/v4.0/security/mac-rules/")
			var kept []map[string]any
			for _, it := range rules {
				if jsonNum(it["id"]) != idStr {
					kept = append(kept, it)
				}
			}
			rules = kept
			_ = json.NewEncoder(w).Encode(map[string]any{"message": "Success"})
		case r.URL.Path == "/api/v4.0/iksyscheck":
			_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"score": 96, "abnormal_count": 0}})
		default:
			_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{}})
		}
	}))
	defer mockRouter.Close()

	m, err := ikuai.BuildFromRouter(ikuai.RouterSpec{
		Name: "test-router", Mode: "direct", BaseURL: mockRouter.URL, Token: "tok", Insecure: true, Timeout: 5,
	})
	if err != nil {
		t.Fatalf("build manager: %v", err)
	}
	ikuai.GetRegistry().Add("test-router", m)
	defer ikuai.GetRegistry().Remove("test-router")

	// 1. Verify whitelist mode blocks client safely with 400.
	macMode = 1
	c := app.NewContext(0)
	body1 := `{"mac":"aa:bb:cc:dd:ee:ff","minutes":30}`
	c.Request.Header.SetMethod(http.MethodPost)
	c.Request.SetRequestURI("/api/v1/ikuai/test-router/clients/block")
	c.Request.Header.SetContentTypeBytes([]byte("application/json"))
	c.Request.Header.SetContentLength(len(body1))
	c.Request.SetBodyString(body1)
	BlockClientTimed(context.Background(), c)
	if c.Response.StatusCode() != http.StatusBadRequest {
		t.Fatalf("expected 400 in whitelist mode, got %d body=%s", c.Response.StatusCode(), string(c.Response.Body()))
	}

	// 2. Switch to blacklist mode and block for 30 minutes.
	macMode = 0
	c2 := app.NewContext(0)
	body2 := `{"mac":"aa:bb:cc:dd:ee:ff","client_name":"kid-ipad","minutes":30,"reason":"bedtime"}`
	c2.Request.Header.SetMethod(http.MethodPost)
	c2.Request.SetRequestURI("/api/v1/ikuai/test-router/clients/block")
	c2.Request.Header.SetContentTypeBytes([]byte("application/json"))
	c2.Request.Header.SetContentLength(len(body2))
	c2.Request.SetBodyString(body2)
	BlockClientTimed(context.Background(), c2)
	if c2.Response.StatusCode() != http.StatusOK {
		t.Fatalf("expected 200 on block, got %d body=%s", c2.Response.StatusCode(), string(c2.Response.Body()))
	}
	if len(rules) != 1 || rules[0]["tagname"] != "IK_BLK_DDEEFF" {
		t.Fatalf("expected router rule created, got %+v", rules)
	}

	// 3. Backdate expires_at to the past and run ExpireTimedClientBlocks -> rule auto-removed!
	past := time.Now().Add(-2 * time.Minute)
	_ = db.GetDB().Model(&struct{}{}).Error
	if err := db.GetDB().Exec(`UPDATE timed_client_blocks SET expires_at = ?`, past).Error; err != nil {
		t.Fatalf("backdate expiry: %v", err)
	}
	if err := ExpireTimedClientBlocks(context.Background()); err != nil {
		t.Fatalf("expire failed: %v", err)
	}
	if len(rules) != 0 {
		t.Fatalf("expected expired rule auto-deleted from router, remaining=%+v", rules)
	}

	// 4. Verify GetHealthScore parses score=96.
	c3 := app.NewContext(0)
	c3.Request.SetRequestURI("/api/v1/ikuai/test-router/tools/health-score")
	GetHealthScore(context.Background(), c3)
	if c3.Response.StatusCode() != http.StatusOK || !strings.Contains(string(c3.Response.Body()), `"score":96`) {
		t.Fatalf("unexpected health score response: %d %s", c3.Response.StatusCode(), string(c3.Response.Body()))
	}

	// 5. Verify repeated 404 HTML responses from router are sanitized and never open circuit breaker.
	html404Router := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v4.0/iksyscheck:start" {
			w.Header().Set("Content-Type", "text/html")
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte("<html>\n<head><title>404 Not Found</title></head>\n<body>\n<center><h1>404 Not Found</h1></center>\n<hr><center>Nginx</center>\n</body>\n</html>\n"))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"score": 99, "abnormal_count": 0}})
	}))
	defer html404Router.Close()

	m404, err := ikuai.BuildFromRouter(ikuai.RouterSpec{
		Name: "html404-router", Mode: "direct", BaseURL: html404Router.URL, Token: "tok", Insecure: true, Timeout: 5,
	})
	if err != nil {
		t.Fatalf("build 404 manager: %v", err)
	}
	ikuai.GetRegistry().Add("html404-router", m404)
	defer ikuai.GetRegistry().Remove("html404-router")

	for i := 0; i < 6; i++ {
		c404 := app.NewContext(0)
		c404.Request.Header.Set("X-Ikuai-Router", "html404-router")
		c404.Request.Header.SetMethod(http.MethodPost)
		c404.Request.SetRequestURI("/api/v1/ikuai/html404-router/tools/health-score/run")
		c404.Request.SetBodyString(`{}`)
		RunHealthCheck(context.Background(), c404)
		if c404.Response.StatusCode() != http.StatusNotFound {
			t.Fatalf("iter %d: expected 404, got %d body=%s", i, c404.Response.StatusCode(), string(c404.Response.Body()))
		}
		if strings.Contains(strings.ToLower(string(c404.Response.Body())), "<html") {
			t.Fatalf("iter %d: raw HTML leaked in 404 body: %s", i, string(c404.Response.Body()))
		}
	}
	// Immediately after 6x 404s, a healthy GET must still succeed (circuit breaker must stay closed).
	cOk := app.NewContext(0)
	cOk.Request.Header.Set("X-Ikuai-Router", "html404-router")
	cOk.Request.Header.SetMethod(http.MethodGet)
	cOk.Request.SetRequestURI("/api/v1/ikuai/html404-router/tools/health-score")
	GetHealthScore(context.Background(), cOk)
	if cOk.Response.StatusCode() != http.StatusOK || !strings.Contains(string(cOk.Response.Body()), `"score":99`) {
		t.Fatalf("expected 200 after repeated 404s (breaker must stay closed), got %d body=%s", cOk.Response.StatusCode(), string(cOk.Response.Body()))
	}

	// 6. Verify GetSpeedtest & StartSpeedtest use Action API (/Action/call) instead of v4 REST /speedtest.
	var startedIface string
	speedSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/api/v4.0/speedtest" || r.URL.Path == "/api/v4.0/speedtest:start" {
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte("404 page not found"))
			return
		}
		if r.URL.Path == "/Action/call" {
			var req struct {
				FuncName string         `json:"func_name"`
				Action   string         `json:"action"`
				Param    map[string]any `json:"param"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			switch req.FuncName + "." + req.Action {
			case "speedtest.show":
				w.WriteHeader(http.StatusOK)
				_ = json.NewEncoder(w).Encode(map[string]any{
					"code": 0, "message": "Success",
					"results": map[string]any{
						"interface": []map[string]any{{"interface": "wan1", "isp": "CUCC", "ip": "114.244.79.71"}},
						"recent_data": map[string]any{"data": []any{}},
					},
				})
			case "speedtest.start":
				startedIface, _ = req.Param["interface"].(string)
				w.WriteHeader(http.StatusOK)
				_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "message": "Success"})
			default:
				w.WriteHeader(http.StatusOK)
				_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "message": "Success"})
			}
			return
		}
		w.WriteHeader(http.StatusOK)
		_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "message": "Success"})
	}))
	defer speedSrv.Close()

	mSp, err := ikuai.BuildFromRouter(ikuai.RouterSpec{
		Name: "speedtest-router", Mode: "direct", BaseURL: speedSrv.URL, Token: "tok", Insecure: true, Timeout: 5,
	})
	if err != nil {
		t.Fatalf("build speedtest manager: %v", err)
	}
	ikuai.GetRegistry().Add("speedtest-router", mSp)
	defer ikuai.GetRegistry().Remove("speedtest-router")

	cSpGet := app.NewContext(0)
	cSpGet.Request.Header.Set("X-Ikuai-Router", "speedtest-router")
	cSpGet.Request.SetRequestURI("/api/v1/ikuai/speedtest-router/tools/speedtest")
	GetSpeedtest(context.Background(), cSpGet)
	if cSpGet.Response.StatusCode() != http.StatusOK || !strings.Contains(string(cSpGet.Response.Body()), `"wan1"`) {
		t.Fatalf("expected 200 speedtest info via Action API, got %d %s", cSpGet.Response.StatusCode(), string(cSpGet.Response.Body()))
	}

	cSpBody := `{"interface":"wan2"}`
	cSpStart := app.NewContext(0)
	cSpStart.Request.Header.Set("X-Ikuai-Router", "speedtest-router")
	cSpStart.Request.Header.SetMethod(http.MethodPost)
	cSpStart.Request.SetRequestURI("/api/v1/ikuai/speedtest-router/tools/speedtest")
	cSpStart.Request.Header.SetContentTypeBytes([]byte("application/json"))
	cSpStart.Request.Header.SetContentLength(len(cSpBody))
	cSpStart.Request.SetBodyString(cSpBody)
	StartSpeedtest(context.Background(), cSpStart)
	if cSpStart.Response.StatusCode() != http.StatusOK || startedIface != "wan2" {
		t.Fatalf("expected 200 speedtest.start for wan2, got status=%d iface=%s body=%s", cSpStart.Response.StatusCode(), startedIface, string(cSpStart.Response.Body()))
	}
}

func TestOverviewFallsBackToSystemLogsWhenNoticeEmpty(t *testing.T) {
	dir := t.TempDir()
	if err := db.Init(&conf.DatabaseConfig{Driver: "sqlite", DBName: dir + "/test.db"}); err != nil {
		t.Fatalf("db init: %v", err)
	}
	defer func() { _ = db.Close() }()

	mockRouter := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/v4.0/monitoring/system":
			_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"sysinfo": map[string]any{"cpu": []string{"10%"}}}})
		case "/api/v4.0/log/notice":
			_ = json.NewEncoder(w).Encode(map[string]any{"data": []any{}, "total": 0})
		case "/api/v4.0/log/system":
			_ = json.NewEncoder(w).Encode(map[string]any{"data": []map[string]any{{"id": 1, "content": "系统启动", "timestamp": 1797782520}}, "total": 1})
		default:
			_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{}})
		}
	}))
	defer mockRouter.Close()

	m, err := ikuai.BuildFromRouter(ikuai.RouterSpec{
		Name: "log-fallback-router", Mode: "direct", BaseURL: mockRouter.URL, Token: "tok", Insecure: true, Timeout: 5,
	})
	if err != nil {
		t.Fatalf("build manager: %v", err)
	}
	ikuai.GetRegistry().Add("log-fallback-router", m)
	defer ikuai.GetRegistry().Remove("log-fallback-router")

	b, err := buildOverviewPayload(context.Background(), m)
	if err != nil {
		t.Fatalf("buildOverviewPayload failed: %v", err)
	}
	var payload map[string]any
	if err := json.Unmarshal(b, &payload); err != nil {
		t.Fatalf("unmarshal overview payload: %v", err)
	}
	arr, _ := payload["notices"].([]any)
	if len(arr) != 1 {
		t.Fatalf("expected 1 system log fallback entry in overview.notices, got payload=%s", string(b))
	}
}

func jsonNum(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}
