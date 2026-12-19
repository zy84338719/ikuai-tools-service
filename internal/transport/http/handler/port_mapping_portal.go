package handler

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/oekit/logx"
	"github.com/zy84338719/ikuai-tools-service/internal/pkg/resp"
	"github.com/zy84338719/ikuai-tools-service/internal/repo/db"
	"github.com/zy84338719/ikuai-tools-service/internal/repo/db/model"
	"gorm.io/gorm"
)

// ── Port Range Parsing & Conflict Detection ───────────────────────────────────

type portRange struct {
	Lo int `json:"lo"`
	Hi int `json:"hi"`
}

func (r portRange) overlaps(o portRange) bool {
	return r.Lo <= o.Hi && o.Lo <= r.Hi
}

// ParsePortRanges validates comma-separated ports/ranges ("80", "8000-8010", "80,443").
func ParsePortRanges(spec string) ([]portRange, error) {
	spec = strings.TrimSpace(spec)
	if spec == "" {
		return nil, fmt.Errorf("端口不能为空")
	}
	parts := strings.Split(spec, ",")
	if len(parts) > 64 {
		return nil, fmt.Errorf("端口段数量超出上限（最多 64 段）")
	}
	out := make([]portRange, 0, len(parts))
	for _, raw := range parts {
		item := strings.TrimSpace(raw)
		if item == "" {
			return nil, fmt.Errorf("端口格式包含空项: %q", spec)
		}
		seg := strings.SplitN(item, "-", 2)
		lo, err := strconv.Atoi(strings.TrimSpace(seg[0]))
		if err != nil || lo < 1 || lo > 65535 {
			return nil, fmt.Errorf("无效端口号: %q", item)
		}
		hi := lo
		if len(seg) == 2 {
			hi, err = strconv.Atoi(strings.TrimSpace(seg[1]))
			if err != nil || hi < lo || hi > 65535 {
				return nil, fmt.Errorf("无效端口区间: %q", item)
			}
		}
		out = append(out, portRange{Lo: lo, Hi: hi})
	}
	return out, nil
}

func protocolsOverlap(a, b string) bool {
	parse := func(s string) (tcp, udp bool) {
		s = strings.ToLower(strings.TrimSpace(s))
		if s == "" || s == "tcp+udp" || s == "tcp/udp" || s == "any" {
			return true, true
		}
		if strings.Contains(s, "tcp") {
			tcp = true
		}
		if strings.Contains(s, "udp") {
			udp = true
		}
		if !tcp && !udp {
			return true, true
		}
		return
	}
	at, au := parse(a)
	bt, bu := parse(b)
	return (at && bt) || (au && bu)
}

func parseWANInterfaces(raw string) ([]string, error) {
	if strings.TrimSpace(raw) == "" {
		return []string{"wan1"}, nil
	}
	parts := strings.Split(raw, ",")
	if len(parts) > 32 {
		return nil, fmt.Errorf("WAN 接口数量过多")
	}
	seen := map[string]struct{}{}
	var out []string
	for _, p := range parts {
		s := strings.TrimSpace(p)
		if s == "" || len(s) > 64 || strings.ContainsAny(s, "\r\n\t") {
			return nil, fmt.Errorf("无效 WAN 接口名: %q", p)
		}
		if _, ok := seen[s]; !ok {
			seen[s] = struct{}{}
			out = append(out, s)
		}
	}
	return out, nil
}

func interfacesOverlap(a, b []string) bool {
	for _, x := range a {
		for _, y := range b {
			if strings.EqualFold(x, y) {
				return true
			}
		}
	}
	return false
}

// PortConflict describes an overlapping WAN port collision between two DNAT rules.
type PortConflict struct {
	Interface string `json:"interface"`
	Protocol  string `json:"protocol"`
	RuleA     string `json:"rule_a"`
	PortA     string `json:"port_a"`
	RuleB     string `json:"rule_b"`
	PortB     string `json:"port_b"`
}

// DetectPortConflicts scans a list of DNAT rules and reports every overlapping WAN port pair.
func DetectPortConflicts(rules []map[string]any) []PortConflict {
	type parsedRule struct {
		id     string
		name   string
		wan    string
		proto  string
		ifaces []string
		ranges []portRange
	}
	parsed := make([]parsedRule, 0, len(rules))
	for i, r := range rules {
		wan := strings.TrimSpace(fmt.Sprint(r["wan_port"]))
		if wan == "" || wan == "<nil>" {
			continue
		}
		rs, err := ParsePortRanges(wan)
		if err != nil {
			continue
		}
		lan := strings.TrimSpace(fmt.Sprint(r["lan_port"]))
		if lan == "" || lan == "<nil>" {
			lan = wan
		}
		if lr, err := ParsePortRanges(lan); err != nil || len(lr) != len(rs) {
			continue
		}
		ifaces, err := parseWANInterfaces(strFromMap(r, "interface", "wan_interface"))
		if err != nil {
			ifaces = []string{"wan1"}
		}
		id := strings.TrimSpace(fmt.Sprint(r["id"]))
		if id == "" || id == "<nil>" {
			id = fmt.Sprintf("row_%d", i)
		}
		name := strFromMap(r, "tagname", "name")
		if name == "" {
			name = "DNAT#" + id
		}
		parsed = append(parsed, parsedRule{
			id:     id,
			name:   name,
			wan:    wan,
			proto:  strFromMap(r, "protocol"),
			ifaces: ifaces,
			ranges: rs,
		})
	}

	var conflicts []PortConflict
	for i := 0; i < len(parsed); i++ {
		for j := i + 1; j < len(parsed); j++ {
			a, b := parsed[i], parsed[j]
			if !protocolsOverlap(a.proto, b.proto) || !interfacesOverlap(a.ifaces, b.ifaces) {
				continue
			}
			hit := false
			for _, ra := range a.ranges {
				for _, rb := range b.ranges {
					if ra.overlaps(rb) {
						hit = true
						break
					}
				}
				if hit {
					break
				}
			}
			if hit {
				conflicts = append(conflicts, PortConflict{
					Interface: strings.Join(a.ifaces, ","),
					Protocol:  a.proto + " vs " + b.proto,
					RuleA:     a.name + " (#" + a.id + ")",
					PortA:     a.wan,
					RuleB:     b.name + " (#" + b.id + ")",
					PortB:     b.wan,
				})
			}
		}
	}
	return conflicts
}

func strFromMap(m map[string]any, keys ...string) string {
	for _, k := range keys {
		if v, ok := m[k]; ok && v != nil {
			s := strings.TrimSpace(fmt.Sprint(v))
			if s != "" && s != "<nil>" {
				return s
			}
		}
	}
	return ""
}

func boolFromMap(m map[string]any, key string) bool {
	if v, ok := m[key]; ok && v != nil {
		if isTruthyEnabled(v) {
			return true
		}
	}
	return false
}

// ── Managed Port Mapping Handlers (DNAT + Conflict Detection + Quota Ledger) ──

func fetchDNATRules(ctx context.Context, c *app.RequestContext) ([]map[string]any, error) {
	m := managerFor(c)
	if m == nil {
		return nil, fmt.Errorf("router not found")
	}
	raw, err := m.RawCall(ctx, "GET", "/network/dnat/rules", map[string]string{"limit": "500"}, nil, false)
	if err != nil {
		return nil, err
	}
	var arr []map[string]any
	_ = json.Unmarshal(raw, &arr)
	if arr == nil {
		arr = []map[string]any{}
	}
	return arr, nil
}

func GetPortMappingsManaged(ctx context.Context, c *app.RequestContext) {
	m := managerFor(c)
	if m == nil {
		return
	}
	rules, err := fetchDNATRules(ctx, c)
	if err != nil {
		handleRawError(c, err)
		return
	}

	ledgerMap := map[string]model.PortMappingLedger{}
	if gdb := db.GetDB(); gdb != nil {
		var rows []model.PortMappingLedger
		_ = gdb.WithContext(ctx).Where("router_name = ?", m.Name()).Find(&rows).Error
		for _, row := range rows {
			ledgerMap[row.IkuaiRuleID] = row
		}
	}

	activeCount := 0
	enriched := make([]map[string]any, 0, len(rules))
	for _, r := range rules {
		if boolFromMap(r, "enabled") {
			activeCount++
		}
		cp := map[string]any{}
		for k, v := range r {
			cp[k] = v
		}
		rid := strFromMap(r, "id")
		if lg, ok := ledgerMap[rid]; ok {
			cp["owner"] = lg.Owner
			cp["managed"] = true
		} else {
			cp["owner"] = "router"
			cp["managed"] = false
		}
		enriched = append(enriched, cp)
	}

	conflicts := DetectPortConflicts(rules)
	if conflicts == nil {
		conflicts = []PortConflict{}
	}

	// Count WAN-port slots per rule (each port counts as 1).
	portSlots := 0
	for _, r := range rules {
		if rs, err := ParsePortRanges(strFromMap(r, "wan_port")); err == nil {
			for _, seg := range rs {
				portSlots += seg.Hi - seg.Lo + 1
			}
		}
	}

	resp.Success(c, map[string]any{
		"router_id": m.Name(),
		"rules":     enriched,
		"conflicts": conflicts,
		"summary": map[string]any{
			"total_rules":    len(enriched),
			"enabled_rules":  activeCount,
			"disabled_rules": len(enriched) - activeCount,
			"wan_port_slots": portSlots,
			"conflict_count": len(conflicts),
			"tracked_ledger": len(ledgerMap),
		},
	})
}

func CreatePortMappingManaged(ctx context.Context, c *app.RequestContext) {
	m := managerFor(c)
	if m == nil {
		return
	}
	var req struct {
		TagName       string `json:"tagname"`
		Interface     string `json:"interface"`
		WanPort       string `json:"wan_port"`
		LanAddr       string `json:"lan_addr"`
		LanPort       string `json:"lan_port"`
		Protocol      string `json:"protocol"`
		Comment       string `json:"comment"`
		Enabled       *bool  `json:"enabled"`
		Owner         string `json:"owner"`
		AllowConflict bool   `json:"allow_conflict"`
	}
	if err := c.BindAndValidate(&req); err != nil {
		resp.BadRequest(c, err.Error())
		return
	}
	if err := validateDNATFields(req.WanPort, req.LanPort, req.LanAddr, req.Protocol, req.Interface); err != nil {
		resp.BadRequest(c, err.Error())
		return
	}
	if req.Protocol == "" {
		req.Protocol = "tcp"
	}
	if req.Interface == "" {
		req.Interface = "wan1"
	}

	if !req.AllowConflict {
		if existing, err := fetchDNATRules(ctx, c); err == nil {
			candidate := map[string]any{
				"id":        "new",
				"tagname":   req.TagName,
				"wan_port":  req.WanPort,
				"lan_port":  req.LanPort,
				"lan_addr":  req.LanAddr,
				"protocol":  req.Protocol,
				"interface": req.Interface,
			}
			testList := append([]map[string]any{}, existing...)
			testList = append(testList, candidate)
			if confs := DetectPortConflicts(testList); len(confs) > 0 {
				resp.ErrorWithData(c, 1005, "检测到外网端口冲突，未创建规则", confs)
				return
			}
		}
	}

	enabledStr := "yes"
	enabledBool := true
	if req.Enabled != nil && !*req.Enabled {
		enabledStr = "no"
		enabledBool = false
	}
	body := map[string]any{
		"tagname":   strings.TrimSpace(req.TagName),
		"interface": req.Interface,
		"wan_port":  req.WanPort,
		"lan_addr":  strings.TrimSpace(req.LanAddr),
		"lan_port":  req.LanPort,
		"protocol":  req.Protocol,
		"comment":   strings.TrimSpace(req.Comment),
		"enabled":   enabledStr,
	}
	raw, err := m.RawCall(ctx, "POST", "/network/dnat/rules", nil, body, isDryRun(c))
	if err != nil {
		handleRawError(c, err)
		return
	}

	if !isDryRun(c) && db.GetDB() != nil {
		rowID := strFromMap(unwrapMap(raw), "rowid", "id")
		owner := strings.TrimSpace(req.Owner)
		if owner == "" {
			owner = "admin"
		}
		if rowID != "" {
			_ = db.GetDB().WithContext(ctx).Create(&model.PortMappingLedger{
				RouterName:   m.Name(),
				IkuaiRuleID:  rowID,
				Owner:        owner,
				TagName:      body["tagname"].(string),
				WanPort:      req.WanPort,
				LanAddr:      body["lan_addr"].(string),
				LanPort:      req.LanPort,
				Protocol:     req.Protocol,
				WanInterface: req.Interface,
				Enabled:      enabledBool,
				Comment:      body["comment"].(string),
			}).Error
			recalcQuotaUsed(ctx, owner)
		}
	}
	writeRawJSON(c, raw)
}

func UpdatePortMappingManaged(ctx context.Context, c *app.RequestContext) {
	m := managerFor(c)
	if m == nil {
		return
	}
	id := strings.TrimSpace(string(c.Param("id")))
	var req struct {
		TagName       string `json:"tagname"`
		Interface     string `json:"interface"`
		WanPort       string `json:"wan_port"`
		LanAddr       string `json:"lan_addr"`
		LanPort       string `json:"lan_port"`
		Protocol      string `json:"protocol"`
		Comment       string `json:"comment"`
		Enabled       *bool  `json:"enabled"`
		AllowConflict bool   `json:"allow_conflict"`
	}
	if err := c.BindAndValidate(&req); err != nil {
		resp.BadRequest(c, err.Error())
		return
	}
	if err := validateDNATFields(req.WanPort, req.LanPort, req.LanAddr, req.Protocol, req.Interface); err != nil {
		resp.BadRequest(c, err.Error())
		return
	}
	if req.Protocol == "" {
		req.Protocol = "tcp"
	}
	if req.Interface == "" {
		req.Interface = "wan1"
	}

	if !req.AllowConflict {
		if existing, err := fetchDNATRules(ctx, c); err == nil {
			var others []map[string]any
			for _, r := range existing {
				if strFromMap(r, "id") != id {
					others = append(others, r)
				}
			}
			others = append(others, map[string]any{
				"id":        id,
				"tagname":   req.TagName,
				"wan_port":  req.WanPort,
				"lan_port":  req.LanPort,
				"lan_addr":  req.LanAddr,
				"protocol":  req.Protocol,
				"interface": req.Interface,
			})
			if confs := DetectPortConflicts(others); len(confs) > 0 {
				resp.ErrorWithData(c, 1005, "修改后存在外网端口冲突，已阻止保存", confs)
				return
			}
		}
	}

	enabledStr := "yes"
	enabledBool := true
	if req.Enabled != nil && !*req.Enabled {
		enabledStr = "no"
		enabledBool = false
	}
	body := map[string]any{
		"tagname":   strings.TrimSpace(req.TagName),
		"interface": req.Interface,
		"wan_port":  req.WanPort,
		"lan_addr":  strings.TrimSpace(req.LanAddr),
		"lan_port":  req.LanPort,
		"protocol":  req.Protocol,
		"comment":   strings.TrimSpace(req.Comment),
		"enabled":   enabledStr,
	}
	raw, err := m.RawCall(ctx, "PUT", fmt.Sprintf("/network/dnat/rules/%s", id), nil, body, isDryRun(c))
	if err != nil {
		handleRawError(c, err)
		return
	}

	if !isDryRun(c) && db.GetDB() != nil {
		_ = db.GetDB().WithContext(ctx).Model(&model.PortMappingLedger{}).
			Where("router_name = ? AND ikuai_rule_id = ?", m.Name(), id).
			Updates(map[string]any{
				"tagname":       body["tagname"],
				"wan_port":      req.WanPort,
				"lan_addr":      body["lan_addr"],
				"lan_port":      req.LanPort,
				"protocol":      req.Protocol,
				"wan_interface": req.Interface,
				"enabled":       enabledBool,
				"comment":       body["comment"],
				"updated_at":    time.Now(),
			}).Error
	}
	writeRawJSON(c, raw)
}

func TogglePortMappingManaged(ctx context.Context, c *app.RequestContext) {
	m := managerFor(c)
	if m == nil {
		return
	}
	id := strings.TrimSpace(string(c.Param("id")))
	var req struct {
		Enabled bool `json:"enabled"`
	}
	if err := c.BindAndValidate(&req); err != nil {
		resp.BadRequest(c, err.Error())
		return
	}
	enStr := "no"
	if req.Enabled {
		enStr = "yes"
	}
	raw, err := m.RawCall(ctx, "PATCH", fmt.Sprintf("/network/dnat/rules/%s", id), nil, map[string]any{"enabled": enStr}, isDryRun(c))
	if err != nil {
		handleRawError(c, err)
		return
	}
	if !isDryRun(c) && db.GetDB() != nil {
		_ = db.GetDB().WithContext(ctx).Model(&model.PortMappingLedger{}).
			Where("router_name = ? AND ikuai_rule_id = ?", m.Name(), id).
			Update("enabled", req.Enabled).Error
	}
	writeRawJSON(c, raw)
}

func DeletePortMappingManaged(ctx context.Context, c *app.RequestContext) {
	m := managerFor(c)
	if m == nil {
		return
	}
	id := strings.TrimSpace(string(c.Param("id")))
	raw, err := m.RawCall(ctx, "DELETE", fmt.Sprintf("/network/dnat/rules/%s", id), nil, nil, isDryRun(c))
	if err != nil {
		handleRawError(c, err)
		return
	}
	if !isDryRun(c) && db.GetDB() != nil {
		var row model.PortMappingLedger
		if err := db.GetDB().WithContext(ctx).Where("router_name = ? AND ikuai_rule_id = ?", m.Name(), id).First(&row).Error; err == nil {
			_ = db.GetDB().WithContext(ctx).Delete(&row).Error
			recalcQuotaUsed(ctx, row.Owner)
		}
	}
	writeRawJSON(c, raw)
}

// ReconcilePortMappingLedger aligns the local ledger and quota counters with
// actual live DNAT rules on the target router.
func ReconcilePortMappingLedger(ctx context.Context, c *app.RequestContext) {
	m := managerFor(c)
	if m == nil {
		return
	}
	rules, err := fetchDNATRules(ctx, c)
	if err != nil {
		handleRawError(c, err)
		return
	}
	gdb := db.GetDB()
	if gdb == nil {
		resp.Success(c, map[string]any{"synced": len(rules)})
		return
	}
	liveIDs := map[string]bool{}
	for _, r := range rules {
		id := strFromMap(r, "id")
		if id == "" {
			continue
		}
		liveIDs[id] = true
		var existing model.PortMappingLedger
		if err := gdb.WithContext(ctx).Where("router_name = ? AND ikuai_rule_id = ?", m.Name(), id).First(&existing).Error; err != nil {
			_ = gdb.WithContext(ctx).Create(&model.PortMappingLedger{
				RouterName:   m.Name(),
				IkuaiRuleID:  id,
				Owner:        "admin",
				TagName:      strFromMap(r, "tagname", "name"),
				WanPort:      strFromMap(r, "wan_port"),
				LanAddr:      strFromMap(r, "lan_addr"),
				LanPort:      strFromMap(r, "lan_port"),
				Protocol:     strFromMap(r, "protocol"),
				WanInterface: strFromMap(r, "interface"),
				Enabled:      boolFromMap(r, "enabled"),
				Comment:      strFromMap(r, "comment"),
			}).Error
		} else {
			_ = gdb.WithContext(ctx).Model(&existing).Updates(map[string]any{
				"tagname":       strFromMap(r, "tagname", "name"),
				"wan_port":      strFromMap(r, "wan_port"),
				"lan_addr":      strFromMap(r, "lan_addr"),
				"lan_port":      strFromMap(r, "lan_port"),
				"protocol":      strFromMap(r, "protocol"),
				"wan_interface": strFromMap(r, "interface"),
				"enabled":       boolFromMap(r, "enabled"),
				"comment":       strFromMap(r, "comment"),
				"updated_at":    time.Now(),
			}).Error
		}
	}
	var localRows []model.PortMappingLedger
	_ = gdb.WithContext(ctx).Where("router_name = ?", m.Name()).Find(&localRows).Error
	pruned := 0
	for _, row := range localRows {
		if !liveIDs[row.IkuaiRuleID] {
			_ = gdb.WithContext(ctx).Delete(&row).Error
			pruned++
		}
	}
	recalcAllQuotas(ctx)
	logx.Info("reconciled port mapping ledger", "router", m.Name(), "live", len(rules), "pruned", pruned)
	resp.Success(c, map[string]any{"live_rules": len(rules), "pruned": pruned})
}

// ── Quotas, Announcements & Site Branding Portal API ──────────────────────────

func ListPortQuotas(ctx context.Context, c *app.RequestContext) {
	gdb := db.GetDB()
	var rows []model.PortQuota
	if gdb != nil {
		_ = gdb.WithContext(ctx).Order("owner ASC").Find(&rows).Error
	}
	if rows == nil {
		rows = []model.PortQuota{}
	}
	resp.Success(c, rows)
}

func UpsertPortQuota(ctx context.Context, c *app.RequestContext) {
	var req struct {
		Owner    string `json:"owner"`
		MaxPorts int    `json:"max_ports"`
		Comment  string `json:"comment"`
	}
	if err := c.BindAndValidate(&req); err != nil {
		resp.BadRequest(c, err.Error())
		return
	}
	owner := strings.TrimSpace(req.Owner)
	if owner == "" || req.MaxPorts < 0 || req.MaxPorts > 10000 {
		resp.BadRequest(c, "有效的 owner 与非负 max_ports 均为必填")
		return
	}
	gdb := db.GetDB()
	var q model.PortQuota
	if err := gdb.WithContext(ctx).Where("owner = ?", owner).First(&q).Error; err != nil {
		q = model.PortQuota{Owner: owner, MaxPorts: req.MaxPorts, Comment: strings.TrimSpace(req.Comment)}
		_ = gdb.WithContext(ctx).Create(&q).Error
	} else {
		q.MaxPorts = req.MaxPorts
		q.Comment = strings.TrimSpace(req.Comment)
		q.UpdatedAt = time.Now()
		_ = gdb.WithContext(ctx).Save(&q).Error
	}
	recalcQuotaUsed(ctx, owner)
	_ = gdb.WithContext(ctx).Where("owner = ?", owner).First(&q).Error
	resp.Success(c, q)
}

var htmlTagRe = regexp.MustCompile(`<[^>]*>`)

func stripHTML(s string) string {
	s = htmlTagRe.ReplaceAllString(s, "")
	return strings.TrimSpace(s)
}

func ListAnnouncements(ctx context.Context, c *app.RequestContext) {
	gdb := db.GetDB()
	limit := 20
	var rows []model.PortalAnnouncement
	if gdb != nil {
		_ = gdb.WithContext(ctx).Order("id DESC").Limit(limit).Find(&rows).Error
	}
	if rows == nil {
		rows = []model.PortalAnnouncement{}
	}
	resp.Success(c, rows)
}

func CreateAnnouncement(ctx context.Context, c *app.RequestContext) {
	var req struct {
		Title   string `json:"title"`
		Content string `json:"content"`
		Author  string `json:"author"`
	}
	if err := c.BindAndValidate(&req); err != nil {
		resp.BadRequest(c, err.Error())
		return
	}
	title := stripHTML(req.Title)
	content := stripHTML(req.Content)
	if title == "" {
		resp.BadRequest(c, "公告标题不能为空")
		return
	}
	if strings.TrimSpace(req.Author) == "" {
		req.Author = "admin"
	}
	row := &model.PortalAnnouncement{
		Title:   title,
		Content: content,
		Author:  strings.TrimSpace(req.Author),
	}
	if err := db.GetDB().WithContext(ctx).Create(row).Error; err != nil {
		resp.InternalError(c, err.Error())
		return
	}
	resp.Success(c, row)
}

func UpdateAnnouncement(ctx context.Context, c *app.RequestContext) {
	id := strings.TrimSpace(string(c.Param("id")))
	var req struct {
		Title   string `json:"title"`
		Content string `json:"content"`
	}
	if err := c.BindAndValidate(&req); err != nil {
		resp.BadRequest(c, err.Error())
		return
	}
	title := stripHTML(req.Title)
	content := stripHTML(req.Content)
	if title == "" {
		resp.BadRequest(c, "公告标题不能为空")
		return
	}
	res := db.GetDB().WithContext(ctx).Model(&model.PortalAnnouncement{}).Where("id = ?", id).Updates(map[string]any{
		"title":      title,
		"content":    content,
		"updated_at": time.Now(),
	})
	if res.Error != nil {
		resp.InternalError(c, res.Error.Error())
		return
	}
	if res.RowsAffected == 0 {
		resp.NotFound(c, "公告不存在")
		return
	}
	resp.Success(c, nil)
}

func DeleteAnnouncement(ctx context.Context, c *app.RequestContext) {
	id := strings.TrimSpace(string(c.Param("id")))
	_ = db.GetDB().WithContext(ctx).Where("id = ?", id).Delete(&model.PortalAnnouncement{}).Error
	resp.Success(c, nil)
}

var publicSiteKeys = []string{"site_name", "site_desc", "contact_info", "footer_text"}

func GetPortalSite(ctx context.Context, c *app.RequestContext) {
	out := map[string]string{
		"site_name":    "iKuai 路由器统一管理平台",
		"site_desc":    "CloudWeGo + oekit + 跨网 Agent",
		"contact_info": "",
		"footer_text":  "iKuai Management Portal",
	}
	if gdb := db.GetDB(); gdb != nil {
		var rows []model.PortalSetting
		_ = gdb.WithContext(ctx).Where("key IN ?", publicSiteKeys).Find(&rows).Error
		for _, r := range rows {
			out[r.Key] = r.Value
		}
	}
	resp.Success(c, out)
}

func UpdatePortalSite(ctx context.Context, c *app.RequestContext) {
	var req map[string]string
	if err := c.BindAndValidate(&req); err != nil {
		resp.BadRequest(c, err.Error())
		return
	}
	gdb := db.GetDB()
	for _, k := range publicSiteKeys {
		if v, ok := req[k]; ok {
			_ = gdb.WithContext(ctx).Save(&model.PortalSetting{
				Key:       k,
				Value:     stripHTML(v),
				UpdatedAt: time.Now(),
			}).Error
		}
	}
	GetPortalSite(ctx, c)
}

func validateDNATFields(wanPort, lanPort, lanAddr, protocol, iface string) error {
	wr, err := ParsePortRanges(wanPort)
	if err != nil {
		return fmt.Errorf("外网端口无效: %w", err)
	}
	lr, err := ParsePortRanges(lanPort)
	if err != nil {
		return fmt.Errorf("内网端口无效: %w", err)
	}
	if len(wr) != len(lr) {
		return fmt.Errorf("外网端口与内网端口段数量必须一致")
	}
	if net.ParseIP(strings.TrimSpace(lanAddr)) == nil || strings.Contains(lanAddr, ":") {
		return fmt.Errorf("内网目标地址必须是有效 IPv4 地址: %q", lanAddr)
	}
	if protocol != "" && protocol != "tcp" && protocol != "udp" && protocol != "tcp+udp" {
		return fmt.Errorf("协议必须为 tcp、udp 或 tcp+udp")
	}
	if _, err := parseWANInterfaces(iface); err != nil {
		return err
	}
	return nil
}

func recalcQuotaUsed(ctx context.Context, owner string) {
	gdb := db.GetDB()
	if gdb == nil || owner == "" {
		return
	}
	var cnt int64
	_ = gdb.WithContext(ctx).Model(&model.PortMappingLedger{}).Where("owner = ?", owner).Count(&cnt).Error
	_ = gdb.WithContext(ctx).Model(&model.PortQuota{}).Where("owner = ?", owner).Update("used_ports", int(cnt)).Error
}

func recalcAllQuotas(ctx context.Context) {
	gdb := db.GetDB()
	if gdb == nil {
		return
	}
	var quotas []model.PortQuota
	_ = gdb.WithContext(ctx).Find(&quotas).Error
	sort.Slice(quotas, func(i, j int) bool { return quotas[i].Owner < quotas[j].Owner })
	for _, q := range quotas {
		recalcQuotaUsed(ctx, q.Owner)
	}
}

var _ = gorm.ErrRecordNotFound
