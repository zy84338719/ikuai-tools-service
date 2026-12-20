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

func TestNetOpsHandlersEndToEnd(t *testing.T) {
	mockRouter := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		var req struct {
			FuncName string         `json:"func_name"`
			Action   string         `json:"action"`
			Param    map[string]any `json:"param"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		switch req.FuncName {
		case "arp":
			if req.Action == "show" {
				_, _ = w.Write([]byte(`{"code":0,"results":{"total":1,"data":[{"id":1,"ip_addr":"10.10.30.26","mac":"00:15:5d:1e:1e:09","bind_type":"1"}]}}`))
				return
			}
			_, _ = w.Write([]byte(`{"code":0,"results":{"ok":true}}`))
		case "dns_replace":
			_, _ = w.Write([]byte(`{"code":0,"results":{"total":1,"data":[{"id":1,"interface":"wan1","dns1":"119.29.29.29","enabled":"yes"}]}}`))
		case "dhcp_server":
			_, _ = w.Write([]byte(`{"code":0,"results":{"data":[{"id":1,"tagname":"lan1","enabled":"yes"}]}}`))
		case "monitor_app_flow":
			_, _ = w.Write([]byte(`{"code":0,"results":{"proto1_flow":[{"proto":"3000000:3499999","total":5223052601073}]}}`))
		case "webuser":
			_, _ = w.Write([]byte(`{"code":0,"results":{"total":1,"data":[{"id":1,"username":"admin"}]}}`))
		case "register":
			_, _ = w.Write([]byte(`{"code":0,"results":{"data":[{"id":1,"comment":"MurphyStudio"}]}}`))
		default:
			_, _ = w.Write([]byte(`{"code":3001,"message":"unknown"}`))
		}
	}))
	defer mockRouter.Close()

	m, err := ikuai.BuildFromRouter(ikuai.RouterSpec{
		Name: "netops-r1", Mode: "direct", BaseURL: mockRouter.URL, Token: "tok", Insecure: true, Timeout: 5,
	})
	if err != nil {
		t.Fatalf("BuildFromRouter: %v", err)
	}
	ikuai.GetRegistry().Add("netops-r1", m)
	defer ikuai.GetRegistry().Remove("netops-r1")

	c1 := app.NewContext(0)
	c1.Request.SetRequestURI("/api/v1/ikuai/netops-r1/arp")
	ListARPEntries(context.Background(), c1)
	if c1.Response.StatusCode() != http.StatusOK || !strings.Contains(string(c1.Response.Body()), `"10.10.30.26"`) {
		t.Fatalf("ListARPEntries: %d %s", c1.Response.StatusCode(), string(c1.Response.Body()))
	}

	c2 := app.NewContext(0)
	c2.Request.SetRequestURI("/api/v1/ikuai/netops-r1/arp/1/down")
	c2.Params = param.Params{{Key: "id", Value: "1"}, {Key: "action", Value: "down"}}
	ARPEntryAction(context.Background(), c2)
	if c2.Response.StatusCode() != http.StatusOK {
		t.Fatalf("ARPEntryAction: %d %s", c2.Response.StatusCode(), string(c2.Response.Body()))
	}

	c3 := app.NewContext(0)
	c3.Request.SetRequestURI("/api/v1/ikuai/netops-r1/monitoring/app-flow")
	GetAppFlowSummary(context.Background(), c3)
	if c3.Response.StatusCode() != http.StatusOK || !strings.Contains(string(c3.Response.Body()), `"proto1_flow"`) {
		t.Fatalf("GetAppFlowSummary: %d %s", c3.Response.StatusCode(), string(c3.Response.Body()))
	}

	c4 := app.NewContext(0)
	c4.Request.SetRequestURI("/api/v1/ikuai/netops-r1/cloud-binding")
	GetCloudServiceBinding(context.Background(), c4)
	if c4.Response.StatusCode() != http.StatusOK || !strings.Contains(string(c4.Response.Body()), `"MurphyStudio"`) {
		t.Fatalf("GetCloudServiceBinding: %d %s", c4.Response.StatusCode(), string(c4.Response.Body()))
	}
}
