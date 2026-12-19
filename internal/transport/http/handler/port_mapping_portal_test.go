package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/zy84338719/ikuai-tools-service/internal/conf"
	"github.com/zy84338719/ikuai-tools-service/internal/ikuai"
	"github.com/zy84338719/ikuai-tools-service/internal/repo/db"
)

func TestParsePortRangesAndConflicts(t *testing.T) {
	rs, err := ParsePortRanges("80, 443, 8000-8010")
	if err != nil || len(rs) != 3 || rs[2].Lo != 8000 || rs[2].Hi != 8010 {
		t.Fatalf("unexpected port ranges: %+v err=%v", rs, err)
	}
	if _, err := ParsePortRanges("9000-8000"); err == nil {
		t.Fatal("expected error for inverted range")
	}
	if _, err := ParsePortRanges("70000"); err == nil {
		t.Fatal("expected error for out-of-range port")
	}

	rules := []map[string]any{
		{"id": 1, "tagname": "web", "interface": "wan1", "protocol": "tcp", "wan_port": "8080", "lan_port": "80"},
		{"id": 2, "tagname": "api", "interface": "wan1", "protocol": "tcp+udp", "wan_port": "8080-8090", "lan_port": "8080-8090"},
		{"id": 3, "tagname": "udp-only", "interface": "wan1", "protocol": "udp", "wan_port": "8080", "lan_port": "8080"},
		{"id": 4, "tagname": "wan2-ok", "interface": "wan2", "protocol": "tcp", "wan_port": "8080", "lan_port": "80"},
	}
	confs := DetectPortConflicts(rules)
	// Rule 1 (wan1 tcp 8080) conflicts with Rule 2 (wan1 tcp+udp 8080-8090);
	// Rule 3 (wan1 udp 8080) conflicts with Rule 2 (wan1 tcp+udp 8080-8090);
	// Rule 4 (wan2) does NOT conflict with any wan1 rule.
	if len(confs) != 2 {
		t.Fatalf("expected 2 conflicts, got %d: %+v", len(confs), confs)
	}
}

func TestManagedPortMappingConflictAndAnnouncementXSS(t *testing.T) {
	dir := t.TempDir()
	if err := db.Init(&conf.DatabaseConfig{Driver: "sqlite", DBName: dir + "/portal.db"}); err != nil {
		t.Fatalf("db init: %v", err)
	}
	defer func() { _ = db.Close() }()

	rules := []map[string]any{
		{"id": 1, "tagname": "existing", "interface": "wan1", "protocol": "tcp", "wan_port": "9000", "lan_addr": "10.10.30.10", "lan_port": "80", "enabled": "yes"},
	}
	nextID := 2
	mockRouter := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.URL.Path == "/api/v4.0/network/dnat/rules" && r.Method == http.MethodGet:
			_ = json.NewEncoder(w).Encode(map[string]any{"data": rules})
		case r.URL.Path == "/api/v4.0/network/dnat/rules" && r.Method == http.MethodPost:
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			body["id"] = nextID
			nextID++
			rules = append(rules, body)
			_ = json.NewEncoder(w).Encode(map[string]any{"rowid": body["id"], "message": "Success"})
		default:
			_ = json.NewEncoder(w).Encode(map[string]any{"message": "Success"})
		}
	}))
	defer mockRouter.Close()

	m, err := ikuai.BuildFromRouter(ikuai.RouterSpec{
		Name: "pm-router", Mode: "direct", BaseURL: mockRouter.URL, Token: "tok", Insecure: true, Timeout: 5,
	})
	if err != nil {
		t.Fatalf("build manager: %v", err)
	}
	ikuai.GetRegistry().Add("pm-router", m)
	defer ikuai.GetRegistry().Remove("pm-router")

	// 1. Conflicting create on wan1/tcp 9000 must be rejected with 409!
	c1 := app.NewContext(0)
	b1 := `{"tagname":"dup","interface":"wan1","protocol":"tcp","wan_port":"9000","lan_addr":"10.10.30.20","lan_port":"8080"}`
	c1.Request.Header.SetMethod(http.MethodPost)
	c1.Request.SetRequestURI("/api/v1/ikuai/pm-router/port-mappings")
	c1.Request.Header.SetContentTypeBytes([]byte("application/json"))
	c1.Request.Header.SetContentLength(len(b1))
	c1.Request.SetBodyString(b1)
	CreatePortMappingManaged(context.Background(), c1)
	if c1.Response.StatusCode() != http.StatusConflict {
		t.Fatalf("expected 409 port conflict, got %d body=%s", c1.Response.StatusCode(), string(c1.Response.Body()))
	}

	// 2. Non-conflicting create on wan1/tcp 9443 succeeds and creates ledger row.
	c2 := app.NewContext(0)
	b2 := `{"tagname":"nas-https","interface":"wan1","protocol":"tcp","wan_port":"9443","lan_addr":"10.10.30.253","lan_port":"5666","owner":"dev"}`
	c2.Request.Header.SetMethod(http.MethodPost)
	c2.Request.SetRequestURI("/api/v1/ikuai/pm-router/port-mappings")
	c2.Request.Header.SetContentTypeBytes([]byte("application/json"))
	c2.Request.Header.SetContentLength(len(b2))
	c2.Request.SetBodyString(b2)
	CreatePortMappingManaged(context.Background(), c2)
	if c2.Response.StatusCode() != http.StatusOK {
		t.Fatalf("expected 200 create, got %d body=%s", c2.Response.StatusCode(), string(c2.Response.Body()))
	}

	// 3. Announcement strips HTML/script tags cleanly.
	c3 := app.NewContext(0)
	b3 := `{"title":"<b>维护通知</b>","content":"<script>alert(1)</script>今晚 02:00 升级"}`
	c3.Request.Header.SetMethod(http.MethodPost)
	c3.Request.SetRequestURI("/api/v1/portal/announcements")
	c3.Request.Header.SetContentTypeBytes([]byte("application/json"))
	c3.Request.Header.SetContentLength(len(b3))
	c3.Request.SetBodyString(b3)
	CreateAnnouncement(context.Background(), c3)
	if c3.Response.StatusCode() != http.StatusOK || strings.Contains(string(c3.Response.Body()), "<script>") {
		t.Fatalf("expected sanitized announcement, got %d %s", c3.Response.StatusCode(), string(c3.Response.Body()))
	}
}
