package handler

import (
	"context"
	"strings"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/zy84338719/ikuai-api/service"
	"github.com/zy84338719/ikuai-tools-service/internal/ikuai"
	"github.com/zy84338719/ikuai-tools-service/internal/pkg/resp"
)

// ── iKuai 4.0 Native Virtual Machine (QEMU / KVM) API ────────────────────────
// Thin HTTP adapters over ikuai-api's standardized service.VMService (func_name="qemu").

// ListVirtualMachines returns all configured QEMU/KVM virtual machines (qemu.show TYPE=total,data).
func ListVirtualMachines(ctx context.Context, c *app.RequestContext) {
	if isDryRun(c) {
		writeDryRunAction(ctx, c, "qemu", "show", map[string]any{"TYPE": "total,data"})
		return
	}
	runRouterAction(c, func(m *ikuai.Manager) (map[string]any, error) {
		res, err := m.VM().List(ctx)
		if err != nil {
			return nil, err
		}
		return res.Raw, nil
	})
}

// GetVirtualMachineResources returns storage partitions, bridges, USB, and VFIO NICs.
func GetVirtualMachineResources(ctx context.Context, c *app.RequestContext) {
	path := strings.TrimSpace(string(c.Query("path")))
	if isDryRun(c) {
		writeDryRunAction(ctx, c, "qemu", "show", map[string]any{"TYPE": "partlist,interface,usb_info,vfio_ethlist", "path": path})
		return
	}
	runRouterAction(c, func(m *ikuai.Manager) (map[string]any, error) { return m.VM().Resources(ctx, path) })
}

// CheckVirtualMachineEnv probes KVM hardware acceleration support on the router.
func CheckVirtualMachineEnv(ctx context.Context, c *app.RequestContext) {
	if isDryRun(c) {
		writeDryRunAction(ctx, c, "qemu", "check_env", map[string]any{})
		return
	}
	runRouterAction(c, func(m *ikuai.Manager) (map[string]any, error) { return m.VM().CheckEnv(ctx) })
}

// CreateVirtualMachine registers a new QEMU virtual machine (qemu.add).
func CreateVirtualMachine(ctx context.Context, c *app.RequestContext) {
	var req map[string]any
	if err := c.BindAndValidate(&req); err != nil {
		resp.BadRequest(c, err.Error())
		return
	}
	if isDryRun(c) {
		writeDryRunAction(ctx, c, "qemu", "add", req)
		return
	}
	runRouterAction(c, func(m *ikuai.Manager) (map[string]any, error) { return m.VM().Create(ctx, req) })
}

// UpdateVirtualMachine edits an existing QEMU virtual machine configuration (qemu.edit).
func UpdateVirtualMachine(ctx context.Context, c *app.RequestContext) {
	id := strings.TrimSpace(string(c.Param("id")))
	var req map[string]any
	if err := c.BindAndValidate(&req); err != nil {
		resp.BadRequest(c, err.Error())
		return
	}
	if isDryRun(c) {
		req["id"] = id
		writeDryRunAction(ctx, c, "qemu", "edit", req)
		return
	}
	runRouterAction(c, func(m *ikuai.Manager) (map[string]any, error) { return m.VM().Update(ctx, id, req) })
}

// DeleteVirtualMachine removes a virtual machine (qemu.del).
func DeleteVirtualMachine(ctx context.Context, c *app.RequestContext) {
	id := strings.TrimSpace(string(c.Param("id")))
	if isDryRun(c) {
		writeDryRunAction(ctx, c, "qemu", "del", map[string]any{"id": id})
		return
	}
	runRouterAction(c, func(m *ikuai.Manager) (map[string]any, error) { return m.VM().Delete(ctx, id) })
}

// VirtualMachineAction handles VM power actions: up | down | restart | force-down.
func VirtualMachineAction(ctx context.Context, c *app.RequestContext) {
	id := strings.TrimSpace(string(c.Param("id")))
	act := strings.ToLower(strings.TrimSpace(string(c.Param("action"))))
	if isDryRun(c) {
		writeDryRunAction(ctx, c, "qemu", act, map[string]any{"id": id})
		return
	}
	runRouterAction(c, func(m *ikuai.Manager) (map[string]any, error) { return m.VM().Power(ctx, id, act) })
}

// ListVirtualMachineSnapshots returns snapshots for a VM (qemu.show TYPE=snapshot).
func ListVirtualMachineSnapshots(ctx context.Context, c *app.RequestContext) {
	id := strings.TrimSpace(string(c.Param("id")))
	if isDryRun(c) {
		writeDryRunAction(ctx, c, "qemu", "show", map[string]any{"id": id, "TYPE": "snapshot"})
		return
	}
	runRouterAction(c, func(m *ikuai.Manager) (map[string]any, error) { return m.VM().ListSnapshots(ctx, id) })
}

// VirtualMachineSnapshotAction handles snapshot create | apply | delete (qemu.snapshot).
func VirtualMachineSnapshotAction(ctx context.Context, c *app.RequestContext) {
	id := strings.TrimSpace(string(c.Param("id")))
	var req struct {
		Action       string `json:"action"` // create | apply | delete
		SnapshotName string `json:"snapshot_name"`
	}
	if err := c.BindAndValidate(&req); err != nil {
		resp.BadRequest(c, err.Error())
		return
	}
	if isDryRun(c) {
		writeDryRunAction(ctx, c, "qemu", "snapshot", map[string]any{"id": id, "action": req.Action, "snapshot_name": req.SnapshotName})
		return
	}
	runRouterAction(c, func(m *ikuai.Manager) (map[string]any, error) {
		return m.VM().SnapshotAction(ctx, id, req.Action, req.SnapshotName)
	})
}

// GetVirtualMachineLogs returns logs for a VM (qemu.show TYPE=log).
func GetVirtualMachineLogs(ctx context.Context, c *app.RequestContext) {
	id := strings.TrimSpace(string(c.Param("id")))
	if isDryRun(c) {
		writeDryRunAction(ctx, c, "qemu", "show", map[string]any{"id": id, "TYPE": "log"})
		return
	}
	runRouterAction(c, func(m *ikuai.Manager) (map[string]any, error) { return m.VM().Logs(ctx, id) })
}

// GetVirtualMachineConsoleInfo returns the noVNC browser console URL for a VM.
func GetVirtualMachineConsoleInfo(ctx context.Context, c *app.RequestContext) {
	id := strings.TrimSpace(string(c.Param("id")))
	runRouterAction(c, func(m *ikuai.Manager) (*service.VMConsoleInfo, error) {
		return m.VM().ConsoleInfo(ctx, id, m.BaseHost())
	})
}
