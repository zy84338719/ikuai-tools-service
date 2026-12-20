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

func TestDockerImageAndNetworkInUseProtection(t *testing.T) {
	mockRouter := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		var req struct {
			FuncName string         `json:"func_name"`
			Action   string         `json:"action"`
			Param    map[string]any `json:"param"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		switch req.FuncName {
		case "docker_image":
			if req.Action == "show" {
				_, _ = w.Write([]byte(`{"code":0,"results":{"data":[{"name":"gdy666/lucky","tag":"latest","id":"abc","container_count":1}]}}`))
				return
			}
			_, _ = w.Write([]byte(`{"code":0,"message":"Success"}`))
		case "docker_network":
			if req.Action == "show" {
				_, _ = w.Write([]byte(`{"code":0,"results":{"data":[{"id":"net1","name":"doc_docker","containers":["lucky"]}]}}`))
				return
			}
			_, _ = w.Write([]byte(`{"code":0,"message":"Success"}`))
		case "docker_container":
			_, _ = w.Write([]byte(`{"code":0,"results":{"data":[{"id":"c1","name":"lucky","image":"gdy666/lucky:latest","state":"running"}]}}`))
		default:
			_, _ = w.Write([]byte(`{"code":0,"results":{}}`))
		}
	}))
	defer mockRouter.Close()

	m, err := ikuai.BuildFromRouter(ikuai.RouterSpec{
		Name: "dkr-router", Mode: "direct", BaseURL: mockRouter.URL, Token: "tok", Insecure: true, Timeout: 5,
	})
	if err != nil {
		t.Fatalf("build manager: %v", err)
	}
	ikuai.GetRegistry().Add("dkr-router", m)
	defer ikuai.GetRegistry().Remove("dkr-router")

	// 1. Deleting an in-use image must be rejected with 409 Conflict.
	c1 := app.NewContext(0)
	b1 := `{"namespace":"gdy666","name":"lucky","tag":"latest"}`
	c1.Request.Header.SetMethod(http.MethodPost)
	c1.Request.SetRequestURI("/api/v1/ikuai/dkr-router/docker/images/delete")
	c1.Request.Header.SetContentTypeBytes([]byte("application/json"))
	c1.Request.Header.SetContentLength(len(b1))
	c1.Request.SetBodyString(b1)
	DeleteDockerImage(context.Background(), c1)
	if c1.Response.StatusCode() != http.StatusConflict {
		t.Fatalf("expected 409 deleting in-use image, got %d %s", c1.Response.StatusCode(), string(c1.Response.Body()))
	}

	// 2. Deleting a network with active containers must be rejected with 409 Conflict.
	c2 := app.NewContext(0)
	c2.Request.Header.SetMethod(http.MethodDelete)
	c2.Request.SetRequestURI("/api/v1/ikuai/dkr-router/docker/networks/net1")
	c2.Params = param.Params{{Key: "id", Value: "net1"}}
	DeleteDockerNetwork(context.Background(), c2)
	if c2.Response.StatusCode() != http.StatusConflict {
		t.Fatalf("expected 409 deleting in-use network, got %d %s", c2.Response.StatusCode(), string(c2.Response.Body()))
	}

	// 3. ListDockerContainers returns 200.
	c3 := app.NewContext(0)
	c3.Request.SetRequestURI("/api/v1/ikuai/dkr-router/docker/containers")
	ListDockerContainers(context.Background(), c3)
	if c3.Response.StatusCode() != http.StatusOK || !strings.Contains(string(c3.Response.Body()), `"lucky"`) {
		t.Fatalf("unexpected container list response: %d %s", c3.Response.StatusCode(), string(c3.Response.Body()))
	}

	// 4. ListDockerContainers in dry_run returns preview without hitting mockRouter.
	c4 := app.NewContext(0)
	c4.Request.SetRequestURI("/api/v1/ikuai/dkr-router/docker/containers?dry_run=1")
	ListDockerContainers(context.Background(), c4)
	if c4.Response.StatusCode() != http.StatusOK || !strings.Contains(string(c4.Response.Body()), `"dry_run":true`) {
		t.Fatalf("unexpected dry-run container list response: %d %s", c4.Response.StatusCode(), string(c4.Response.Body()))
	}
}
