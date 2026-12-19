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
}

func jsonNum(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}
