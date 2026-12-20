package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/zy84338719/ikuai-tools-service/internal/ikuai"
)

func TestDiskManagementHandlersEndToEnd(t *testing.T) {
	var lastAction string
	mockRouter := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		var req struct {
			FuncName string         `json:"func_name"`
			Action   string         `json:"action"`
			Param    map[string]any `json:"param"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		if req.FuncName != "disk_mgmt" {
			_, _ = w.Write([]byte(`{"code":3001,"message":"wrong func_name"}`))
			return
		}
		lastAction = req.Action
		switch req.Action {
		case "show":
			_, _ = w.Write([]byte(`{"code":0,"results":{"data":[{"type":"dos","disk":"nda","system":1,"block_size":512,"model":"Fanxiang S500Pro 512GB  ","size":512110190592,"partition":[{"name":"nda3","type":0,"filesys":{"fs_type":"ext4","fs_uuid":"u3"},"size":52428800,"mounted":{"mt_purpose":"0","mt_total":"45520896","mt_used":"1772544","mt_uses":"4","mt_avail":"40078336","mt_name":""},"formating":0},{"name":"nda8","type":2,"filesys":{"fs_type":"ext4","fs_uuid":"u8"},"size":469047269888,"mounted":{"mt_purpose":"1","mt_total":"460535721984","mt_used":"353019805696","mt_uses":"81","mt_avail":"84046778368","mt_name":"disk"},"formating":0}]}]}}`))
		case "partition_disk", "partition_format", "partition_set":
			_, _ = w.Write([]byte(`{"code":0,"results":{"ok":true}}`))
		default:
			_, _ = w.Write([]byte(`{"code":3001,"message":"unknown action"}`))
		}
	}))
	defer mockRouter.Close()

	m, err := ikuai.BuildFromRouter(ikuai.RouterSpec{
		Name: "disk-r1", Mode: "direct", BaseURL: mockRouter.URL, Token: "tok", Insecure: true, Timeout: 5,
	})
	if err != nil {
		t.Fatalf("BuildFromRouter: %v", err)
	}
	ikuai.GetRegistry().Add("disk-r1", m)
	defer ikuai.GetRegistry().Remove("disk-r1")

	// 1. ListDisks returns normalized disks & KPIs.
	c1 := app.NewContext(0)
	c1.Request.SetRequestURI("/api/v1/ikuai/disk-r1/disks")
	ListDisks(context.Background(), c1)
	if c1.Response.StatusCode() != http.StatusOK || !strings.Contains(string(c1.Response.Body()), `"Fanxiang S500Pro 512GB"`) {
		t.Fatalf("ListDisks unexpected: %d %s", c1.Response.StatusCode(), string(c1.Response.Body()))
	}

	// 2. BindDiskPartition on nda8 succeeds.
	c2 := app.NewContext(0)
	b2 := `{"part":"nda8","mt_purpose":1,"mt_name":"storage"}`
	c2.Request.Header.SetMethod(http.MethodPost)
	c2.Request.SetRequestURI("/api/v1/ikuai/disk-r1/disks/bind")
	c2.Request.Header.SetContentTypeBytes([]byte("application/json"))
	c2.Request.Header.SetContentLength(len(b2))
	c2.Request.SetBodyString(b2)
	BindDiskPartition(context.Background(), c2)
	if c2.Response.StatusCode() != http.StatusOK || lastAction != "partition_set" {
		t.Fatalf("BindDiskPartition unexpected: %d %s", c2.Response.StatusCode(), string(c2.Response.Body()))
	}

	// 3. PartitionDisk sets trailing part2=0 and flags requires_restart on system disk.
	c3 := app.NewContext(0)
	b3 := `{"disk":"nda","sizes_gb":[200,200]}`
	c3.Request.Header.SetMethod(http.MethodPost)
	c3.Request.SetRequestURI("/api/v1/ikuai/disk-r1/disks/partition")
	c3.Request.Header.SetContentTypeBytes([]byte("application/json"))
	c3.Request.Header.SetContentLength(len(b3))
	c3.Request.SetBodyString(b3)
	PartitionDisk(context.Background(), c3)
	if c3.Response.StatusCode() != http.StatusOK || !strings.Contains(string(c3.Response.Body()), `"requires_restart":true`) {
		t.Fatalf("PartitionDisk unexpected: %d %s", c3.Response.StatusCode(), string(c3.Response.Body()))
	}

	// 4. FormatDiskPartition on nda8 succeeds.
	c4 := app.NewContext(0)
	b4 := `{"part":"nda8"}`
	c4.Request.Header.SetMethod(http.MethodPost)
	c4.Request.SetRequestURI("/api/v1/ikuai/disk-r1/disks/format")
	c4.Request.Header.SetContentTypeBytes([]byte("application/json"))
	c4.Request.Header.SetContentLength(len(b4))
	c4.Request.SetBodyString(b4)
	FormatDiskPartition(context.Background(), c4)
	if c4.Response.StatusCode() != http.StatusOK || lastAction != "partition_format" {
		t.Fatalf("FormatDiskPartition unexpected: %d %s", c4.Response.StatusCode(), string(c4.Response.Body()))
	}
}
