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

func TestVirtualMachineHandlersEndToEnd(t *testing.T) {
	mockRouter := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		var req struct {
			FuncName string         `json:"func_name"`
			Action   string         `json:"action"`
			Param    map[string]any `json:"param"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		if req.FuncName != "qemu" {
			_, _ = w.Write([]byte(`{"code":3001,"message":"wrong func_name"}`))
			return
		}
		switch req.Action {
		case "show":
			if req.Param["TYPE"] == "total,data" {
				_, _ = w.Write([]byte(`{"code":0,"results":{"total":1,"data":[{"id":1,"name":"jumpserver","status":1,"vnc_port":5901,"mem_size":4096,"cpu_cores":2}]}}`))
				return
			}
			if req.Param["TYPE"] == "snapshot" {
				_, _ = w.Write([]byte(`{"code":0,"results":{"snapshot":[{"name":"init-snap","created_at":1797177722}]}}`))
				return
			}
			_, _ = w.Write([]byte(`{"code":0,"results":{"partlist":[{"f_name":"disk"}],"interface":[["lan1"]]}}`))
		case "snapshot":
			_, _ = w.Write([]byte(`{"code":0,"results":{"ok":true,"action":` + `"` + firstStr(req.Param, "action") + `"` + `}}`))
		case "up", "down", "add", "edit", "del":
			_, _ = w.Write([]byte(`{"code":0,"results":{"ok":true}}`))
		case "check_env":
			_, _ = w.Write([]byte(`{"code":0,"message":"Success"}`))
		default:
			_, _ = w.Write([]byte(`{"code":3001,"message":"invalid action"}`))
		}
	}))
	defer mockRouter.Close()

	m, err := ikuai.BuildFromRouter(ikuai.RouterSpec{
		Name: "vm-r1", Mode: "direct", BaseURL: mockRouter.URL, Token: "tok", Insecure: true, Timeout: 5,
	})
	if err != nil {
		t.Fatalf("BuildFromRouter: %v", err)
	}
	ikuai.GetRegistry().Add("vm-r1", m)
	defer ikuai.GetRegistry().Remove("vm-r1")

	// 1. List VMs
	c1 := app.NewContext(0)
	c1.Request.SetRequestURI("/api/v1/ikuai/vm-r1/vm")
	ListVirtualMachines(context.Background(), c1)
	if c1.Response.StatusCode() != http.StatusOK || !strings.Contains(string(c1.Response.Body()), `"jumpserver"`) {
		t.Fatalf("ListVirtualMachines unexpected: %d %s", c1.Response.StatusCode(), string(c1.Response.Body()))
	}

	// 2. Console info returns /vnc/index.html?5901
	c2 := app.NewContext(0)
	c2.Request.SetRequestURI("/api/v1/ikuai/vm-r1/vm/1/console")
	c2.Params = param.Params{{Key: "id", Value: "1"}}
	GetVirtualMachineConsoleInfo(context.Background(), c2)
	if c2.Response.StatusCode() != http.StatusOK || !strings.Contains(string(c2.Response.Body()), `/vnc/index.html?5901`) {
		t.Fatalf("GetVirtualMachineConsoleInfo unexpected: %d %s", c2.Response.StatusCode(), string(c2.Response.Body()))
	}

	// 3. Snapshot create action
	c3 := app.NewContext(0)
	b3 := `{"action":"create","snapshot_name":"before-upgrade"}`
	c3.Request.Header.SetMethod(http.MethodPost)
	c3.Request.SetRequestURI("/api/v1/ikuai/vm-r1/vm/1/snapshots")
	c3.Params = param.Params{{Key: "id", Value: "1"}}
	c3.Request.Header.SetContentTypeBytes([]byte("application/json"))
	c3.Request.Header.SetContentLength(len(b3))
	c3.Request.SetBodyString(b3)
	VirtualMachineSnapshotAction(context.Background(), c3)
	if c3.Response.StatusCode() != http.StatusOK || !strings.Contains(string(c3.Response.Body()), `"create"`) {
		t.Fatalf("VirtualMachineSnapshotAction unexpected: %d %s", c3.Response.StatusCode(), string(c3.Response.Body()))
	}

	// 4. Force-down action passes force=1
	c4 := app.NewContext(0)
	c4.Request.Header.SetMethod(http.MethodPost)
	c4.Request.SetRequestURI("/api/v1/ikuai/vm-r1/vm/1/force-down")
	c4.Params = param.Params{{Key: "id", Value: "1"}, {Key: "action", Value: "force-down"}}
	VirtualMachineAction(context.Background(), c4)
	if c4.Response.StatusCode() != http.StatusOK {
		t.Fatalf("VirtualMachineAction force-down unexpected: %d %s", c4.Response.StatusCode(), string(c4.Response.Body()))
	}
}
