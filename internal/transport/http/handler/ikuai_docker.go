package handler

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/zy84338719/ikuai-tools-service/internal/ikuai"
	"github.com/zy84338719/ikuai-tools-service/internal/pkg/resp"
	"github.com/zy84338719/ikuai-tools-service/internal/repo/db"
	"github.com/zy84338719/ikuai-tools-service/internal/repo/db/model"
)

// ── iKuai 4.0 Native /Action/call Helpers (Session Cookie Auth) ───────────────

func dockerAction(ctx context.Context, c *app.RequestContext, funcName, action string, param map[string]any) (json.RawMessage, error) {
	if param == nil {
		param = map[string]any{}
	}
	return rawActionCall(ctx, c, funcName, action, param)
}

func rawActionCall(ctx context.Context, c *app.RequestContext, funcName, action string, param map[string]any) (json.RawMessage, error) {
	m := managerFor(c)
	if m == nil {
		return nil, fmt.Errorf("router not found")
	}
	raw, err := m.SessionActionCall(ctx, funcName, action, param, isDryRun(c))
	if err != nil {
		return nil, err
	}
	if isDryRun(c) {
		return raw, nil
	}
	if err := ikuai.ParseActionEnvelope(raw); err != nil {
		return nil, err
	}
	return raw, nil
}

// UnwrapActionResults extracts the inner "results" map from an /Action/call response
// (handling both {"code":0,"results":{...}} and already-unwrapped objects).
func UnwrapActionResults(raw json.RawMessage) map[string]any {
	var obj map[string]any
	if err := json.Unmarshal(raw, &obj); err != nil || obj == nil {
		return map[string]any{}
	}
	if res, ok := obj["results"].(map[string]any); ok {
		return res
	}
	if data, ok := obj["data"].(map[string]any); ok {
		return data
	}
	return obj
}

func handleDockerRaw(ctx context.Context, c *app.RequestContext, funcName, action string, param map[string]any) {
	raw, err := dockerAction(ctx, c, funcName, action, param)
	if err != nil {
		handleRawError(c, err)
		return
	}
	if isDryRun(c) {
		writeRawJSON(c, raw)
		return
	}
	resp.Success(c, UnwrapActionResults(raw))
}

// EncodeIkuaiDockerStr encodes user-entered strings using iKuai 4.0's reversible
// character substitution table without double-encoding existing %XX sequences.
func EncodeIkuaiDockerStr(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); i++ {
		ch := s[i]
		// Preserve already-encoded %XX sequences (e.g. %20, %25).
		if ch == '%' && i+2 < len(s) && isHexByte(s[i+1]) && isHexByte(s[i+2]) {
			b.WriteString(strings.ToUpper(s[i : i+3]))
			i += 2
			continue
		}
		switch ch {
		case '%':
			b.WriteString("%25")
		case ' ':
			b.WriteString("%20")
		case '"':
			b.WriteString("%22")
		case '`':
			b.WriteString("%60")
		case '$':
			b.WriteString("%24")
		case '&':
			b.WriteString("%26")
		case ';':
			b.WriteString("%3B")
		case '\\':
			b.WriteString("%5C")
		case '|':
			b.WriteString("%7C")
		case '\'':
			b.WriteString("%27")
		default:
			b.WriteByte(ch)
		}
	}
	return b.String()
}

func isHexByte(b byte) bool {
	return (b >= '0' && b <= '9') || (b >= 'a' && b <= 'f') || (b >= 'A' && b <= 'F')
}

// SplitImageRef parses "namespace/name:tag" following iKuai 4.0 docker_image conventions.
func SplitImageRef(raw string) (repo, namespace, name, tag string) {
	s := strings.TrimSpace(raw)
	tag = "latest"
	if idx := strings.LastIndex(s, ":"); idx > 0 && !strings.Contains(s[idx:], "/") {
		tag = s[idx+1:]
		s = s[:idx]
	}
	if s == "" {
		return "", "library", "", tag
	}
	if slash := strings.LastIndex(s, "/"); slash >= 0 {
		namespace = s[:slash]
		name = s[slash+1:]
	} else {
		namespace = "library"
		name = s
	}
	return s, namespace, name, tag
}

// ParseDockerList safely extracts an array from iKuai responses that may encode
// empty lists as [] or {} (e.g. unused image containers field).
func ParseDockerList(raw json.RawMessage, keys ...string) []map[string]any {
	if len(raw) == 0 {
		return []map[string]any{}
	}
	var direct []map[string]any
	if err := json.Unmarshal(raw, &direct); err == nil {
		return nonNilSlice(direct)
	}
	var obj map[string]any
	if err := json.Unmarshal(raw, &obj); err != nil {
		return []map[string]any{}
	}
	if res, ok := obj["results"].(map[string]any); ok {
		obj = res
	}
	if d, ok := obj["data"].(map[string]any); ok {
		obj = d
	}
	for _, k := range keys {
		if arr, ok := obj[k].([]any); ok {
			out := make([]map[string]any, 0, len(arr))
			for _, item := range arr {
				if mp, ok := item.(map[string]any); ok {
					out = append(out, mp)
				}
			}
			return out
		}
	}
	return []map[string]any{}
}

func nonNilSlice(in []map[string]any) []map[string]any {
	if in == nil {
		return []map[string]any{}
	}
	return in
}

// ── Docker Server Endpoints (docker / docker_server) ─────────────────────────

func GetDockerPluginStatus(ctx context.Context, c *app.RequestContext) {
	handleDockerRaw(ctx, c, "docker", "show", map[string]any{"TYPE": "docker_status,status"})
}

func InstallDockerPlugin(ctx context.Context, c *app.RequestContext) {
	var req struct {
		SrcDir string `json:"src_dir"`
	}
	_ = c.BindAndValidate(&req)
	handleDockerRaw(ctx, c, "docker", "install", map[string]any{"src_dir": strings.TrimSpace(req.SrcDir)})
}

func GetDockerOverview(ctx context.Context, c *app.RequestContext) {
	handleDockerRaw(ctx, c, "docker_server", "show", map[string]any{"TYPE": "overview"})
}

func GetDockerServerSettings(ctx context.Context, c *app.RequestContext) {
	cfgRaw, err := dockerAction(ctx, c, "docker_server", "show", map[string]any{"TYPE": "data"})
	if err != nil {
		handleRawError(c, err)
		return
	}
	disksRaw, _ := dockerAction(ctx, c, "docker_server", "show", map[string]any{"TYPE": "disks"})
	resp.Success(c, map[string]any{
		"settings": UnwrapActionResults(cfgRaw),
		"disks":    UnwrapActionResults(disksRaw),
	})
}

func mergeDockerServerSettings(cfgRaw, disksRaw json.RawMessage) json.RawMessage {
	payload := map[string]any{
		"settings": parseJSONAny(string(cfgRaw)),
		"disks":    parseJSONAny(string(disksRaw)),
	}
	b, _ := json.Marshal(payload)
	return b
}

func SaveDockerServerSettings(ctx context.Context, c *app.RequestContext) {
	var req map[string]any
	if err := c.BindAndValidate(&req); err != nil {
		resp.BadRequest(c, err.Error())
		return
	}
	handleDockerRaw(ctx, c, "docker_server", "save", req)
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
	if act != "up" && act != "down" {
		resp.BadRequest(c, "action must be up or down")
		return
	}
	handleDockerRaw(ctx, c, "docker_server", act, map[string]any{})
}

// ── Docker Container Endpoints (docker_container) ─────────────────────────────

func ListDockerContainers(ctx context.Context, c *app.RequestContext) {
	handleDockerRaw(ctx, c, "docker_container", "show", map[string]any{"TYPE": "data"})
}

func GetDockerFormMeta(ctx context.Context, c *app.RequestContext) {
	handleDockerRaw(ctx, c, "docker_container", "show", map[string]any{"TYPE": "image,network,memavailable"})
}

func InspectDockerContainer(ctx context.Context, c *app.RequestContext) {
	id := strings.TrimSpace(string(c.Param("id")))
	if id == "" {
		resp.BadRequest(c, "container id is required")
		return
	}
	raw, err := dockerAction(ctx, c, "docker_container", "show", map[string]any{"TYPE": "inspect", "id": id})
	if err != nil {
		handleRawError(c, err)
		return
	}
	stats, _ := dockerAction(ctx, c, "docker_container", "show", map[string]any{"TYPE": "source_used", "id": id})
	resp.Success(c, map[string]any{
		"inspect": parseJSONAny(string(raw)),
		"stats":   parseJSONAny(string(stats)),
	})
}

func GetDockerContainerLogs(ctx context.Context, c *app.RequestContext) {
	id := strings.TrimSpace(string(c.Param("id")))
	minutes := 30
	if raw := string(c.Query("minutes")); raw != "" {
		if v, err := strconv.Atoi(raw); err == nil && v > 0 && v <= 1440 {
			minutes = v
		}
	}
	now := time.Now().Unix()
	handleDockerRaw(ctx, c, "docker_container", "show", map[string]any{
		"TYPE":      "log",
		"id":        id,
		"starttime": now - int64(minutes)*60,
		"endtime":   now,
	})
}

func CreateDockerContainer(ctx context.Context, c *app.RequestContext) {
	var req map[string]any
	if err := c.BindAndValidate(&req); err != nil {
		resp.BadRequest(c, err.Error())
		return
	}
	normalizeContainerPayload(req)
	handleDockerRaw(ctx, c, "docker_container", "add", req)
}

func UpdateDockerContainer(ctx context.Context, c *app.RequestContext) {
	id := strings.TrimSpace(string(c.Param("id")))
	var req map[string]any
	if err := c.BindAndValidate(&req); err != nil {
		resp.BadRequest(c, err.Error())
		return
	}
	req["id"] = id
	normalizeContainerPayload(req)
	handleDockerRaw(ctx, c, "docker_container", "update", req)
}

func normalizeContainerPayload(req map[string]any) {
	if cmd, ok := req["cmd"].(string); ok && cmd != "" {
		req["cmd"] = EncodeIkuaiDockerStr(cmd)
	}
	if env, ok := req["env"].(string); ok && env != "" {
		req["env"] = EncodeIkuaiDockerStr(env)
	}
	if mounts, ok := req["mounts"].(string); ok && mounts != "" {
		req["mounts"] = EncodeIkuaiDockerStr(mounts)
	}
	if ports, ok := req["ports"].(string); ok && ports != "" {
		req["ports"] = EncodeIkuaiDockerStr(ports)
	}
}

func DockerContainerAction(ctx context.Context, c *app.RequestContext) {
	id := strings.TrimSpace(string(c.Param("id")))
	act := strings.ToLower(strings.TrimSpace(string(c.Param("action"))))
	switch act {
	case "up", "down", "del", "export":
		handleDockerRaw(ctx, c, "docker_container", act, map[string]any{"id": id})
	case "restart":
		if _, err := dockerAction(ctx, c, "docker_container", "down", map[string]any{"id": id}); err != nil {
			handleRawError(c, err)
			return
		}
		time.Sleep(600 * time.Millisecond)
		handleDockerRaw(ctx, c, "docker_container", "up", map[string]any{"id": id})
	default:
		resp.BadRequest(c, "unsupported container action: "+act)
	}
}

// ── Docker Image Endpoints (docker_image) ─────────────────────────────────────

func ListDockerImages(ctx context.Context, c *app.RequestContext) {
	handleDockerRaw(ctx, c, "docker_image", "show", map[string]any{"TYPE": "data"})
}

func SearchDockerImages(ctx context.Context, c *app.RequestContext) {
	kw := strings.TrimSpace(string(c.Query("keyword")))
	page := parseIntQuery(c, "page", 1)
	size := parseIntQuery(c, "page_size", 30)
	handleDockerRaw(ctx, c, "docker_image", "show", map[string]any{
		"TYPE":      "image",
		"page":      page,
		"page_size": size,
		"keyword":   kw,
	})
}

func ListDockerImageTags(ctx context.Context, c *app.RequestContext) {
	ref := strings.TrimSpace(string(c.Query("image")))
	ns := strings.TrimSpace(string(c.Query("namespace")))
	name := strings.TrimSpace(string(c.Query("name")))
	if ref != "" && (ns == "" || name == "") {
		_, ns, name, _ = SplitImageRef(ref)
	}
	if name == "" {
		resp.BadRequest(c, "image or name is required")
		return
	}
	page := parseIntQuery(c, "page", 1)
	size := parseIntQuery(c, "page_size", 100)
	handleDockerRaw(ctx, c, "docker_image", "show", map[string]any{
		"TYPE":      "tag",
		"name":      name,
		"namespace": ns,
		"page":      page,
		"page_size": size,
	})
}

func PullDockerImage(ctx context.Context, c *app.RequestContext) {
	var req struct {
		Image     string `json:"image"`
		Namespace string `json:"namespace"`
		Name      string `json:"name"`
		Tag       string `json:"tag"`
		ImageLogo string `json:"image_logo"`
	}
	if err := c.BindAndValidate(&req); err != nil {
		resp.BadRequest(c, err.Error())
		return
	}
	if strings.TrimSpace(req.Name) == "" {
		repo, ns, name, tag := SplitImageRef(req.Image)
		if name == "" {
			resp.BadRequest(c, "image or name is required")
			return
		}
		req.Namespace = ns
		req.Name = name
		if strings.TrimSpace(req.Tag) == "" {
			req.Tag = tag
		}
		// Pre-validate tag existence against upstream registry when possible (avoids silent hung pulls).
		if req.Tag != "" && repo != "" {
			if ok, checked := probeUpstreamTagExists(ctx, repo, req.Tag); checked && !ok {
				resp.BadRequest(c, fmt.Sprintf("上游镜像库不存在标签 %s:%s，已阻止拉取", repo, req.Tag))
				return
			}
		}
	}
	if req.Namespace == "" {
		req.Namespace = "library"
	}
	if req.Tag == "" {
		req.Tag = "latest"
	}
	handleDockerRaw(ctx, c, "docker_image", "install", map[string]any{
		"namespace":  req.Namespace,
		"name":       req.Name,
		"tag":        req.Tag,
		"image_logo": req.ImageLogo,
	})
}

func DeleteDockerImage(ctx context.Context, c *app.RequestContext) {
	var req struct {
		Namespace string `json:"namespace"`
		Name      string `json:"name"`
		Tag       string `json:"tag"`
		ID        string `json:"id"`
	}
	if err := c.BindAndValidate(&req); err != nil {
		resp.BadRequest(c, err.Error())
		return
	}
	// In-use protection: refuse deleting an image referenced by running/stopped containers.
	if imgRaw, err := dockerAction(ctx, c, "docker_image", "show", map[string]any{"TYPE": "data"}); err == nil {
		fullRef := req.Name
		if req.Namespace != "" && !strings.Contains(req.Name, "/") {
			fullRef = req.Namespace + "/" + req.Name
		}
		for _, img := range ParseDockerList(imgRaw, "data") {
			imgID := firstStr(img, "id")
			imgName := firstStr(img, "name")
			imgTag := firstStr(img, "tag")
			matched := (req.ID != "" && imgID == req.ID) ||
				(req.Name != "" && imgTag == req.Tag && (imgName == req.Name || imgName == fullRef))
			if matched {
				if cnt, ok := firstNumeric(img, "container_count"); ok && cnt > 0 {
					resp.ErrorWithMessage(c, 1005, fmt.Sprintf("镜像 %s:%s 正被 %d 个容器使用，请先删除对应容器", req.Name, req.Tag, int(cnt)))
					return
				}
				break
			}
		}
	}
	param := map[string]any{
		"namespace": req.Namespace,
		"name":      req.Name,
		"tag":       req.Tag,
	}
	if req.ID != "" {
		param["id"] = req.ID
	}
	handleDockerRaw(ctx, c, "docker_image", "del", param)
}

// CheckDockerUpdates compares local image config sha256 digests and semantic tags
// against upstream OCI manifests (mirroring utterliar1/idocker's content-digest logic).
func CheckDockerUpdates(ctx context.Context, c *app.RequestContext) {
	m := managerFor(c)
	if m == nil {
		return
	}
	ctrRaw, err := dockerAction(ctx, c, "docker_container", "show", map[string]any{"TYPE": "data"})
	if err != nil {
		handleRawError(c, err)
		return
	}
	imgRaw, _ := dockerAction(ctx, c, "docker_image", "show", map[string]any{"TYPE": "data"})

	localByRepoTag := map[string]map[string]any{}
	images := ParseDockerList(imgRaw, "data")
	for _, im := range images {
		key := firstStr(im, "name") + ":" + firstStr(im, "tag")
		localByRepoTag[key] = im
	}

	containers := ParseDockerList(ctrRaw, "data")
	type updateRow struct {
		ContainerName  string `json:"container_name"`
		Image          string `json:"image"`
		Tag            string `json:"tag"`
		LocalDigest    string `json:"local_digest"`
		UpstreamDigest string `json:"upstream_digest"`
		UpdateStatus   string `json:"update_status"` // up_to_date | update_available | unknown
		SuggestedTag   string `json:"suggested_tag,omitempty"`
	}
	rows := make([]updateRow, 0, len(containers))
	updatableCount := 0

	for _, ctr := range containers {
		cName := firstStr(ctr, "name")
		imgFull := firstStr(ctr, "image")
		repo, ns, name, tag := SplitImageRef(imgFull)
		localDigest := NormalizeDigest(firstStr(localByRepoTag[repo+":"+tag], "id"))
		if localDigest == "" {
			localDigest = NormalizeDigest(firstStr(ctr, "image_id", "id"))
		}

		upDigest, ok := fetchUpstreamAmd64ConfigDigest(ctx, repo, tag)
		status := "unknown"
		suggested := ""

		// Also check semantic version upgrade on the same release line (e.g. 1.37.5 -> 1.37.6).
		if newestVer := checkSemverLineUpgrade(ctx, ns, name, tag); newestVer != "" {
			suggested = newestVer
			status = "update_available"
		} else if ok && localDigest != "" && upDigest != "" {
			if strings.EqualFold(localDigest, upDigest) {
				status = "up_to_date"
			} else {
				status = "update_available"
			}
		} else if ok {
			status = "up_to_date"
		}
		if status == "update_available" {
			updatableCount++
		}

		if gdb := db.GetDB(); gdb != nil && cName != "" {
			var base model.DockerDigestBaseline
			if err := gdb.WithContext(ctx).Where("router_name = ? AND container_name = ?", m.Name(), cName).First(&base).Error; err != nil {
				_ = gdb.WithContext(ctx).Create(&model.DockerDigestBaseline{
					RouterName:     m.Name(),
					ContainerName:  cName,
					Image:          imgFull,
					LocalDigest:    localDigest,
					UpstreamDigest: upDigest,
					LatestTag:      suggested,
					UpdateStatus:   status,
					CheckedAt:      time.Now(),
				}).Error
			} else {
				_ = gdb.WithContext(ctx).Model(&base).Updates(map[string]any{
					"image":           imgFull,
					"local_digest":    localDigest,
					"upstream_digest": upDigest,
					"latest_tag":      suggested,
					"update_status":   status,
					"checked_at":      time.Now(),
					"updated_at":      time.Now(),
				}).Error
			}
		}

		rows = append(rows, updateRow{
			ContainerName:  cName,
			Image:          imgFull,
			Tag:            tag,
			LocalDigest:    localDigest,
			UpstreamDigest: upDigest,
			UpdateStatus:   status,
			SuggestedTag:   suggested,
		})
	}

	resp.Success(c, map[string]any{
		"checked_at":     time.Now(),
		"total":          len(rows),
		"updatable_count": updatableCount,
		"items":          rows,
	})
}

// ── Docker Network & Compose Endpoints ────────────────────────────────────────

func ListDockerNetworks(ctx context.Context, c *app.RequestContext) {
	handleDockerRaw(ctx, c, "docker_network", "show", map[string]any{"TYPE": "data"})
}

func CreateDockerNetwork(ctx context.Context, c *app.RequestContext) {
	var req struct {
		Name     string `json:"name"`
		Subnet   string `json:"subnet"`
		Gateway  string `json:"gateway"`
		Subnet6  string `json:"subnet6"`
		Gateway6 string `json:"gateway6"`
		Comment  string `json:"comment"`
	}
	if err := c.BindAndValidate(&req); err != nil {
		resp.BadRequest(c, err.Error())
		return
	}
	if strings.TrimSpace(req.Name) == "" {
		resp.BadRequest(c, "网络名称不能为空")
		return
	}
	handleDockerRaw(ctx, c, "docker_network", "add", map[string]any{
		"name":     strings.TrimSpace(req.Name),
		"subnet":   strings.TrimSpace(req.Subnet),
		"gateway":  strings.TrimSpace(req.Gateway),
		"subnet6":  strings.TrimSpace(req.Subnet6),
		"gateway6": strings.TrimSpace(req.Gateway6),
		"comment":  strings.TrimSpace(req.Comment),
	})
}

func DeleteDockerNetwork(ctx context.Context, c *app.RequestContext) {
	id := strings.TrimSpace(string(c.Param("id")))
	if netRaw, err := dockerAction(ctx, c, "docker_network", "show", map[string]any{"TYPE": "data"}); err == nil {
		for _, n := range ParseDockerList(netRaw, "data") {
			if firstStr(n, "id") == id {
				if cs, ok := n["containers"].([]any); ok && len(cs) > 0 {
					resp.ErrorWithMessage(c, 1005, "该 Docker 网络仍有容器在使用，无法删除")
					return
				}
				break
			}
		}
	}
	handleDockerRaw(ctx, c, "docker_network", "del", map[string]any{"id": id})
}

func ListDockerCompose(ctx context.Context, c *app.RequestContext) {
	handleDockerRaw(ctx, c, "docker_compose", "show", map[string]any{"TYPE": "data"})
}

func GetDockerComposeDetails(ctx context.Context, c *app.RequestContext) {
	id := strings.TrimSpace(string(c.Param("id")))
	handleDockerRaw(ctx, c, "docker_compose", "show", map[string]any{"TYPE": "details", "id": id})
}

func GetDockerComposeDisks(ctx context.Context, c *app.RequestContext) {
	src := strings.TrimSpace(string(c.Query("srcfile")))
	if src == "" {
		src = "/"
	}
	handleDockerRaw(ctx, c, "docker_compose", "show", map[string]any{"TYPE": "disks", "srcfile": src})
}

func CreateDockerCompose(ctx context.Context, c *app.RequestContext) {
	var req map[string]any
	if err := c.BindAndValidate(&req); err != nil {
		resp.BadRequest(c, err.Error())
		return
	}
	handleDockerRaw(ctx, c, "docker_compose", "add", req)
}

func DockerComposeAction(ctx context.Context, c *app.RequestContext) {
	id := strings.TrimSpace(string(c.Param("id")))
	act := strings.ToLower(strings.TrimSpace(string(c.Param("action"))))
	switch act {
	case "up", "down", "restart", "clean", "del", "export":
		handleDockerRaw(ctx, c, "docker_compose", act, map[string]any{"id": id})
	default:
		resp.BadRequest(c, "unsupported compose action: "+act)
	}
}

func GetDockerComposeLogs(ctx context.Context, c *app.RequestContext) {
	id := strings.TrimSpace(string(c.Param("id")))
	now := time.Now().Unix()
	handleDockerRaw(ctx, c, "docker_compose", "show", map[string]any{
		"TYPE":      "log",
		"id":        id,
		"starttime": now - 1800,
		"stoptime":  now,
	})
}

// ── Upstream OCI Manifest & Semantic Version Helpers ──────────────────────────

var (
	dockerHTTPClient = &http.Client{Timeout: 8 * time.Second}
	semverLineRe     = regexp.MustCompile(`^([^\d]*)(\d+(?:\.\d+)+)(.*)$`)
)

func NormalizeDigest(raw string) string {
	s := strings.ToLower(strings.TrimSpace(raw))
	s = strings.TrimPrefix(s, "sha256:")
	return s
}

func fetchRegistryToken(ctx context.Context, repo string) string {
	u := fmt.Sprintf("https://auth.docker.io/token?service=registry.docker.io&scope=repository:%s:pull", repo)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return ""
	}
	resp, err := dockerHTTPClient.Do(req)
	if err != nil {
		return ""
	}
	defer func() { _ = resp.Body.Close() }()
	var body struct {
		Token string `json:"token"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		return ""
	}
	return body.Token
}

// fetchUpstreamAmd64ConfigDigest drills down multi-arch OCI indexes to the amd64
// sub-manifest config.digest so arm64 rebuilds do not cause false-positive updates.
func fetchUpstreamAmd64ConfigDigest(ctx context.Context, repo, tag string) (string, bool) {
	if repo == "" || tag == "" {
		return "", false
	}
	token := fetchRegistryToken(ctx, repo)
	manifestAccept := strings.Join([]string{
		"application/vnd.oci.image.index.v1+json",
		"application/vnd.docker.distribution.manifest.list.v2+json",
		"application/vnd.oci.image.manifest.v1+json",
		"application/vnd.docker.distribution.manifest.v2+json",
	}, ", ")

	fetchManifest := func(ref string) (string, []byte, bool) {
		u := fmt.Sprintf("https://registry-1.docker.io/v2/%s/manifests/%s", repo, ref)
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
		if err != nil {
			return "", nil, false
		}
		req.Header.Set("Accept", manifestAccept)
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		resp, err := dockerHTTPClient.Do(req)
		if err != nil {
			return "", nil, false
		}
		defer func() { _ = resp.Body.Close() }()
		if resp.StatusCode != http.StatusOK {
			return "", nil, false
		}
		b, err := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
		if err != nil {
			return "", nil, false
		}
		return resp.Header.Get("Content-Type"), b, true
	}

	ct, raw, ok := fetchManifest(tag)
	if !ok {
		return "", false
	}
	var parsed struct {
		Config struct {
			Digest string `json:"digest"`
		} `json:"config"`
		Manifests []struct {
			Digest   string `json:"digest"`
			Platform struct {
				Architecture string `json:"architecture"`
				OS           string `json:"os"`
			} `json:"platform"`
		} `json:"manifests"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return "", false
	}
	if len(parsed.Manifests) > 0 || strings.Contains(ct, "index") || strings.Contains(ct, "manifest.list") {
		for _, sub := range parsed.Manifests {
			if sub.Platform.OS == "linux" && sub.Platform.Architecture == "amd64" && sub.Digest != "" {
				_, subRaw, subOK := fetchManifest(sub.Digest)
				if subOK {
					var subParsed struct {
						Config struct {
							Digest string `json:"digest"`
						} `json:"config"`
					}
					if json.Unmarshal(subRaw, &subParsed) == nil && subParsed.Config.Digest != "" {
						return NormalizeDigest(subParsed.Config.Digest), true
					}
				}
			}
		}
		return "", false
	}
	if parsed.Config.Digest != "" {
		return NormalizeDigest(parsed.Config.Digest), true
	}
	return "", false
}

func checkSemverLineUpgrade(ctx context.Context, namespace, name, currentTag string) string {
	curPrefix, curNums, curSuffix, curOK := parseSemverTag(currentTag)
	if !curOK {
		return ""
	}
	u := fmt.Sprintf("https://hub.docker.com/v2/repositories/%s/%s/tags?page_size=100", namespace, name)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return ""
	}
	resp, err := dockerHTTPClient.Do(req)
	if err != nil {
		return ""
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return ""
	}
	var body struct {
		Results []struct {
			Name string `json:"name"`
		} `json:"results"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		return ""
	}
	bestTag := currentTag
	bestNums := curNums
	for _, r := range body.Results {
		pre, nums, suf, ok := parseSemverTag(r.Name)
		if !ok || pre != curPrefix || suf != curSuffix {
			continue
		}
		if compareNumericSemver(nums, bestNums) > 0 {
			bestNums = nums
			bestTag = r.Name
		}
	}
	if bestTag != currentTag {
		return bestTag
	}
	return ""
}

func parseSemverTag(tag string) (prefix string, nums []int, suffix string, ok bool) {
	lower := strings.ToLower(strings.TrimSpace(tag))
	// Ignore common non-release floating variant tags.
	switch lower {
	case "latest", "stable", "main", "master", "dev", "slim", "ssh", "alpine", "edge":
		return "", nil, "", false
	}
	m := semverLineRe.FindStringSubmatch(tag)
	if len(m) != 4 {
		return "", nil, "", false
	}
	parts := strings.Split(m[2], ".")
	nums = make([]int, len(parts))
	for i, p := range parts {
		v, err := strconv.Atoi(p)
		if err != nil {
			return "", nil, "", false
		}
		nums[i] = v
	}
	return m[1], nums, m[3], true
}

func compareNumericSemver(a, b []int) int {
	n := len(a)
	if len(b) > n {
		n = len(b)
	}
	for i := 0; i < n; i++ {
		av, bv := 0, 0
		if i < len(a) {
			av = a[i]
		}
		if i < len(b) {
			bv = b[i]
		}
		if av > bv {
			return 1
		}
		if av < bv {
			return -1
		}
	}
	return 0
}

// Keep unused bytes import clean if refactored later.
var _ = bytes.NewReader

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

// probeUpstreamTagExists implements idocker's 3-state tag preflight:
// returns (exists=false, checked=true) ONLY on explicit HTTP 404; network/auth errors return checked=false.
func probeUpstreamTagExists(ctx context.Context, repo, tag string) (exists bool, checked bool) {
	if repo == "" || tag == "" {
		return true, false
	}
	token := fetchRegistryToken(ctx, repo)
	u := fmt.Sprintf("https://registry-1.docker.io/v2/%s/manifests/%s", repo, tag)
	req, err := http.NewRequestWithContext(ctx, http.MethodHead, u, nil)
	if err != nil {
		return true, false
	}
	req.Header.Set("Accept", "application/vnd.docker.distribution.manifest.v2+json, application/vnd.oci.image.index.v1+json, application/vnd.oci.image.manifest.v1+json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := dockerHTTPClient.Do(req)
	if err != nil {
		return true, false
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode == http.StatusNotFound {
		return false, true
	}
	if resp.StatusCode == http.StatusOK {
		return true, true
	}
	return true, false
}
