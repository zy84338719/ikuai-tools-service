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

func TestDockerHelpers(t *testing.T) {
	// 1. Image ref splitting.
	r, ns, n, tag := SplitImageRef("gdy666/lucky:latest")
	if r != "gdy666/lucky" || ns != "gdy666" || n != "lucky" || tag != "latest" {
		t.Fatalf("unexpected split: %q %q %q %q", r, ns, n, tag)
	}
	r, ns, n, tag = SplitImageRef("nginx:1.27")
	if r != "nginx" || ns != "library" || n != "nginx" || tag != "1.27" {
		t.Fatalf("unexpected library split: %q %q %q %q", r, ns, n, tag)
	}

	// 2. iKuai string encoding without double encoding.
	if got := EncodeIkuaiDockerStr("-c /etc/app.conf"); got != "-c%20/etc/app.conf" {
		t.Fatalf("unexpected encode: %q", got)
	}
	if got := EncodeIkuaiDockerStr("-c%20/etc/app.conf"); got != "-c%20/etc/app.conf" {
		t.Fatalf("must not double-encode %%20: %q", got)
	}

	// 3. ParseDockerList handles iKuai empty-object containers:{} gracefully.
	list := ParseDockerList(json.RawMessage(`{"results":{"data":[{"name":"flatnas","tag":"latest","containers":{}}]}}`), "data")
	if len(list) != 1 || list[0]["name"] != "flatnas" {
		t.Fatalf("unexpected parsed docker list: %+v", list)
	}

	// 4. Digest & Semver parsing.
	if NormalizeDigest("sha256:ABCD1234") != "abcd1234" {
		t.Fatal("unexpected digest normalize")
	}
	p1, n1, s1, ok1 := parseSemverTag("1.37.5")
	p2, n2, s2, ok2 := parseSemverTag("1.37.6")
	if !ok1 || !ok2 || p1 != p2 || s1 != s2 || compareNumericSemver(n2, n1) <= 0 {
		t.Fatalf("semver compare failed: %v vs %v", n1, n2)
	}
	_, _, sAlp, _ := parseSemverTag("1.37.6-alpine")
	if sAlp == s1 {
		t.Fatal("expected distinct suffix for alpine variant")
	}
	if _, _, _, ok := parseSemverTag("latest"); ok {
		t.Fatal("expected latest to be ignored by semver parser")
	}
	_, na, _, _ := parseSemverTag("2.9.0")
	_, nb, _, _ := parseSemverTag("2.10.0")
	if compareNumericSemver(nb, na) <= 0 {
		t.Fatal("expected 2.10.0 > 2.9.0 numerically")
	}
}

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
}
