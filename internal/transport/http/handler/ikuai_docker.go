package handler

import (
	"context"
	"strconv"
	"strings"
	"time"

	"github.com/cloudwego/hertz/pkg/app"
	ikuaiapi "github.com/zy84338719/ikuai-api"
	"github.com/zy84338719/ikuai-api/service"
	"github.com/zy84338719/ikuai-tools-service/internal/ikuai"
	"github.com/zy84338719/ikuai-tools-service/internal/pkg/resp"
	"github.com/zy84338719/ikuai-tools-service/internal/repo/db"
	"github.com/zy84338719/ikuai-tools-service/internal/repo/db/model"
)

var dryRunActionClient, _ = ikuaiapi.NewActionClient("https://dryrun.local", ikuaiapi.WithActionDryRun(true))

func writeDryRunAction(ctx context.Context, c *app.RequestContext, funcName, action string, param any) {
	raw, err := dryRunActionClient.CallAction(ctx, funcName, action, param)
	if err != nil {
		handleRawError(c, err)
		return
	}
	writeRawJSON(c, raw)
}

func runRouterAction[T any](c *app.RequestContext, fn func(m *ikuai.Manager) (T, error)) {
	m := managerFor(c)
	if m == nil {
		return
	}
	res, err := fn(m)
	if err != nil {
		handleRawError(c, err)
		return
	}
	resp.Success(c, res)
}

func parseIntQuery(c *app.RequestContext, key string, def int) int {
	raw := strings.TrimSpace(string(c.Query(key)))
	if raw == "" {
		return def
	}
	v, err := strconv.Atoi(raw)
	if err != nil || v <= 0 {
		return def
	}
	return v
}

// ── Docker Server Endpoints (docker / docker_server) ─────────────────────────

func GetDockerPluginStatus(ctx context.Context, c *app.RequestContext) {
	if isDryRun(c) {
		writeDryRunAction(ctx, c, "docker", "show", map[string]any{"TYPE": "docker_status,status"})
		return
	}
	runRouterAction(c, func(m *ikuai.Manager) (map[string]any, error) { return m.Docker().Status(ctx) })
}

func InstallDockerPlugin(ctx context.Context, c *app.RequestContext) {
	var req struct {
		SrcDir string `json:"src_dir"`
	}
	_ = c.BindAndValidate(&req)
	if isDryRun(c) {
		writeDryRunAction(ctx, c, "docker", "install", map[string]any{"src_dir": strings.TrimSpace(req.SrcDir)})
		return
	}
	runRouterAction(c, func(m *ikuai.Manager) (map[string]any, error) { return m.Docker().Install(ctx, req.SrcDir) })
}

func GetDockerOverview(ctx context.Context, c *app.RequestContext) {
	if isDryRun(c) {
		writeDryRunAction(ctx, c, "docker_server", "show", map[string]any{"TYPE": "overview"})
		return
	}
	runRouterAction(c, func(m *ikuai.Manager) (map[string]any, error) { return m.Docker().Overview(ctx) })
}

func GetDockerServerSettings(ctx context.Context, c *app.RequestContext) {
	if isDryRun(c) {
		writeDryRunAction(ctx, c, "docker_server", "show", map[string]any{"TYPE": "data,disks"})
		return
	}
	runRouterAction(c, func(m *ikuai.Manager) (map[string]any, error) { return m.Docker().ServerSettings(ctx) })
}

func SaveDockerServerSettings(ctx context.Context, c *app.RequestContext) {
	var req map[string]any
	if err := c.BindAndValidate(&req); err != nil {
		resp.BadRequest(c, err.Error())
		return
	}
	if isDryRun(c) {
		writeDryRunAction(ctx, c, "docker_server", "save", req)
		return
	}
	runRouterAction(c, func(m *ikuai.Manager) (map[string]any, error) { return m.Docker().SaveServerSettings(ctx, req) })
}

func DockerServerPower(ctx context.Context, c *app.RequestContext) {
	var req struct {
		Action string `json:"action"` // up | down
	}
	if err := c.BindAndValidate(&req); err != nil {
		resp.BadRequest(c, err.Error())
		return
	}
	act := strings.ToLower(strings.TrimSpace(req.Action))
	if isDryRun(c) {
		writeDryRunAction(ctx, c, "docker_server", act, map[string]any{})
		return
	}
	runRouterAction(c, func(m *ikuai.Manager) (map[string]any, error) { return m.Docker().ServerPower(ctx, act) })
}

// ── Docker Container Endpoints (docker_container) ─────────────────────────────

func ListDockerContainers(ctx context.Context, c *app.RequestContext) {
	if isDryRun(c) {
		writeDryRunAction(ctx, c, "docker_container", "show", map[string]any{"TYPE": "data"})
		return
	}
	runRouterAction(c, func(m *ikuai.Manager) (map[string]any, error) { return m.Docker().ListContainers(ctx) })
}

func GetDockerFormMeta(ctx context.Context, c *app.RequestContext) {
	if isDryRun(c) {
		writeDryRunAction(ctx, c, "docker_container", "show", map[string]any{"TYPE": "image,network,memavailable"})
		return
	}
	runRouterAction(c, func(m *ikuai.Manager) (map[string]any, error) { return m.Docker().FormMeta(ctx) })
}

func InspectDockerContainer(ctx context.Context, c *app.RequestContext) {
	id := strings.TrimSpace(string(c.Param("id")))
	if isDryRun(c) {
		writeDryRunAction(ctx, c, "docker_container", "show", map[string]any{"TYPE": "inspect,source_used", "id": id})
		return
	}
	runRouterAction(c, func(m *ikuai.Manager) (map[string]any, error) { return m.Docker().InspectContainer(ctx, id) })
}

func GetDockerContainerLogs(ctx context.Context, c *app.RequestContext) {
	id := strings.TrimSpace(string(c.Param("id")))
	minutes := parseIntQuery(c, "minutes", 30)
	if isDryRun(c) {
		writeDryRunAction(ctx, c, "docker_container", "show", map[string]any{"TYPE": "log", "id": id, "minutes": minutes})
		return
	}
	runRouterAction(c, func(m *ikuai.Manager) (map[string]any, error) { return m.Docker().ContainerLogs(ctx, id, minutes) })
}

func CreateDockerContainer(ctx context.Context, c *app.RequestContext) {
	var req map[string]any
	if err := c.BindAndValidate(&req); err != nil {
		resp.BadRequest(c, err.Error())
		return
	}
	if isDryRun(c) {
		writeDryRunAction(ctx, c, "docker_container", "add", req)
		return
	}
	runRouterAction(c, func(m *ikuai.Manager) (map[string]any, error) { return m.Docker().CreateContainer(ctx, req) })
}

func UpdateDockerContainer(ctx context.Context, c *app.RequestContext) {
	id := strings.TrimSpace(string(c.Param("id")))
	var req map[string]any
	if err := c.BindAndValidate(&req); err != nil {
		resp.BadRequest(c, err.Error())
		return
	}
	if isDryRun(c) {
		req["id"] = id
		writeDryRunAction(ctx, c, "docker_container", "update", req)
		return
	}
	runRouterAction(c, func(m *ikuai.Manager) (map[string]any, error) { return m.Docker().UpdateContainer(ctx, id, req) })
}

func DockerContainerAction(ctx context.Context, c *app.RequestContext) {
	id := strings.TrimSpace(string(c.Param("id")))
	act := strings.ToLower(strings.TrimSpace(string(c.Param("action"))))
	if isDryRun(c) {
		writeDryRunAction(ctx, c, "docker_container", act, map[string]any{"id": id})
		return
	}
	runRouterAction(c, func(m *ikuai.Manager) (map[string]any, error) { return m.Docker().ContainerAction(ctx, id, act) })
}

// ── Docker Image Endpoints (docker_image) ─────────────────────────────────────

func ListDockerImages(ctx context.Context, c *app.RequestContext) {
	if isDryRun(c) {
		writeDryRunAction(ctx, c, "docker_image", "show", map[string]any{"TYPE": "data"})
		return
	}
	runRouterAction(c, func(m *ikuai.Manager) (map[string]any, error) { return m.Docker().ListImages(ctx) })
}

func SearchDockerImages(ctx context.Context, c *app.RequestContext) {
	kw := strings.TrimSpace(string(c.Query("keyword")))
	page := parseIntQuery(c, "page", 1)
	size := parseIntQuery(c, "page_size", 30)
	if isDryRun(c) {
		writeDryRunAction(ctx, c, "docker_image", "show", map[string]any{"TYPE": "image", "page": page, "page_size": size, "keyword": kw})
		return
	}
	runRouterAction(c, func(m *ikuai.Manager) (map[string]any, error) { return m.Docker().SearchImages(ctx, kw, page, size) })
}

func ListDockerImageTags(ctx context.Context, c *app.RequestContext) {
	ref := strings.TrimSpace(string(c.Query("image")))
	ns := strings.TrimSpace(string(c.Query("namespace")))
	name := strings.TrimSpace(string(c.Query("name")))
	page := parseIntQuery(c, "page", 1)
	size := parseIntQuery(c, "page_size", 100)
	if isDryRun(c) {
		writeDryRunAction(ctx, c, "docker_image", "show", map[string]any{"TYPE": "tag", "image": ref, "namespace": ns, "name": name, "page": page, "page_size": size})
		return
	}
	runRouterAction(c, func(m *ikuai.Manager) (map[string]any, error) {
		return m.Docker().ListImageTags(ctx, ref, ns, name, page, size)
	})
}

func PullDockerImage(ctx context.Context, c *app.RequestContext) {
	var req service.DockerImagePullRequest
	if err := c.BindAndValidate(&req); err != nil {
		resp.BadRequest(c, err.Error())
		return
	}
	if isDryRun(c) {
		writeDryRunAction(ctx, c, "docker_image", "install", req)
		return
	}
	runRouterAction(c, func(m *ikuai.Manager) (map[string]any, error) { return m.Docker().PullImage(ctx, req) })
}

func DeleteDockerImage(ctx context.Context, c *app.RequestContext) {
	var req service.DockerImageDeleteRequest
	if err := c.BindAndValidate(&req); err != nil {
		resp.BadRequest(c, err.Error())
		return
	}
	if isDryRun(c) {
		writeDryRunAction(ctx, c, "docker_image", "del", req)
		return
	}
	runRouterAction(c, func(m *ikuai.Manager) (map[string]any, error) { return m.Docker().DeleteImage(ctx, req) })
}

// CheckDockerUpdates checks local image config digests and semantic versions via
// ikuai-api's DockerService.CheckUpdates and persists baseline snapshots.
func CheckDockerUpdates(ctx context.Context, c *app.RequestContext) {
	runRouterAction(c, func(m *ikuai.Manager) (*service.DockerUpdateReport, error) {
		rep, err := m.Docker().CheckUpdates(ctx)
		if err != nil {
			return nil, err
		}
		if gdb := db.GetDB(); gdb != nil {
			for _, item := range rep.Items {
				if item.ContainerName == "" {
					continue
				}
				var base model.DockerDigestBaseline
				if err := gdb.WithContext(ctx).Where("router_name = ? AND container_name = ?", m.Name(), item.ContainerName).First(&base).Error; err != nil {
					_ = gdb.WithContext(ctx).Create(&model.DockerDigestBaseline{
						RouterName:     m.Name(),
						ContainerName:  item.ContainerName,
						Image:          item.Image,
						LocalDigest:    item.LocalDigest,
						UpstreamDigest: item.UpstreamDigest,
						LatestTag:      item.SuggestedTag,
						UpdateStatus:   item.UpdateStatus,
						CheckedAt:      rep.CheckedAt,
					}).Error
				} else {
					_ = gdb.WithContext(ctx).Model(&base).Updates(map[string]any{
						"image":           item.Image,
						"local_digest":    item.LocalDigest,
						"upstream_digest": item.UpstreamDigest,
						"latest_tag":      item.SuggestedTag,
						"update_status":   item.UpdateStatus,
						"checked_at":      rep.CheckedAt,
						"updated_at":      time.Now(),
					}).Error
				}
			}
		}
		return rep, nil
	})
}

// ── Docker Network & Compose Endpoints ────────────────────────────────────────

func ListDockerNetworks(ctx context.Context, c *app.RequestContext) {
	if isDryRun(c) {
		writeDryRunAction(ctx, c, "docker_network", "show", map[string]any{"TYPE": "data"})
		return
	}
	runRouterAction(c, func(m *ikuai.Manager) (map[string]any, error) { return m.Docker().ListNetworks(ctx) })
}

func CreateDockerNetwork(ctx context.Context, c *app.RequestContext) {
	var req service.DockerNetworkCreateRequest
	if err := c.BindAndValidate(&req); err != nil {
		resp.BadRequest(c, err.Error())
		return
	}
	if isDryRun(c) {
		writeDryRunAction(ctx, c, "docker_network", "add", req)
		return
	}
	runRouterAction(c, func(m *ikuai.Manager) (map[string]any, error) { return m.Docker().CreateNetwork(ctx, req) })
}

func DeleteDockerNetwork(ctx context.Context, c *app.RequestContext) {
	id := strings.TrimSpace(string(c.Param("id")))
	if isDryRun(c) {
		writeDryRunAction(ctx, c, "docker_network", "del", map[string]any{"id": id})
		return
	}
	runRouterAction(c, func(m *ikuai.Manager) (map[string]any, error) { return m.Docker().DeleteNetwork(ctx, id) })
}

func ListDockerCompose(ctx context.Context, c *app.RequestContext) {
	if isDryRun(c) {
		writeDryRunAction(ctx, c, "docker_compose", "show", map[string]any{"TYPE": "data"})
		return
	}
	runRouterAction(c, func(m *ikuai.Manager) (map[string]any, error) { return m.Docker().ListCompose(ctx) })
}

func GetDockerComposeDetails(ctx context.Context, c *app.RequestContext) {
	id := strings.TrimSpace(string(c.Param("id")))
	if isDryRun(c) {
		writeDryRunAction(ctx, c, "docker_compose", "show", map[string]any{"TYPE": "details", "id": id})
		return
	}
	runRouterAction(c, func(m *ikuai.Manager) (map[string]any, error) { return m.Docker().GetComposeDetails(ctx, id) })
}

func GetDockerComposeDisks(ctx context.Context, c *app.RequestContext) {
	src := strings.TrimSpace(string(c.Query("srcfile")))
	if isDryRun(c) {
		writeDryRunAction(ctx, c, "docker_compose", "show", map[string]any{"TYPE": "disks", "srcfile": src})
		return
	}
	runRouterAction(c, func(m *ikuai.Manager) (map[string]any, error) { return m.Docker().GetComposeDisks(ctx, src) })
}

func CreateDockerCompose(ctx context.Context, c *app.RequestContext) {
	var req map[string]any
	if err := c.BindAndValidate(&req); err != nil {
		resp.BadRequest(c, err.Error())
		return
	}
	if isDryRun(c) {
		writeDryRunAction(ctx, c, "docker_compose", "add", req)
		return
	}
	runRouterAction(c, func(m *ikuai.Manager) (map[string]any, error) { return m.Docker().CreateCompose(ctx, req) })
}

func DockerComposeAction(ctx context.Context, c *app.RequestContext) {
	id := strings.TrimSpace(string(c.Param("id")))
	act := strings.ToLower(strings.TrimSpace(string(c.Param("action"))))
	if isDryRun(c) {
		writeDryRunAction(ctx, c, "docker_compose", act, map[string]any{"id": id})
		return
	}
	runRouterAction(c, func(m *ikuai.Manager) (map[string]any, error) { return m.Docker().ComposeAction(ctx, id, act) })
}

func GetDockerComposeLogs(ctx context.Context, c *app.RequestContext) {
	id := strings.TrimSpace(string(c.Param("id")))
	minutes := parseIntQuery(c, "minutes", 30)
	if isDryRun(c) {
		writeDryRunAction(ctx, c, "docker_compose", "show", map[string]any{"TYPE": "log", "id": id, "minutes": minutes})
		return
	}
	runRouterAction(c, func(m *ikuai.Manager) (map[string]any, error) { return m.Docker().GetComposeLogs(ctx, id, minutes) })
}
