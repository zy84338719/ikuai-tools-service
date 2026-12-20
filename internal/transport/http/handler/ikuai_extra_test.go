package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/route/param"
	"github.com/zy84338719/ikuai-tools-service/internal/ikuai"
)

func TestRemainingCapabilitiesHandlersEndToEnd(t *testing.T) {
	mockRouter := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		var req struct {
			FuncName string         `json:"func_name"`
			Action   string         `json:"action"`
			Param    map[string]any `json:"param"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		switch req.FuncName {
		case "api_tokens":
			if req.Action == "show" && req.Param["TYPE"] == "total,data" {
				_, _ = w.Write([]byte(`{"code":0,"results":{"total":1,"data":[{"id":1,"tagname":"ai","username":"zhangyi","enabled":"yes","expires_at":0}]}}`))
				return
			}
			_, _ = w.Write([]byte(`{"code":0,"results":{"taskid":"tok-1"}}`))
		case "file_mgmt":
			_, _ = w.Write([]byte(`{"code":0,"results":{"data":[{"f_name":"disk","st_type":0,"st_size":100}]}}`))
		case "tcpdump":
			if req.Param["TYPE"] == "interface" {
				_, _ = w.Write([]byte(`{"code":0,"results":{"interface":[["lan1"],["wan1"]]}}`))
				return
			}
			_, _ = w.Write([]byte(`{"code":0,"results":{"data":[],"total":0}}`))
		case "Ping", "Traceroute":
			if req.Action == "show" && req.Param["TYPE"] == "interface" {
				_, _ = w.Write([]byte(`{"code":0,"results":{"interface":[["auto"],["lan1"],["wan1"]]}}`))
				return
			}
			_, _ = w.Write([]byte(`{"code":0,"results":{"ok":true}}`))
		case "igmp_proxy", "iptv", "udp_proxy", "speedtest", "iperf":
			_, _ = w.Write([]byte(`{"code":0,"results":{"ok":true}}`))
		default:
			_, _ = w.Write([]byte(`{"code":3001,"message":"unknown"}`))
		}
	}))
	defer mockRouter.Close()

	m, err := ikuai.BuildFromRouter(ikuai.RouterSpec{
		Name: "extra-r1", Mode: "direct", BaseURL: mockRouter.URL, Token: "tok", Insecure: true, Timeout: 5,
	})
	if err != nil {
		t.Fatalf("BuildFromRouter: %v", err)
	}
	ikuai.GetRegistry().Add("extra-r1", m)
	defer ikuai.GetRegistry().Remove("extra-r1")

	// 1. ListAPITokens + CreateAPIToken
	c1 := app.NewContext(0)
	c1.Request.SetRequestURI("/api/v1/ikuai/extra-r1/api-tokens")
	ListAPITokens(context.Background(), c1)
	if c1.Response.StatusCode() != http.StatusOK || !strings.Contains(string(c1.Response.Body()), `"tagname":"ai"`) {
		t.Fatalf("ListAPITokens unexpected: %d %s", c1.Response.StatusCode(), string(c1.Response.Body()))
	}

	c2 := app.NewContext(0)
	b2 := `{"tagname":"ci","permissions":"rw","expires_at":30,"comment":"build"}`
	c2.Request.Header.SetMethod(http.MethodPost)
	c2.Request.SetRequestURI("/api/v1/ikuai/extra-r1/api-tokens")
	c2.Request.Header.SetContentTypeBytes([]byte("application/json"))
	c2.Request.Header.SetContentLength(len(b2))
	c2.Request.SetBodyString(b2)
	CreateAPIToken(context.Background(), c2)
	if c2.Response.StatusCode() != http.StatusOK || !strings.Contains(string(c2.Response.Body()), `"taskid":"tok-1"`) {
		t.Fatalf("CreateAPIToken unexpected: %d %s", c2.Response.StatusCode(), string(c2.Response.Body()))
	}

	// 2. ListManagedFiles
	c3 := app.NewContext(0)
	c3.Request.SetRequestURI("/api/v1/ikuai/extra-r1/files?path=/")
	ListManagedFiles(context.Background(), c3)
	if c3.Response.StatusCode() != http.StatusOK || !strings.Contains(string(c3.Response.Body()), `"disk"`) {
		t.Fatalf("ListManagedFiles unexpected: %d %s", c3.Response.StatusCode(), string(c3.Response.Body()))
	}

	// 3. ListPacketCaptures + GetDiagnosticInterfaces
	c4 := app.NewContext(0)
	c4.Request.SetRequestURI("/api/v1/ikuai/extra-r1/captures")
	ListPacketCaptures(context.Background(), c4)
	if c4.Response.StatusCode() != http.StatusOK {
		t.Fatalf("ListPacketCaptures unexpected: %d %s", c4.Response.StatusCode(), string(c4.Response.Body()))
	}

	c5 := app.NewContext(0)
	c5.Request.SetRequestURI("/api/v1/ikuai/extra-r1/diagnostics/interfaces")
	GetDiagnosticInterfaces(context.Background(), c5)
	if c5.Response.StatusCode() != http.StatusOK || !strings.Contains(string(c5.Response.Body()), `"lan1"`) {
		t.Fatalf("GetDiagnosticInterfaces unexpected: %d %s", c5.Response.StatusCode(), string(c5.Response.Body()))
	}

	// 4. StartPingTest dry-run
	c6 := app.NewContext(0)
	b6 := `{"host":"1.1.1.1"}`
	c6.Request.Header.SetMethod(http.MethodPost)
	c6.Request.SetRequestURI("/api/v1/ikuai/extra-r1/diagnostics/ping?dry_run=1")
	c6.Request.Header.SetContentTypeBytes([]byte("application/json"))
	c6.Request.Header.SetContentLength(len(b6))
	c6.Request.SetBodyString(b6)
	c6.Params = param.Params{}
	StartPingTest(context.Background(), c6)
	if c6.Response.StatusCode() != http.StatusOK || !strings.Contains(string(c6.Response.Body()), `"dry_run":true`) {
		t.Fatalf("StartPingTest dry-run unexpected: %d %s", c6.Response.StatusCode(), string(c6.Response.Body()))
	}
}
