package wolbot

import (
	"fmt"
	"strings"
)

// Target describes one registered Wake-on-LAN device visible to bots & UI.
type Target struct {
	ID          uint   `json:"id"`
	Name        string `json:"name"`
	MAC         string `json:"mac"`
	RouterName  string `json:"router_name"`
	BroadcastIP string `json:"broadcast_ip"`
	Port        int    `json:"port"`
}

var (
	wakeKeywords   = []string{"开机", "唤醒", "启动", "打开", "开启", "wake", "wol", "power on", "poweron", "boot"}
	statusKeywords = []string{"状态", "在吗", "status", "ping", "在线"}
	helpKeywords   = []string{"帮助", "help", "菜单", "?", "？"}
	listKeywords   = []string{"列表", "list", "设备"}
	noiseTokens    = []string{"帮我", "帮忙", "麻烦", "请", "给我", "把", "一下", "下", "的"}
)

// ActionWakeFunc performs the actual Wake-on-LAN call and returns a status message.
type ActionWakeFunc func(target Target, channel, actor string) (string, error)

// Engine translates chat/voice commands ("打开 办公电脑", "状态", "设备", "帮助")
// into safe Wake-on-LAN actions while blocking ambiguous matches.
type Engine struct {
	Targets   []Target
	WakeFn    ActionWakeFunc
	Channel   string
	Actor     string
	UptimeSec int64
	WakeCount int64
}

// Handle processes one inbound message text and returns the markdown reply.
func (e *Engine) Handle(text string) string {
	t := stripAtMention(text)
	low := strings.ToLower(t)

	if t == "" || containsKeyword(low, helpKeywords) {
		return e.helpText()
	}
	if containsKeyword(low, listKeywords) {
		return e.listText()
	}
	if containsKeyword(low, statusKeywords) {
		return fmt.Sprintf("**iKuai 远程开机助手在线**\n\n- 运行时间：%d 秒\n- 已登记设备：%d 台\n- 累计唤醒：%d 次", e.UptimeSec, len(e.Targets), e.WakeCount)
	}
	if kw := firstKeyword(t, wakeKeywords); kw != "" {
		arg := cleanTargetArg(strings.Replace(t, kw, "", 1))
		return e.executeWake(arg)
	}
	return fmt.Sprintf("没听懂 `%s`。\n\n%s", t, e.helpText())
}

func (e *Engine) executeWake(arg string) string {
	if len(e.Targets) == 0 {
		return "⚠️ 还没有登记任何 WOL 设备，请先在 Web 控制台「远程开机 WOL」中添加。"
	}
	var matched []Target
	if arg == "" {
		if len(e.Targets) == 1 {
			matched = e.Targets
		} else {
			return fmt.Sprintf("请指定要开哪台设备，例如：`打开 %s`。\n\n%s", e.Targets[0].Name, e.listText())
		}
	} else {
		argLow := strings.ToLower(arg)
		// Exact match first; if none, substring match.
		for _, tgt := range e.Targets {
			if strings.ToLower(tgt.Name) == argLow || strings.ToLower(NormalizeMAC(tgt.MAC)) == argLow {
				matched = append(matched, tgt)
			}
		}
		if len(matched) == 0 {
			for _, tgt := range e.Targets {
				nameLow := strings.ToLower(tgt.Name)
				if strings.Contains(nameLow, argLow) || strings.Contains(argLow, nameLow) {
					matched = append(matched, tgt)
				}
			}
		}
	}

	if len(matched) == 0 {
		return fmt.Sprintf("没找到设备 `%s`。\n\n%s", arg, e.listText())
	}
	if len(matched) > 1 {
		var names []string
		for _, m := range matched {
			names = append(names, fmt.Sprintf("%s (`%s`)", m.Name, m.MAC))
		}
		return fmt.Sprintf("匹配到多台设备（%s），请说得更具体一点，避免误开。", strings.Join(names, "、"))
	}

	tgt := matched[0]
	if e.WakeFn == nil {
		return fmt.Sprintf("✅ 已触发唤醒：%s (`%s`)", tgt.Name, tgt.MAC)
	}
	resMsg, err := e.WakeFn(tgt, e.Channel, e.Actor)
	if err != nil {
		return fmt.Sprintf("❌ 唤醒 **%s** (`%s`) 失败：%v", tgt.Name, tgt.MAC, err)
	}
	if resMsg == "" {
		resMsg = "唤醒指令已下发"
	}
	return fmt.Sprintf("✅ 已唤醒 **%s** (`%s`)：%s", tgt.Name, tgt.MAC, resMsg)
}

func (e *Engine) helpText() string {
	var b strings.Builder
	b.WriteString("**iKuai 远程开机助手**\n\n")
	b.WriteString("- `打开 设备名` —— 唤醒指定设备（也支持 开机 / 唤醒 / 启动）\n")
	b.WriteString("- `设备` —— 查看已登记的电脑清单\n")
	b.WriteString("- `状态` —— 查看通道状态\n")
	b.WriteString("- `帮助` —— 显示本菜单\n")
	if len(e.Targets) > 0 {
		b.WriteString("\n**已登记设备**\n")
		for _, t := range e.Targets {
			fmt.Fprintf(&b, "- %s —— `%s`\n", t.Name, t.MAC)
		}
	}
	return strings.TrimSpace(b.String())
}

func (e *Engine) listText() string {
	if len(e.Targets) == 0 {
		return "⚠️ 还没有登记任何设备。"
	}
	var b strings.Builder
	b.WriteString("**已登记 WOL 设备**\n")
	for _, t := range e.Targets {
		fmt.Fprintf(&b, "- %s —— `%s`\n", t.Name, t.MAC)
	}
	return strings.TrimSpace(b.String())
}

func stripAtMention(s string) string {
	s = strings.TrimSpace(s)
	for strings.HasPrefix(s, "@") {
		fields := strings.Fields(s)
		if len(fields) <= 1 {
			return ""
		}
		s = strings.TrimSpace(strings.TrimPrefix(s, fields[0]))
	}
	return s
}

func containsKeyword(low string, kws []string) bool {
	for _, kw := range kws {
		if strings.Contains(low, kw) {
			return true
		}
	}
	return false
}

func firstKeyword(orig string, kws []string) string {
	low := strings.ToLower(orig)
	best := ""
	bestPos := len(orig) + 1
	for _, kw := range kws {
		if idx := strings.Index(low, strings.ToLower(kw)); idx >= 0 && idx < bestPos {
			bestPos = idx
			best = kw
		}
	}
	if best == "" {
		return ""
	}
	return orig[bestPos : bestPos+len(best)]
}

func cleanTargetArg(s string) string {
	s = strings.TrimSpace(s)
	for _, tok := range noiseTokens {
		s = strings.ReplaceAll(s, tok, "")
	}
	s = strings.Trim(s, " ，,。.!！?？:：;；\"'“”")
	return strings.TrimSpace(s)
}
