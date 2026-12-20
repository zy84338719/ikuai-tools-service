package handler

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/zy84338719/ikuai-tools-service/internal/pkg/resp"
)

func firstInt(m map[string]any, keys ...string) int {
	for _, k := range keys {
		if v, ok := m[k]; ok && v != nil {
			switch n := v.(type) {
			case float64:
				return int(n)
			case int:
				return n
			case int64:
				return int(n)
			case string:
				if parsed, err := strconv.Atoi(strings.TrimSpace(n)); err == nil {
					return parsed
				}
			}
		}
	}
	return 0
}

// ── iKuai 4.0 Native Virtual Machine (QEMU / KVM) API ────────────────────────
// Backed by func_name="qemu" over root /Action/call (works on Direct & Agent routers).

// ListVirtualMachines returns all configured QEMU/KVM virtual machines (qemu.show TYPE=total,data).
func ListVirtualMachines(ctx context.Context, c *app.RequestContext) {
	handleDockerRaw(ctx, c, "qemu", "show", map[string]any{
		"TYPE": "total,data",
	})
}

// GetVirtualMachineResources returns available storage partitions, network bridges,
// USB devices, and VFIO passthrough NIC groups (qemu.show TYPE=partlist,interface,usb_info,vfio_ethlist).
func GetVirtualMachineResources(ctx context.Context, c *app.RequestContext) {
	path := strings.TrimSpace(string(c.Query("path")))
	if path == "" {
		path = "/"
	}
	handleDockerRaw(ctx, c, "qemu", "show", map[string]any{
		"TYPE": "partlist,interface,usb_info,vfio_ethlist",
		"path": path,
	})
}

// CheckVirtualMachineEnv probes KVM hardware acceleration support on the router (qemu.check_env).
func CheckVirtualMachineEnv(ctx context.Context, c *app.RequestContext) {
	handleDockerRaw(ctx, c, "qemu", "check_env", map[string]any{})
}

// CreateVirtualMachine registers a new QEMU virtual machine (qemu.add).
func CreateVirtualMachine(ctx context.Context, c *app.RequestContext) {
	var req map[string]any
	if err := c.BindAndValidate(&req); err != nil {
		resp.BadRequest(c, err.Error())
		return
	}
	if strings.TrimSpace(firstStr(req, "name", "tagname")) == "" {
		resp.BadRequest(c, "name is required")
		return
	}
	handleDockerRaw(ctx, c, "qemu", "add", req)
}

// UpdateVirtualMachine edits an existing QEMU virtual machine configuration (qemu.edit).
func UpdateVirtualMachine(ctx context.Context, c *app.RequestContext) {
	id := strings.TrimSpace(string(c.Param("id")))
	if id == "" {
		resp.BadRequest(c, "vm id is required")
		return
	}
	var req map[string]any
	if err := c.BindAndValidate(&req); err != nil {
		resp.BadRequest(c, err.Error())
		return
	}
	req["id"] = id
	handleDockerRaw(ctx, c, "qemu", "edit", req)
}

// DeleteVirtualMachine removes a virtual machine (qemu.del).
func DeleteVirtualMachine(ctx context.Context, c *app.RequestContext) {
	id := strings.TrimSpace(string(c.Param("id")))
	if id == "" {
		resp.BadRequest(c, "vm id is required")
		return
	}
	handleDockerRaw(ctx, c, "qemu", "del", map[string]any{"id": id})
}

// VirtualMachineAction handles VM power actions: up | down | restart | force-down.
func VirtualMachineAction(ctx context.Context, c *app.RequestContext) {
	id := strings.TrimSpace(string(c.Param("id")))
	act := strings.ToLower(strings.TrimSpace(string(c.Param("action"))))
	if id == "" {
		resp.BadRequest(c, "vm id is required")
		return
	}
	switch act {
	case "up":
		handleDockerRaw(ctx, c, "qemu", "up", map[string]any{"id": id})
	case "down", "stop":
		handleDockerRaw(ctx, c, "qemu", "down", map[string]any{"id": id})
	case "force-down", "force_stop":
		handleDockerRaw(ctx, c, "qemu", "down", map[string]any{"id": id, "force": 1})
	case "restart":
		if _, err := dockerAction(ctx, c, "qemu", "down", map[string]any{"id": id}); err != nil {
			handleRawError(c, err)
			return
		}
		time.Sleep(800 * time.Millisecond)
		handleDockerRaw(ctx, c, "qemu", "up", map[string]any{"id": id})
	default:
		resp.BadRequest(c, "unsupported vm action: "+act)
	}
}

// ListVirtualMachineSnapshots returns snapshots for a VM (qemu.show TYPE=snapshot).
func ListVirtualMachineSnapshots(ctx context.Context, c *app.RequestContext) {
	id := strings.TrimSpace(string(c.Param("id")))
	if id == "" {
		resp.BadRequest(c, "vm id is required")
		return
	}
	handleDockerRaw(ctx, c, "qemu", "show", map[string]any{
		"id":       id,
		"TYPE":     "snapshot",
		"ORDER_BY": "",
		"ORDER":    "",
	})
}

// VirtualMachineSnapshotAction handles snapshot create | apply | delete (qemu.snapshot).
func VirtualMachineSnapshotAction(ctx context.Context, c *app.RequestContext) {
	id := strings.TrimSpace(string(c.Param("id")))
	if id == "" {
		resp.BadRequest(c, "vm id is required")
		return
	}
	var req struct {
		Action       string `json:"action"` // create | apply | delete
		SnapshotName string `json:"snapshot_name"`
	}
	if err := c.BindAndValidate(&req); err != nil {
		resp.BadRequest(c, err.Error())
		return
	}
	act := strings.ToLower(strings.TrimSpace(req.Action))
	name := strings.TrimSpace(req.SnapshotName)
	if name == "" {
		resp.BadRequest(c, "snapshot_name is required")
		return
	}
	switch act {
	case "create", "apply", "delete":
		handleDockerRaw(ctx, c, "qemu", "snapshot", map[string]any{
			"id":            id,
			"action":        act,
			"snapshot_name": name,
		})
	default:
		resp.BadRequest(c, "unsupported snapshot action: "+act)
	}
}

// GetVirtualMachineLogs returns logs for a VM.
func GetVirtualMachineLogs(ctx context.Context, c *app.RequestContext) {
	id := strings.TrimSpace(string(c.Param("id")))
	if id == "" {
		resp.BadRequest(c, "vm id is required")
		return
	}
	handleDockerRaw(ctx, c, "qemu", "show", map[string]any{
		"id":   id,
		"TYPE": "log",
	})
}

// GetVirtualMachineConsoleInfo returns the direct noVNC browser console URL hint for a VM.
func GetVirtualMachineConsoleInfo(ctx context.Context, c *app.RequestContext) {
	id := strings.TrimSpace(string(c.Param("id")))
	if id == "" {
		resp.BadRequest(c, "vm id is required")
		return
	}
	raw, err := dockerAction(ctx, c, "qemu", "show", map[string]any{"TYPE": "total,data"})
	if err != nil {
		handleRawError(c, err)
		return
	}
	rows := ParseDockerList(raw, "data")
	for _, r := range rows {
		if firstStr(r, "id") == id {
			port := firstInt(r, "vnc_port")
			host := ""
			if m := managerFor(c); m != nil {
				host = m.BaseHost()
			}
			vncPath := fmt.Sprintf("/vnc/index.html?%d", port)
			vncURL := vncPath
			if host != "" && port > 0 {
				vncURL = fmt.Sprintf("https://%s%s", host, vncPath)
			}
			resp.Success(c, map[string]any{
				"id":       id,
				"name":     firstStr(r, "name"),
				"status":   firstInt(r, "status"),
				"vnc_port": port,
				"vnc_acl":  firstInt(r, "vnc_acl"),
				"vnc_path": vncPath,
				"vnc_url":  vncURL,
			})
			return
		}
	}
	resp.NotFound(c, "virtual machine not found")
}
