package handler

import (
	"context"
	"strings"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/zy84338719/ikuai-tools-service/internal/ikuai"
	"github.com/zy84338719/ikuai-tools-service/internal/pkg/resp"
)

// ── Packet Capture (/capturePackets — tcpdump) ───────────────────────────────

func ListPacketCaptures(ctx context.Context, c *app.RequestContext) {
	if isDryRun(c) {
		writeDryRunAction(ctx, c, "tcpdump", "show", map[string]any{"TYPE": "data,total"})
		return
	}
	runRouterAction(c, func(m *ikuai.Manager) (map[string]any, error) { return m.Tools().ListCaptures(ctx) })
}

func ListPacketCaptureInterfaces(ctx context.Context, c *app.RequestContext) {
	runRouterAction(c, func(m *ikuai.Manager) (map[string]any, error) { return m.Tools().ListCaptureInterfaces(ctx) })
}

func GetPacketCaptureDetail(ctx context.Context, c *app.RequestContext) {
	id := strings.TrimSpace(string(c.Param("id")))
	runRouterAction(c, func(m *ikuai.Manager) (map[string]any, error) { return m.Tools().GetCaptureDetail(ctx, id) })
}

func PacketCaptureAction(ctx context.Context, c *app.RequestContext) {
	id := strings.TrimSpace(string(c.Param("id")))
	act := strings.ToLower(strings.TrimSpace(string(c.Param("action"))))
	if isDryRun(c) {
		writeDryRunAction(ctx, c, "tcpdump", act, map[string]any{"id": id})
		return
	}
	runRouterAction(c, func(m *ikuai.Manager) (map[string]any, error) { return m.Tools().CaptureAction(ctx, id, act) })
}

// ── Multicast / IPTV / UDPXY (/multicastManagement*) ─────────────────────────

func GetMulticastConfig(ctx context.Context, c *app.RequestContext) {
	runRouterAction(c, func(m *ikuai.Manager) (map[string]any, error) { return m.Tools().GetMulticastConfig(ctx) })
}

func SaveIGMPProxy(ctx context.Context, c *app.RequestContext) {
	var req map[string]any
	if err := c.BindAndValidate(&req); err != nil {
		resp.BadRequest(c, err.Error())
		return
	}
	if isDryRun(c) {
		writeDryRunAction(ctx, c, "igmp_proxy", "save", req)
		return
	}
	runRouterAction(c, func(m *ikuai.Manager) (map[string]any, error) { return m.Tools().SaveIGMPProxy(ctx, req) })
}

func SaveIPTV(ctx context.Context, c *app.RequestContext) {
	var req map[string]any
	if err := c.BindAndValidate(&req); err != nil {
		resp.BadRequest(c, err.Error())
		return
	}
	if isDryRun(c) {
		writeDryRunAction(ctx, c, "iptv", "save", req)
		return
	}
	runRouterAction(c, func(m *ikuai.Manager) (map[string]any, error) { return m.Tools().SaveIPTV(ctx, req) })
}

func UDPXYAction(ctx context.Context, c *app.RequestContext) {
	id := strings.TrimSpace(string(c.Param("id")))
	act := strings.ToLower(strings.TrimSpace(string(c.Param("action"))))
	if isDryRun(c) {
		writeDryRunAction(ctx, c, "udp_proxy", act, map[string]any{"id": id})
		return
	}
	runRouterAction(c, func(m *ikuai.Manager) (map[string]any, error) { return m.Tools().UDPXYAction(ctx, id, act) })
}

// ── Network Diagnostics (Ping, Traceroute, speedtest, iperf) ─────────────────

func GetDiagnosticInterfaces(ctx context.Context, c *app.RequestContext) {
	runRouterAction(c, func(m *ikuai.Manager) (map[string]any, error) { return m.Tools().ListDiagnosticInterfaces(ctx) })
}

func StartPingTest(ctx context.Context, c *app.RequestContext) {
	var req map[string]any
	if err := c.BindAndValidate(&req); err != nil {
		resp.BadRequest(c, err.Error())
		return
	}
	if isDryRun(c) {
		writeDryRunAction(ctx, c, "Ping", "start", req)
		return
	}
	runRouterAction(c, func(m *ikuai.Manager) (map[string]any, error) { return m.Tools().StartPing(ctx, req) })
}

func StopPingTest(ctx context.Context, c *app.RequestContext) {
	if isDryRun(c) {
		writeDryRunAction(ctx, c, "Ping", "stop", map[string]any{})
		return
	}
	runRouterAction(c, func(m *ikuai.Manager) (map[string]any, error) { return m.Tools().StopPing(ctx) })
}

func GetPingTestStatus(ctx context.Context, c *app.RequestContext) {
	runRouterAction(c, func(m *ikuai.Manager) (map[string]any, error) { return m.Tools().GetPingStatus(ctx) })
}

func StartTracerouteTest(ctx context.Context, c *app.RequestContext) {
	var req map[string]any
	if err := c.BindAndValidate(&req); err != nil {
		resp.BadRequest(c, err.Error())
		return
	}
	if isDryRun(c) {
		writeDryRunAction(ctx, c, "Traceroute", "start", req)
		return
	}
	runRouterAction(c, func(m *ikuai.Manager) (map[string]any, error) { return m.Tools().StartTraceroute(ctx, req) })
}

func StopTracerouteTest(ctx context.Context, c *app.RequestContext) {
	if isDryRun(c) {
		writeDryRunAction(ctx, c, "Traceroute", "stop", map[string]any{})
		return
	}
	runRouterAction(c, func(m *ikuai.Manager) (map[string]any, error) { return m.Tools().StopTraceroute(ctx) })
}

func GetTracerouteTestStatus(ctx context.Context, c *app.RequestContext) {
	runRouterAction(c, func(m *ikuai.Manager) (map[string]any, error) { return m.Tools().GetTracerouteStatus(ctx) })
}

func GetSpeedtestInfo(ctx context.Context, c *app.RequestContext) {
	runRouterAction(c, func(m *ikuai.Manager) (map[string]any, error) { return m.Tools().GetSpeedtestInfo(ctx) })
}

func StartRouterSpeedtest(ctx context.Context, c *app.RequestContext) {
	var req struct {
		Interfaces []string `json:"interfaces"`
	}
	_ = c.BindAndValidate(&req)
	if isDryRun(c) {
		writeDryRunAction(ctx, c, "speedtest", "start", req)
		return
	}
	runRouterAction(c, func(m *ikuai.Manager) (map[string]any, error) { return m.Tools().StartSpeedtest(ctx, req.Interfaces) })
}

func StopRouterSpeedtest(ctx context.Context, c *app.RequestContext) {
	if isDryRun(c) {
		writeDryRunAction(ctx, c, "speedtest", "stop", map[string]any{})
		return
	}
	runRouterAction(c, func(m *ikuai.Manager) (map[string]any, error) { return m.Tools().StopSpeedtest(ctx) })
}

func GetIperfInfo(ctx context.Context, c *app.RequestContext) {
	runRouterAction(c, func(m *ikuai.Manager) (map[string]any, error) { return m.Tools().GetIperfInfo(ctx) })
}

func SaveIperfServer(ctx context.Context, c *app.RequestContext) {
	var req map[string]any
	if err := c.BindAndValidate(&req); err != nil {
		resp.BadRequest(c, err.Error())
		return
	}
	if isDryRun(c) {
		writeDryRunAction(ctx, c, "iperf", "save", req)
		return
	}
	runRouterAction(c, func(m *ikuai.Manager) (map[string]any, error) { return m.Tools().SaveIperfServer(ctx, req) })
}

func StartIperfTest(ctx context.Context, c *app.RequestContext) {
	var req map[string]any
	if err := c.BindAndValidate(&req); err != nil {
		resp.BadRequest(c, err.Error())
		return
	}
	if isDryRun(c) {
		writeDryRunAction(ctx, c, "iperf", "start", req)
		return
	}
	runRouterAction(c, func(m *ikuai.Manager) (map[string]any, error) { return m.Tools().StartIperf(ctx, req) })
}

func StopIperfTest(ctx context.Context, c *app.RequestContext) {
	if isDryRun(c) {
		writeDryRunAction(ctx, c, "iperf", "stop", map[string]any{})
		return
	}
	runRouterAction(c, func(m *ikuai.Manager) (map[string]any, error) { return m.Tools().StopIperf(ctx) })
}
