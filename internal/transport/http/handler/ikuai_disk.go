package handler

import (
	"context"
	"strings"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/zy84338719/ikuai-api/service"
	"github.com/zy84338719/ikuai-tools-service/internal/ikuai"
	"github.com/zy84338719/ikuai-tools-service/internal/pkg/resp"
)

// ── iKuai 4.0 Native Disk & Partition Management (disk_mgmt) ─────────────────
// Thin HTTP adapters over ikuai-api's standardized service.DiskService (func_name="disk_mgmt").

// ListDisks returns all physical disks, partitions, and capacity KPIs (disk_mgmt.show TYPE=data).
func ListDisks(ctx context.Context, c *app.RequestContext) {
	if isDryRun(c) {
		writeDryRunAction(ctx, c, "disk_mgmt", "show", map[string]any{"TYPE": "data"})
		return
	}
	runRouterAction(c, func(m *ikuai.Manager) (*service.DiskListResult, error) {
		return m.Disk().List(ctx)
	})
}

// PartitionDisk re-partitions a physical disk (disk_mgmt.partition_disk).
func PartitionDisk(ctx context.Context, c *app.RequestContext) {
	var req service.DiskPartitionRequest
	if err := c.BindAndValidate(&req); err != nil {
		resp.BadRequest(c, err.Error())
		return
	}
	if isDryRun(c) {
		writeDryRunAction(ctx, c, "disk_mgmt", "partition_disk", req)
		return
	}
	runRouterAction(c, func(m *ikuai.Manager) (*service.DiskOperationResult, error) {
		return m.Disk().Partition(ctx, req)
	})
}

// FormatDiskPartition formats a partition (disk_mgmt.partition_format).
func FormatDiskPartition(ctx context.Context, c *app.RequestContext) {
	var req service.DiskFormatRequest
	if err := c.BindAndValidate(&req); err != nil {
		resp.BadRequest(c, err.Error())
		return
	}
	if strings.TrimSpace(req.Part) == "" {
		resp.BadRequest(c, "part is required")
		return
	}
	if isDryRun(c) {
		writeDryRunAction(ctx, c, "disk_mgmt", "partition_format", req)
		return
	}
	runRouterAction(c, func(m *ikuai.Manager) (*service.DiskOperationResult, error) {
		return m.Disk().Format(ctx, req.Part)
	})
}

// BindDiskPartition sets a partition's business purpose and mount name (disk_mgmt.partition_set).
func BindDiskPartition(ctx context.Context, c *app.RequestContext) {
	var req service.DiskBindRequest
	if err := c.BindAndValidate(&req); err != nil {
		resp.BadRequest(c, err.Error())
		return
	}
	if strings.TrimSpace(req.Part) == "" {
		resp.BadRequest(c, "part is required")
		return
	}
	if isDryRun(c) {
		writeDryRunAction(ctx, c, "disk_mgmt", "partition_set", req)
		return
	}
	runRouterAction(c, func(m *ikuai.Manager) (*service.DiskOperationResult, error) {
		return m.Disk().Bind(ctx, req)
	})
}
