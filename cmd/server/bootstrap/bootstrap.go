package bootstrap

import (
	"context"
	"crypto/tls"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/app/server"
	"github.com/cloudwego/hertz/pkg/common/hlog"
	"github.com/cloudwego/kitex/pkg/klog"
	kserver "github.com/cloudwego/kitex/server"
	"github.com/oekit/bootstrap"
	"github.com/oekit/bootstrap/healthz"
	nacosboot "github.com/oekit/bootstrap/nacos"
	"github.com/oekit/concurrency/async"
	hz "github.com/oekit/hertz"
	ekitkitex "github.com/oekit/kitex"
	"github.com/oekit/logx/kitexlog"
	mw "github.com/oekit/middleware"
	pkgerrors "github.com/oekit/pkg/errors"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promhttp"
	"github.com/zy84338719/ikuai-agent/agentrpc/kitex_gen/agent/agentgatewayservice"
	"github.com/zy84338719/ikuai-tools-service/internal/agenthub"
	routersvc "github.com/zy84338719/ikuai-tools-service/internal/app/router"
	"github.com/zy84338719/ikuai-tools-service/internal/conf"
	"github.com/zy84338719/ikuai-tools-service/internal/ikuai"
	"github.com/zy84338719/ikuai-tools-service/internal/job"
	"github.com/zy84338719/ikuai-tools-service/internal/pkg/crypto"
	"github.com/zy84338719/ikuai-tools-service/internal/pkg/logger"
	"github.com/zy84338719/ikuai-tools-service/internal/pkg/resp"
	"github.com/zy84338719/ikuai-tools-service/internal/repo/db"
	"github.com/zy84338719/ikuai-tools-service/internal/repo/db/model"
	"github.com/zy84338719/ikuai-tools-service/internal/repo/redis"
	apihandler "github.com/zy84338719/ikuai-tools-service/internal/transport/http/handler"
	"github.com/zy84338719/ikuai-tools-service/internal/transport/http/middleware"
	exportermetrics "github.com/zy84338719/ikuai_exporter/metrics"
)

// Run boots HTTP (Hertz) + AgentGateway (Kitex bidi-stream) + Prometheus + Jobs
// inside the oekit/bootstrap lifecycle with readiness gates and graceful shutdown.
func Run(configPath string) error {
	if err := initConfig(configPath); err != nil {
		return fmt.Errorf("init config failed: %w", err)
	}
	cfg := conf.GlobalConfig

	if err := initLogger(cfg); err != nil {
		return fmt.Errorf("init logger failed: %w", err)
	}
	if err := crypto.Init(cfg.Crypto.MasterKey, cfg.Crypto.MasterKeyFile); err != nil {
		return fmt.Errorf("init crypto failed: %w", err)
	}
	if err := initDatabase(cfg); err != nil {
		return fmt.Errorf("init database failed: %w", err)
	}
	if cfg.Redis.Enabled {
		if err := redis.Init(&cfg.Redis); err != nil {
			logger.Warn("redis unreachable; continuing without cache", "err", err)
		}
	}

	if err := ikuai.Init(&cfg.IKuai); err != nil {
		logger.Warn("default router init skipped", "err", err)
	}
	loadRoutersFromDB()

	// Wire CloudWeGo Kitex AgentHub bidirectional streaming gateway.
	hub := agenthub.New(
		cfg.AgentGateway.DefaultReportInterval,
		cfg.AgentGateway.ViewerReportInterval,
		cfg.AgentGateway.RPCTimeoutSec,
	)
	apihandler.SetAgentHub(hub)
	apihandler.InitWOLManager()
	if err := apihandler.InitAgentEngine(agentRuntimeDir(cfg)); err != nil {
		logger.Warn("init AgentEngine failed; falling back to ephemeral agent runtime", "err", err)
	}

	h := initServer(cfg)

	var (
		err      error
		agentSvr kserver.Server
	)
	if cfg.AgentGateway.Enabled {
		agentSvr, err = initAgentGatewayServer(cfg, hub)
		if err != nil {
			return err
		}
	}

	var metricsSrv *http.Server
	if cfg.Metrics.Enabled {
		registry := initMetrics(cfg)
		metricsSrv = startMetricsServer(cfg, registry)
	}

	job.TimedBlockExpirer = apihandler.ExpireTimedClientBlocks
	if err := job.Start(cfg); err != nil {
		logger.Warn("start job scheduler failed", "err", err)
	}

	bootOpts := []bootstrap.BootstrapperOption{
		bootstrap.WithServiceName(cfg.App.Name),
		bootstrap.WithShutdownTimeout(15 * time.Second),
		bootstrap.WithShutdownHook("ikuai-cleanup", func(ctx context.Context) error {
			healthz.MarkClosed()
			apihandler.StopWOLManager()
			_ = apihandler.CloseAgentEngine()
			job.Stop()
			logger.Sync()
			if metricsSrv != nil {
				sctx, cancel := context.WithTimeout(ctx, 3*time.Second)
				defer cancel()
				_ = metricsSrv.Shutdown(sctx)
			}
			Cleanup()
			return nil
		}),
	}
	bootOpts = append(bootOpts, nacosBootOptions(cfg)...)
	registerNacosHealthCheck()
	b, err := bootstrap.New(bootOpts...)
	if err != nil {
		return err
	}

	return b.Run(func(app *bootstrap.App) error {
		hz.RunServer(app, cfg.App.Name, h,
			hz.WithOnReady(func(ctx context.Context) {
				app.Ready()
				logger.Info("ikuai-tools-service ready",
					"http_addr", fmt.Sprintf("%s:%d", cfg.Server.Host, cfg.Server.Port),
					"agent_gateway_enabled", cfg.AgentGateway.Enabled,
					"agent_gateway_port", cfg.AgentGateway.Port,
				)
			}),
		)
		if agentSvr != nil {
			ekitkitex.RunServer(app, cfg.AgentGateway.ServiceName, agentSvr,
				ekitkitex.WithReadyAddr(fmt.Sprintf("%s:%d", cfg.AgentGateway.Host, cfg.AgentGateway.Port)),
			)
		}
		if err := conf.WatchNacos(app.Context(), onConfigApplied); err != nil {
			logger.Warn("nacos config hot-reload watch failed", "err", err)
		}
		<-app.Context().Done()
		return nil
	})
}

// nnsComponents tracks the NNS registration components for the /health check.
var nnsComponents []*nacosboot.NNSComponent

// nacosBootOptions returns bootstrap/nacos NNS components that register this
// process in Nacos once app.Ready() fires (after the servers are accepting
// connections): the HTTP API under app.name and the Kitex AgentGateway under
// agent_gateway.service_name. Empty when nacos.addr is not configured.
// Components are constructed (not via nacos.WithNNS) so their registration
// state can be surfaced through the nacos healthz check.
func nacosBootOptions(cfg *conf.Config) []bootstrap.BootstrapperOption {
	if !cfg.NacosEnabled() {
		return nil
	}
	mk := func(c *nacosboot.NNSComponent) bootstrap.BootstrapperOption {
		nnsComponents = append(nnsComponents, c)
		return func(b *bootstrap.Bootstrapper) { b.AddComponent(c) }
	}
	opts := []bootstrap.BootstrapperOption{
		mk(&nacosboot.NNSComponent{
			NacosCfg: cfg.NacosHTTPBootstrap(),
			Port:     cfg.Server.Port,
		}),
	}
	if cfg.AgentGateway.Enabled {
		opts = append(opts, mk(&nacosboot.NNSComponent{
			NacosCfg: cfg.NacosGatewayBootstrap(),
			Port:     cfg.AgentGateway.Port,
		}))
	}
	return opts
}

// registerNacosHealthCheck surfaces Nacos registration state through /health:
// failed/abandoned registration reports as degraded (HTTP 200 + visible
// warning, no readiness-probe flap) since the registry is a soft dependency.
func registerNacosHealthCheck() {
	healthz.RegisterCheck("nacos", func(_ context.Context) error {
		for _, c := range nnsComponents {
			st := c.RegistrationState()
			if st == nil {
				continue
			}
			switch st.Phase {
			case nacosboot.PhaseFailed, nacosboot.PhaseAbandoned:
				return healthz.Degraded(fmt.Errorf("nacos registration %s for %s: %v", st.Phase, st.Service, st.Err))
			}
		}
		return nil
	})
}

// onConfigApplied applies side effects of a validated config hot-reload.
func onConfigApplied(old, new *conf.Config) {
	if old == nil || old.Log.Level != new.Log.Level {
		logger.ApplyLevel(new.Log.Level)
		logger.Info("log level applied from config hot-reload", "level", new.Log.Level)
	}
}

func initConfig(configPath string) error {
	if configPath == "" {
		configPath = os.Getenv("CONFIG_PATH")
	}
	if configPath != "" {
		if _, err := os.Stat(configPath); err == nil {
			return conf.Init(configPath)
		}
	}
	// No config file found: start cleanly with SQLite + env overrides.
	if err := conf.Init(""); err != nil {
		return err
	}
	conf.GlobalConfig.Database.Driver = "sqlite"
	if envDB := os.Getenv("IKUAI_DB_NAME"); envDB != "" {
		conf.GlobalConfig.Database.DBName = envDB
	}
	return nil
}

func initLogger(cfg *conf.Config) error {
	return logger.Init(cfg)
}

func initDatabase(cfg *conf.Config) error {
	return db.Init(&cfg.Database)
}

func loadRoutersFromDB() {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	svc := routersvc.NewService()
	rs, err := svc.AllForManager(ctx)
	if err != nil {
		logger.Warn("load routers from DB failed", "err", err)
		return
	}
	specs := make([]ikuai.RouterSpec, 0, len(rs))
	for _, r := range rs {
		if r.Name == "default" && conf.GlobalConfig.IKuai.Token != "" {
			continue
		}
		specs = append(specs, ikuai.RouterSpec{
			Name:     r.Name,
			Mode:     r.Mode,
			AgentID:  r.AgentID,
			BaseURL:  r.BaseURL,
			Token:    r.Token,
			Username: r.Username,
			Password: r.Password,
			Insecure: r.Insecure,
			Timeout:  r.Timeout,
		})
	}
	ikuai.GetRegistry().LoadAll(specs)
}

func initAgentGatewayServer(cfg *conf.Config, hub *agenthub.Hub) (kserver.Server, error) {
	ekitkitex.SetDefaultPanicHandler()
	klog.SetLogger(kitexlog.NewLogger(logger.L()))
	addr := fmt.Sprintf("%s:%d", cfg.AgentGateway.Host, cfg.AgentGateway.Port)
	opts := []kserver.Option{
		kserver.WithServiceAddr(tcpNetAddr(addr)),
	}
	if !cfg.AgentGateway.Insecure && cfg.AgentGateway.TLSCert != "" && cfg.AgentGateway.TLSKey != "" {
		cert, err := tls.LoadX509KeyPair(cfg.AgentGateway.TLSCert, cfg.AgentGateway.TLSKey)
		if err != nil {
			return nil, fmt.Errorf("load agent gateway tls keypair: %w", err)
		}
		tlsCfg := &tls.Config{
			MinVersion:   tls.VersionTLS12,
			NextProtos:   []string{"h2"},
			Certificates: []tls.Certificate{cert},
		}
		ln, err := tls.Listen("tcp", addr, tlsCfg)
		if err != nil {
			return nil, fmt.Errorf("listen agent gateway tls on %s: %w", addr, err)
		}
		opts = append(opts, kserver.WithListener(ln))
	}
	return agentgatewayservice.NewServer(hub, opts...), nil
}

func initServer(cfg *conf.Config) *server.Hertz {
	addr := fmt.Sprintf("%s:%d", cfg.Server.Host, cfg.Server.Port)
	hlog.SetLogger(hz.NewLogger(logger.L()))
	h := server.New(
		server.WithHostPorts(addr),
		server.WithMaxRequestBodySize(16*1024*1024),
	)

	// Register real dependency health checks into oekit/bootstrap/healthz.
	healthz.RegisterCheck("database", func(ctx context.Context) error {
		gdb := db.GetDB()
		if gdb == nil {
			return pkgerrors.New("database not initialized")
		}
		sqlDB, err := gdb.DB()
		if err != nil {
			return err
		}
		return sqlDB.PingContext(ctx)
	})
	if cfg.Redis.Enabled {
		healthz.RegisterCheck("redis", func(ctx context.Context) error {
			if err := redis.Ping(ctx); err != nil {
				return healthz.Degraded(err)
			}
			return nil
		})
	}

	// Map our 1001..1008 biz codes for oekit/middleware error bridging.
	mw.SetStatusMapper(func(bizCode int) int {
		switch bizCode {
		case 0:
			return 200
		case 1001:
			return 400
		case 1002:
			return 401
		case 1003:
			return 403
		case 1004:
			return 404
		case 1005:
			return 409
		case 1007:
			return 503
		case 1008:
			return 429
		default:
			return 500
		}
	})

	// oekit/middleware production stack: Recovery + TraceID + CPU Shedding + Redacted AccessLog.
	h.Use(mw.DefaultMiddleware(mw.StackConfig{
		DisableResponseWrap: true,
		SkipPaths:           []string{"/health", "/ready", "/live", "/metrics", "/assets"},
	})...)
	h.Use(mw.SheddingMiddleware(mw.WithShedderCPUThreshold(95)))
	h.Use(mw.AccessLogMiddleware(
		mw.WithAccessLogLogger(logger.L()),
		mw.WithAccessLogRedactPathPrefixes("/api/v1/routers", "/api/v1/settings"),
		mw.WithAccessLogSkipPaths("/health", "/ready", "/live", "/metrics", "/assets"),
	))
	h.Use(middleware.Logger())
	h.Use(middleware.SecurityHeaders())
	h.Use(middleware.CORS(cfg.Server.CORSOrigins))
	h.Use(middleware.Auth(func() string { return conf.Current().Auth.APIKey }))
	h.Use(middleware.Audit())

	// Real oekit/bootstrap/healthz probes. Handle returns (status, JSON body);
	// surface the body so check details (database/redis/nacos) are observable.
	h.GET("/health", func(ctx context.Context, c *app.RequestContext) {
		status, body := healthz.Handle(ctx)
		writeHealthzBody(c, status, body, "ok")
	})
	h.GET("/live", func(_ context.Context, c *app.RequestContext) {
		resp.Success(c, map[string]any{"status": "live"})
	})
	h.GET("/ready", func(ctx context.Context, c *app.RequestContext) {
		status, body := healthz.Handle(ctx)
		writeHealthzBody(c, status, body, "ready")
	})
	h.GET("/ping", func(_ context.Context, c *app.RequestContext) {
		resp.Success(c, map[string]any{"pong": true})
	})
	h.GET("/version", func(_ context.Context, c *app.RequestContext) {
		appCfg := conf.Current().App
		resp.Success(c, map[string]any{"name": appCfg.Name, "version": appCfg.Version})
	})

	registerAuthRoutes(h)
	registerAllRoutes(h)
	registerStaticFrontend(h, cfg)

	return h
}

func registerAuthRoutes(h *server.Hertz) {
	h.GET("/api/v1/auth/status", func(_ context.Context, c *app.RequestContext) {
		cur := conf.Current()
		resp.Success(c, map[string]any{
			"auth_enabled": cur.Auth.APIKey != "",
			"mode":         cur.Server.Mode,
			"version":      cur.App.Version,
		})
	})
	h.POST("/api/v1/auth/login", func(_ context.Context, c *app.RequestContext) {
		var req struct {
			APIKey string `json:"api_key"`
		}
		apiKey := conf.Current().Auth.APIKey
		if apiKey == "" {
			resp.Success(c, map[string]any{"token": "", "auth_enabled": false})
			return
		}
		if err := c.BindAndValidate(&req); err != nil {
			resp.BadRequest(c, err.Error())
			return
		}
		if req.APIKey != apiKey {
			resp.Unauthorized(c, "invalid API key")
			return
		}
		c.SetCookie("ikuai_token", req.APIKey, 86400*7, "/", "", 0, true, true)
		resp.Success(c, map[string]any{"token": req.APIKey, "auth_enabled": true})
	})
	h.POST("/api/v1/auth/logout", func(_ context.Context, c *app.RequestContext) {
		c.SetCookie("ikuai_token", "", -1, "/", "", 0, true, true)
		resp.Success(c, map[string]any{"ok": true})
	})
}

func registerAllRoutes(h *server.Hertz) {
	// ── Router instances ──
	routers := h.Group("/api/v1/routers")
	routers.GET("", apihandler.ListRouters)
	routers.GET("/health", apihandler.RouterHealthBatch)
	routers.GET("/:name", apihandler.GetRouter)
	routers.POST("", apihandler.CreateRouter)
	routers.POST("/:name/test", apihandler.TestRouter)
	routers.PUT("/:name", apihandler.UpdateRouter)
	routers.DELETE("/:name", apihandler.DeleteRouter)

	// ── Cross-network ikuai-agent management ──
	agents := h.Group("/api/v1/agents")
	agents.GET("", apihandler.ListAgents)
	agents.POST("/enrollment-tokens", apihandler.CreateEnrollmentToken)
	agents.GET("/enrollment-tokens", apihandler.ListEnrollmentTokens)
	agents.PATCH("/:id", apihandler.UpdateAgent)
	agents.DELETE("/:id", apihandler.DeleteAgent)

	// ── AI Assistant & LLM settings ──
	llm := h.Group("/api/v1/settings/llm")
	llm.GET("", apihandler.GetLLMConfig)
	llm.PUT("", apihandler.UpdateLLMConfig)
	llm.POST("/models", apihandler.FetchLLMModels)

	chat := h.Group("/api/v1/agent")
	chat.GET("/chats", apihandler.ListChatSessions)
	chat.GET("/chats/:id", apihandler.GetChatMessages)
	chat.POST("/chat", apihandler.ChatStream)
	chat.GET("/actions", apihandler.ListAgentActions)
	chat.POST("/actions/:id/confirm", apihandler.ConfirmAgentAction)
	chat.GET("/invocations", apihandler.ListAgentInvocations)
	chat.GET("/workflows", apihandler.ListAgentWorkflows)
	chat.POST("/workflows/:id/run", apihandler.RunAgentWorkflow)
	chat.GET("/traces", apihandler.GetAgentTrace)
	chat.POST("/sessions/:id/steer", apihandler.SteerAgentSession)

	// ── Model Context Protocol (MCP) Streamable HTTP Server ──
	mcpHandler := apihandler.MCPServerHandler()
	h.GET("/api/v1/mcp", mcpHandler)
	h.POST("/api/v1/mcp", mcpHandler)
	h.DELETE("/api/v1/mcp", mcpHandler)
	h.HEAD("/api/v1/mcp", mcpHandler)
	mcpMeta := h.Group("/api/v1/mcp")
	mcpMeta.GET("/info", apihandler.GetMCPInfo)
	mcpMeta.POST("/selfcheck", apihandler.RunMCPSelfCheck)

	// ── Portal branding & announcements ──
	portal := h.Group("/api/v1/portal")
	portal.GET("/site", apihandler.GetPortalSite)
	portal.PUT("/site", apihandler.UpdatePortalSite)
	portal.GET("/announcements", apihandler.ListAnnouncements)
	portal.POST("/announcements", apihandler.CreateAnnouncement)
	portal.PUT("/announcements/:id", apihandler.UpdateAnnouncement)
	portal.DELETE("/announcements/:id", apihandler.DeleteAnnouncement)
	portal.GET("/quotas", apihandler.ListPortQuotas)
	portal.PUT("/quotas", apihandler.UpsertPortQuota)

	// ── Remote Wake-on-LAN (WeCom Smart Bot + XiaoAi Bemfa + Router/UDP) ──
	wol := h.Group("/api/v1/wol")
	wol.GET("/devices", apihandler.ListWOLDevices)
	wol.POST("/devices", apihandler.CreateWOLDevice)
	wol.PUT("/devices/:id", apihandler.UpdateWOLDevice)
	wol.DELETE("/devices/:id", apihandler.DeleteWOLDevice)
	wol.POST("/wake", apihandler.WakeWOL)
	wol.GET("/settings", apihandler.GetWOLSettings)
	wol.PUT("/settings", apihandler.UpdateWOLSettings)
	wol.POST("/bemfa/test", apihandler.TestBemfaWake)
	wol.GET("/status", apihandler.GetWOLStatus)
	wol.GET("/logs", apihandler.ListWOLLogs)

	// ── Per-router scoped routes ──
	v1 := h.Group("/api/v1/ikuai/:router_id")

	// Real-time SSE telemetry stream (especially for cross-network agents)
	v1.GET("/stream", apihandler.StreamRouterTelemetry)
	v1.GET("/telemetry", apihandler.ListAgentTelemetry)

	// Health score, homepage aggregation, toolbox, hardware, events, timed blocks
	tools := v1.Group("/tools")
	tools.GET("/health-score", apihandler.GetHealthScore)
	tools.POST("/health-score/run", apihandler.RunHealthCheck)
	tools.GET("/homepage", apihandler.GetHomepage)
	tools.GET("/hardware", apihandler.GetHardwareInfo)
	tools.GET("/events", apihandler.GetToolsEvents)
	tools.GET("/speedtest", apihandler.GetSpeedtest)
	tools.POST("/speedtest", apihandler.StartSpeedtest)
	tools.POST("/wol", apihandler.WakeOnLAN)
	tools.POST("/wan/reconnect", apihandler.ReconnectWAN)
	tools.GET("/switches", apihandler.GetToolSwitches)
	tools.PUT("/switches", apihandler.UpdateToolSwitch)
	v1.POST("/clients/block", apihandler.BlockClientTimed)
	v1.POST("/clients/unblock", apihandler.UnblockClientTimed)
	v1.GET("/clients/blocks", apihandler.ListTimedBlocks)

	// Overview, 1h resources, read-only wall
	v1.GET("/overview", apihandler.GetOverview)
	v1.GET("/monitor/resources", apihandler.GetMonitorResources)
	v1.GET("/wall", apihandler.GetWall)

	// Universal transparent v4 gateway (works on BOTH Direct and Agent routers!)
	v1.GET("/v4/*path", apihandler.ProxyV4Read)
	v1.POST("/v4/*path", apihandler.ProxyV4Write)
	v1.PUT("/v4/*path", apihandler.ProxyV4Write)
	v1.PATCH("/v4/*path", apihandler.ProxyV4Write)
	v1.DELETE("/v4/*path", apihandler.ProxyV4Write)

	// System & Physical Interfaces
	v1.GET("/interfaces/physical", apihandler.ListPhysicalInterfaces)
	sys := v1.Group("/system")
	sys.GET("/status", apihandler.GetSystemStatus)
	sys.GET("/interfaces", apihandler.GetInterfaces)
	sys.GET("/devices", apihandler.GetLanDevices)
	sys.GET("/basic-config", apihandler.GetSystemBasicConfig)
	sys.PUT("/basic-config", apihandler.UpdateSystemBasicConfig)
	sys.GET("/alg", apihandler.GetSystemALG)
	sys.PUT("/alg", apihandler.UpdateSystemALG)
	sys.GET("/kernel-params", apihandler.GetSystemKernelParams)
	sys.PUT("/kernel-params", apihandler.UpdateSystemKernelParams)
	sys.GET("/backup-auto", apihandler.GetBackupAuto)
	sys.PUT("/backup-auto", apihandler.UpdateBackupAuto)

	adv := v1.Group("/advanced-service")
	adv.GET("/ftp-config", apihandler.GetAdvancedServiceFTP)
	adv.PUT("/ftp-config", apihandler.UpdateAdvancedServiceFTP)
	adv.GET("/samba-config", apihandler.GetAdvancedServiceSamba)
	adv.PUT("/samba-config", apihandler.UpdateAdvancedServiceSamba)
	adv.GET("/snmpd-config", apihandler.GetAdvancedServiceSNMP)
	adv.PUT("/snmpd-config", apihandler.UpdateAdvancedServiceSNMP)

	// Clients full set
	cl := v1.Group("/clients")
	cl.GET("/ipv4-online", apihandler.ListClientsIPv4Online)
	cl.GET("/ipv4-offline", apihandler.ListClientsIPv4Offline)
	cl.GET("/ipv6-online", apihandler.ListClientsIPv6Online)
	cl.GET("/ipv6-offline", apihandler.ListClientsIPv6Offline)
	cl.GET("/top", apihandler.ListClientsTop)
	cl.GET("/auth-online", apihandler.ListAuthOnline)
	cl.POST("/kick", apihandler.KickClient)
	cl.POST("/convert-static", apihandler.ConvertClientStaticDHCP)

	// Firewall / Security
	fw := v1.Group("/firewall")
	fw.GET("/custom-isp", apihandler.ListCustomISP)
	fw.POST("/custom-isp", apihandler.AddCustomISP)
	fw.DELETE("/custom-isp/:ids", apihandler.DeleteCustomISP)
	fw.GET("/stream-domain", apihandler.ListStreamDomain)
	fw.POST("/stream-domain", apihandler.AddStreamDomain)
	fw.DELETE("/stream-domain/:ids", apihandler.DeleteStreamDomain)
	fw.GET("/acl", apihandler.ListACL)
	fw.POST("/acl", apihandler.AddACL)
	fw.PUT("/acl", apihandler.EditACL)
	fw.DELETE("/acl/:id", apihandler.DeleteACL)
	fw.GET("/dnat", apihandler.ListDNAT)
	fw.POST("/dnat", apihandler.AddDNAT)
	fw.PUT("/dnat", apihandler.EditDNAT)
	fw.DELETE("/dnat/:id", apihandler.DeleteDNAT)

	fw.GET("/stream-ipport", apihandler.ListStreamIPPort)
	fw.POST("/stream-ipport", apihandler.AddStreamIPPort)
	fw.PUT("/stream-ipport", apihandler.EditStreamIPPort)
	fw.DELETE("/stream-ipport/:ids", apihandler.DeleteStreamIPPort)
	fw.GET("/conn-limit", apihandler.ListConnLimit)
	fw.POST("/conn-limit", apihandler.AddConnLimit)
	fw.PUT("/conn-limit", apihandler.EditConnLimit)
	fw.DELETE("/conn-limit/:id", apihandler.DeleteConnLimit)
	fw.GET("/mac-rules", apihandler.ListMacRules)
	fw.POST("/mac-rules", apihandler.AddMacRules)
	fw.PUT("/mac-rules", apihandler.EditMacRules)
	fw.DELETE("/mac-rules/:id", apihandler.DeleteMacRules)

	// Managed DNAT + port conflict detection + quota ledger reconciliation
	pm := v1.Group("/port-mappings")
	pm.GET("", apihandler.GetPortMappingsManaged)
	pm.POST("", apihandler.CreatePortMappingManaged)
	pm.PUT("/:id", apihandler.UpdatePortMappingManaged)
	pm.PATCH("/:id", apihandler.TogglePortMappingManaged)
	pm.DELETE("/:id", apihandler.DeletePortMappingManaged)
	pm.POST("/reconcile", apihandler.ReconcilePortMappingLedger)

	// Native iKuai 4.0 Docker management (docker / docker_server / container / image / network / compose)
	dkr := v1.Group("/docker")
	dkr.GET("/status", apihandler.GetDockerPluginStatus)
	dkr.POST("/install", apihandler.InstallDockerPlugin)
	dkr.GET("/overview", apihandler.GetDockerOverview)
	dkr.GET("/server", apihandler.GetDockerServerSettings)
	dkr.PUT("/server", apihandler.SaveDockerServerSettings)
	dkr.POST("/server/power", apihandler.DockerServerPower)
	dkr.GET("/form-meta", apihandler.GetDockerFormMeta)
	dkr.GET("/containers", apihandler.ListDockerContainers)
	dkr.POST("/containers", apihandler.CreateDockerContainer)
	dkr.GET("/containers/:id", apihandler.InspectDockerContainer)
	dkr.PUT("/containers/:id", apihandler.UpdateDockerContainer)
	dkr.GET("/containers/:id/logs", apihandler.GetDockerContainerLogs)
	dkr.POST("/containers/:id/:action", apihandler.DockerContainerAction)
	dkr.GET("/images", apihandler.ListDockerImages)
	dkr.GET("/images/search", apihandler.SearchDockerImages)
	dkr.GET("/images/tags", apihandler.ListDockerImageTags)
	dkr.POST("/images/pull", apihandler.PullDockerImage)
	dkr.POST("/images/delete", apihandler.DeleteDockerImage)
	dkr.POST("/check-updates", apihandler.CheckDockerUpdates)
	dkr.GET("/networks", apihandler.ListDockerNetworks)
	dkr.POST("/networks", apihandler.CreateDockerNetwork)
	dkr.DELETE("/networks/:id", apihandler.DeleteDockerNetwork)
	dkr.GET("/compose", apihandler.ListDockerCompose)
	dkr.GET("/compose/disks", apihandler.GetDockerComposeDisks)
	dkr.POST("/compose", apihandler.CreateDockerCompose)
	dkr.GET("/compose/:id", apihandler.GetDockerComposeDetails)
	dkr.GET("/compose/:id/logs", apihandler.GetDockerComposeLogs)
	dkr.POST("/compose/:id/:action", apihandler.DockerComposeAction)

	// Native iKuai 4.0 Virtual Machine (QEMU / KVM) management
	vm := v1.Group("/vm")
	vm.GET("", apihandler.ListVirtualMachines)
	vm.POST("", apihandler.CreateVirtualMachine)
	vm.GET("/resources", apihandler.GetVirtualMachineResources)
	vm.GET("/check-env", apihandler.CheckVirtualMachineEnv)
	vm.PUT("/:id", apihandler.UpdateVirtualMachine)
	vm.DELETE("/:id", apihandler.DeleteVirtualMachine)
	vm.POST("/:id/:action", apihandler.VirtualMachineAction)
	vm.GET("/:id/snapshots", apihandler.ListVirtualMachineSnapshots)
	vm.POST("/:id/snapshots", apihandler.VirtualMachineSnapshotAction)
	vm.GET("/:id/logs", apihandler.GetVirtualMachineLogs)
	vm.GET("/:id/console", apihandler.GetVirtualMachineConsoleInfo)

	// Native iKuai 4.0 Disk & Partition management (disk_mgmt)
	disk := v1.Group("/disks")
	disk.GET("", apihandler.ListDisks)
	disk.POST("/partition", apihandler.PartitionDisk)
	disk.POST("/format", apihandler.FormatDiskPartition)
	disk.POST("/bind", apihandler.BindDiskPartition)

	// API Token management (/loginManagementApiToken & /apiTokenAdd)
	tok := v1.Group("/api-tokens")
	tok.GET("", apihandler.ListAPITokens)
	tok.GET("/status", apihandler.GetAPITokenStatus)
	tok.POST("", apihandler.CreateAPIToken)
	tok.POST("/delete", apihandler.DeleteAPITokens)

	// File Management (/diskManagementFileManagement) & RAID (/diskManagementRaidManagement)
	files := v1.Group("/files")
	files.GET("", apihandler.ListManagedFiles)
	files.POST("/mkdir", apihandler.CreateManagedDir)
	files.POST("/remove", apihandler.RemoveManagedFile)
	files.POST("/rename", apihandler.RenameManagedFile)

	raid := v1.Group("/raid")
	raid.GET("", apihandler.ListRAIDArrays)
	raid.PUT("/:id", apihandler.UpdateRAIDArray)
	raid.DELETE("/:id", apihandler.DeleteRAIDArray)

	// App Market (/applicationMarket) & Double Hot Standby (/doubleHotStandby)
	appm := v1.Group("/appmarket")
	appm.GET("/status", apihandler.GetAppMarketStatus)
	appm.GET("", apihandler.ListAppMarket)
	appm.POST("/:id/:action", apihandler.AppMarketAction)

	vrrp := v1.Group("/vrrp")
	vrrp.GET("", apihandler.GetVRRPConfig)
	vrrp.PUT("", apihandler.SaveVRRPConfig)
	vrrp.POST("/sync", apihandler.VRRPWebSync)
	vrrp.POST("/power", apihandler.VRRPPower)

	// Packet Capture (/capturePackets), Multicast (/multicastManagement), Diagnostics (Ping/Traceroute/Speedtest/Iperf)
	capGrp := v1.Group("/captures")
	capGrp.GET("", apihandler.ListPacketCaptures)
	capGrp.GET("/interfaces", apihandler.ListPacketCaptureInterfaces)
	capGrp.GET("/:id", apihandler.GetPacketCaptureDetail)
	capGrp.POST("/:id/:action", apihandler.PacketCaptureAction)

	mcast := v1.Group("/multicast")
	mcast.GET("", apihandler.GetMulticastConfig)
	mcast.PUT("/igmp", apihandler.SaveIGMPProxy)
	mcast.PUT("/iptv", apihandler.SaveIPTV)
	mcast.POST("/udpxy/:id/:action", apihandler.UDPXYAction)

	diag := v1.Group("/diagnostics")
	diag.GET("/interfaces", apihandler.GetDiagnosticInterfaces)
	diag.POST("/ping/start", apihandler.StartPingTest)
	diag.POST("/ping/stop", apihandler.StopPingTest)
	diag.GET("/ping", apihandler.GetPingTestStatus)
	diag.POST("/traceroute/start", apihandler.StartTracerouteTest)
	diag.POST("/traceroute/stop", apihandler.StopTracerouteTest)
	diag.GET("/traceroute", apihandler.GetTracerouteTestStatus)
	diag.GET("/speedtest", apihandler.GetSpeedtestInfo)
	diag.POST("/speedtest/start", apihandler.StartRouterSpeedtest)
	diag.POST("/speedtest/stop", apihandler.StopRouterSpeedtest)
	diag.GET("/iperf", apihandler.GetIperfInfo)
	diag.PUT("/iperf/server", apihandler.SaveIperfServer)
	diag.POST("/iperf/start", apihandler.StartIperfTest)
	diag.POST("/iperf/stop", apihandler.StopIperfTest)

	// Custom protocols, notification push, DDNS, reboot plans, WOL, auto-backup, SSL cert, cloud firewall, watchdog
	v1.GET("/custom-protocols", apihandler.ListCustomProtocols)
	v1.POST("/custom-protocols/:id/:action", apihandler.CustomProtocolAction)
	v1.GET("/advanced-custom-protocols", apihandler.ListAdvancedCustomProtocols)
	v1.POST("/advanced-custom-protocols/:id/:action", apihandler.AdvancedCustomProtocolAction)
	v1.GET("/notices/templates", apihandler.ListNoticeTemplates)
	v1.GET("/notices/rules/:kind", apihandler.ListNoticeRules)
	v1.POST("/notices/rules/:kind/:id/:action", apihandler.NoticeRuleAction)
	v1.GET("/ddns", apihandler.ListDDNS)
	v1.POST("/ddns/:id/:action", apihandler.DDNSAction)
	v1.GET("/reboot-plans", apihandler.ListRebootPlans)
	v1.POST("/reboot-plans/:id/:action", apihandler.RebootPlanAction)
	v1.GET("/router-wol", apihandler.ListRouterWOLDevices)
	v1.POST("/router-wol/:id/:action", apihandler.WOLAction)
	v1.GET("/auto-backup", apihandler.GetAutoBackup)
	v1.GET("/ssl-certificate", apihandler.GetSSLCertificate)
	v1.GET("/cloud-firewall", apihandler.GetCloudFirewallStatus)
	v1.GET("/watchdog", apihandler.GetWatchdog)
	v1.GET("/arp", apihandler.ListARPEntries)
	v1.POST("/arp/:id/:action", apihandler.ARPEntryAction)
	v1.GET("/network/dns-replace", apihandler.ListMultiLineDNS)
	v1.POST("/network/dns-replace/:id/:action", apihandler.MultiLineDNSAction)
	v1.GET("/network/dhcp-servers", apihandler.ListDHCPServers)
	v1.POST("/network/dhcp-servers/:id/:action", apihandler.DHCPServerAction)
	v1.GET("/monitoring/app-flow", apihandler.GetAppFlowSummary)
	v1.GET("/system/web-admin-full", apihandler.ListWebAdminUsersFull)
	v1.DELETE("/system/web-admin-full/:id", apihandler.DeleteWebAdminUserFull)
	v1.GET("/cloud-binding", apihandler.GetCloudServiceBinding)

	sec := v1.Group("/security")
	sec.GET("/advanced", apihandler.GetSecurityAdvanced)
	sec.PUT("/advanced", apihandler.UpdateSecurityAdvanced)
	sec.GET("/secondary-route", apihandler.GetSecuritySecondaryRoute)
	sec.PUT("/secondary-route", apihandler.UpdateSecuritySecondaryRoute)
	for _, pair := range []struct {
		path          string
		l, a, e, p, d app.HandlerFunc
	}{
		{"url-black-rules", apihandler.ListURLBlackRules, apihandler.AddURLBlackRules, apihandler.EditURLBlackRules, apihandler.PatchURLBlackRules, apihandler.DeleteURLBlackRules},
		{"url-keywords-rules", apihandler.ListURLKeywordsRules, apihandler.AddURLKeywordsRules, apihandler.EditURLKeywordsRules, apihandler.PatchURLKeywordsRules, apihandler.DeleteURLKeywordsRules},
		{"url-redirect-rules", apihandler.ListURLRedirectRules, apihandler.AddURLRedirectRules, apihandler.EditURLRedirectRules, apihandler.PatchURLRedirectRules, apihandler.DeleteURLRedirectRules},
		{"url-replace-rules", apihandler.ListURLReplaceRules, apihandler.AddURLReplaceRules, apihandler.EditURLReplaceRules, apihandler.PatchURLReplaceRules, apihandler.DeleteURLReplaceRules},
	} {
		ug := v1.Group("/security/" + pair.path)
		ug.GET("", pair.l)
		ug.POST("", pair.a)
		ug.PUT("", pair.e)
		ug.PATCH("", pair.p)
		ug.DELETE("/:id", pair.d)
	}

	// Sync
	syncGrp := v1.Group("/sync")
	syncGrp.GET("/status", apihandler.GetSyncStatus)
	syncGrp.POST("/custom-isp", apihandler.TriggerCustomISPSync)
	syncGrp.POST("/stream-domain", apihandler.TriggerStreamDomainSync)

	// Network
	net := v1.Group("/network")
	net.GET("/wan", apihandler.ListWan)
	net.GET("/lan", apihandler.ListLan)
	net.GET("/dhcp/leases", apihandler.ListDHCPLeases)
	net.GET("/dhcp/clients", apihandler.ListDHCPLeases)
	net.GET("/dhcp6/clients", apihandler.ListDHCPv6Clients)
	net.GET("/dhcp/static", apihandler.ListDHCPStatic)
	net.POST("/dhcp/static", apihandler.AddDHCPStatic)
	net.PUT("/dhcp/static", apihandler.EditDHCPStatic)
	net.DELETE("/dhcp/static/:id", apihandler.DeleteDHCPStatic)
	net.GET("/dns/static", apihandler.ListDNSStatic)
	net.POST("/dns/static", apihandler.AddDNSStatic)
	net.PUT("/dns/static", apihandler.EditDNSStatic)
	net.DELETE("/dns/static/:id", apihandler.DeleteDNSStatic)
	net.GET("/route/static", apihandler.ListRouteStatic)
	net.POST("/route/static", apihandler.AddRouteStatic)
	net.PUT("/route/static", apihandler.EditRouteStatic)
	net.DELETE("/route/static/:id", apihandler.DeleteRouteStatic)
	dmz := net.Group("/dmz")
	dmz.GET("", apihandler.ListDMZ)
	dmz.POST("", apihandler.AddDMZ)
	dmz.PUT("", apihandler.EditDMZ)
	dmz.DELETE("/:id", apihandler.DeleteDMZ)
	nat := net.Group("/nat")
	nat.GET("", apihandler.ListNAT)
	nat.POST("", apihandler.AddNAT)
	nat.PUT("", apihandler.EditNAT)
	nat.DELETE("/:id", apihandler.DeleteNAT)
	qip := net.Group("/qos/ip")
	qip.GET("", apihandler.ListQosIP)
	qip.POST("", apihandler.AddQosIP)
	qip.PUT("", apihandler.EditQosIP)
	qip.DELETE("/:id", apihandler.DeleteQosIP)
	qmac := net.Group("/qos/mac")
	qmac.GET("", apihandler.ListQosMac)
	qmac.POST("", apihandler.AddQosMac)
	qmac.PUT("", apihandler.EditQosMac)
	qmac.DELETE("/:id", apihandler.DeleteQosMac)
	vlan := net.Group("/vlan")
	vlan.GET("", apihandler.ListVLAN)
	vlan.POST("", apihandler.AddVLAN)
	vlan.PUT("", apihandler.EditVLAN)

	// Objects (all 7 object groups + reverse reference graph)
	v1.GET("/objects-refs/:type", apihandler.GetObjectRefs)
	obj := v1.Group("/objects")
	for _, pair := range []struct {
		path       string
		l, a, e, d app.HandlerFunc
	}{
		{"ip6", apihandler.ListIP6Objects, apihandler.AddIP6Objects, apihandler.EditIP6Objects, apihandler.DeleteIP6Objects},
		{"mac", apihandler.ListMacObjects, apihandler.AddMacObjects, apihandler.EditMacObjects, apihandler.DeleteMacObjects},
		{"domain", apihandler.ListDomainObjects, apihandler.AddDomainObjects, apihandler.EditDomainObjects, apihandler.DeleteDomainObjects},
		{"port", apihandler.ListPortObjects, apihandler.AddPortObjects, apihandler.EditPortObjects, apihandler.DeletePortObjects},
		{"protocol", apihandler.ListProtocolObjects, apihandler.AddProtocolObjects, apihandler.EditProtocolObjects, apihandler.DeleteProtocolObjects},
		{"time", apihandler.ListTimeObjects, apihandler.AddTimeObjects, apihandler.EditTimeObjects, apihandler.DeleteTimeObjects},
	} {
		g := obj.Group("/" + pair.path)
		g.GET("", pair.l)
		g.POST("", pair.a)
		g.PUT("", pair.e)
		g.DELETE("/:id", pair.d)
	}

	// Monitoring
	mon := v1.Group("/monitoring")
	mon.GET("/interfaces-traffic", apihandler.GetInterfacesTraffic)
	mon.GET("/downstream", apihandler.GetDownstream)
	mon.GET("/switch", apihandler.GetSwitch)
	mon.GET("/app-traffic-summary", apihandler.GetAppTrafficSummary)
	mon.GET("/clients-traffic-summary", apihandler.GetClientsTrafficSummary)
	mon.GET("/connections", apihandler.GetConnections)

	// VPN
	vpn := v1.Group("/vpn")
	vpn.GET("/pptp", apihandler.ListPPTPClients)
	vpn.POST("/pptp", apihandler.AddPPTPClient)
	vpn.PUT("/pptp", apihandler.EditPPTPClient)
	vpn.DELETE("/pptp/:id", apihandler.DeletePPTPClient)
	vpn.GET("/l2tp", apihandler.ListL2TPClients)
	vpn.POST("/l2tp", apihandler.AddL2TPClient)
	vpn.PUT("/l2tp", apihandler.EditL2TPClient)
	vpn.DELETE("/l2tp/:id", apihandler.DeleteL2TPClient)
	vpn.GET("/openvpn", apihandler.ListOpenVPNClients)
	vpn.POST("/openvpn", apihandler.AddOpenVPNClient)
	vpn.PUT("/openvpn", apihandler.EditOpenVPNClient)
	vpn.DELETE("/openvpn/:id", apihandler.DeleteOpenVPNClient)

	// Logs
	logs := v1.Group("/log")
	logs.GET("/notice", apihandler.ListLogNotice)
	logs.GET("/system", apihandler.ListLogSystem)
	logs.GET("/auth", apihandler.ListLogAuth)
	logs.GET("/dhcp", apihandler.ListLogDhcp)
	logs.GET("/pppoe", apihandler.ListLogPppoe)
	logs.GET("/arp", apihandler.ListLogArp)
	logs.GET("/ddns", apihandler.ListLogDdns)
	logs.GET("/web-activity", apihandler.ListLogWebActivity)
	logs.GET("/url-visits", apihandler.ListLogUrlVisits)
	logs.GET("/wireless", apihandler.ListLogWireless)
	logs.DELETE("/:type", apihandler.ClearLog)

	// Ops & NAS
	v1.GET("/ops/audit", apihandler.ListAuditLogs)
	v1.GET("/ops/commands", apihandler.GetCommandWhitelist)
	nas := v1.Group("/nas")
	nas.GET("/status", apihandler.GetNASStatus)
	nas.PUT("/settings", apihandler.UpdateNASSettings)
	nas.POST("/snapshot", apihandler.CreateNASSnapshot)
	nas.POST("/diagnostic", apihandler.CreateNASDiagnostic)
	nas.POST("/export/clients", apihandler.ExportClientsCSV)
	nas.GET("/files/:kind/:name", apihandler.DownloadNASFile)

	// System ops
	bk := v1.Group("/system/backup")
	bk.GET("", apihandler.ListBackup)
	bk.POST("", apihandler.CreateBackup)
	bk.DELETE("/:id", apihandler.DeleteBackup)
	v1.POST("/system/backup/restore", apihandler.RestoreBackup)
	v1.GET("/system/upgrade", apihandler.ListUpgrade)
	v1.POST("/system/upgrade/check", apihandler.CheckUpgrade)
	v1.POST("/system/upgrade/start", apihandler.StartUpgrade)
	v1.GET("/system/upgrade/status", apihandler.GetUpgradeStatus)
	rb := v1.Group("/system/reboot")
	rb.GET("", apihandler.ListRebootSchedules)
	rb.POST("", apihandler.AddRebootSchedule)
	rb.PUT("", apihandler.EditRebootSchedule)
	rb.DELETE("/:id", apihandler.DeleteRebootSchedule)
	v1.GET("/system/remote-access", apihandler.GetRemoteAccess)
	v1.PUT("/system/remote-access", apihandler.UpdateRemoteAccess)
	v1.GET("/system/disks", apihandler.GetDisks)
	wa := v1.Group("/system/web-admin")
	wa.GET("", apihandler.ListWebAdminAccounts)
	wa.POST("", apihandler.AddWebAdminAccount)
	wa.DELETE("/:id", apihandler.DeleteWebAdminAccount)

	// Multi-WAN & Routing
	lb := v1.Group("/routing/load-balance")
	lb.GET("", apihandler.ListLoadBalance)
	lb.POST("", apihandler.AddLoadBalance)
	lb.PUT("", apihandler.EditLoadBalance)
	lb.DELETE("/:id", apihandler.DeleteLoadBalance)
	ap := v1.Group("/routing/app-protocols")
	ap.GET("", apihandler.ListAppProtocols)
	ap.POST("", apihandler.AddAppProtocols)
	ap.PUT("", apihandler.EditAppProtocols)
	ap.DELETE("/:id", apihandler.DeleteAppProtocols)
}

func registerStaticFrontend(h *server.Hertz, cfg *conf.Config) {
	candidates := []string{}
	if cfg.Web.StaticDir != "" {
		candidates = append(candidates, cfg.Web.StaticDir)
	}
	candidates = append(candidates, "../ikuai-frontend/dist", "web/dist", "dist")
	var distDir string
	for _, c := range candidates {
		if idxPath := filepath.Join(c, "index.html"); fileExists(idxPath) {
			distDir = c
			break
		}
	}
	if distDir == "" {
		return
	}
	absDist, _ := filepath.Abs(distDir)
	logger.Info("serving frontend static UI", "dir", absDist)

	h.GET("/assets/*filepath", func(_ context.Context, c *app.RequestContext) {
		rel := strings.TrimPrefix(string(c.Param("filepath")), "/")
		full := filepath.Join(absDist, "assets", filepath.Clean("/"+rel))
		if !fileExists(full) {
			c.String(404, "not found")
			return
		}
		c.File(full)
	})
	h.GET("/*filepath", func(_ context.Context, c *app.RequestContext) {
		p := string(c.URI().Path())
		if strings.HasPrefix(p, "/api/") {
			c.JSON(404, map[string]any{"code": 1004, "message": "not found"})
			return
		}
		// Serve exact static file if present; otherwise SPA fallback to index.html.
		rel := strings.TrimPrefix(p, "/")
		if rel != "" {
			candidate := filepath.Join(absDist, filepath.Clean("/"+rel))
			if fileExists(candidate) {
				if strings.HasPrefix(rel, "assets/") {
					c.Response.Header.Set("Cache-Control", "public, max-age=31536000, immutable")
				} else {
					c.Response.Header.Set("Cache-Control", "no-cache")
				}
				c.File(candidate)
				return
			}
		}
		c.Response.Header.Set("Cache-Control", "no-cache")
		c.File(filepath.Join(absDist, "index.html"))
	})
}

func fileExists(p string) bool {
	st, err := os.Stat(p)
	return err == nil && !st.IsDir()
}

// writeHealthzBody writes the oekit healthz Result JSON verbatim so per-check
// detail (failures, degraded soft dependencies) reaches the probe caller.
func writeHealthzBody(c *app.RequestContext, status int, body string, fallback string) {
	if body == "" {
		resp.Success(c, map[string]any{"status": fallback})
		return
	}
	c.Response.Header.SetContentTypeBytes([]byte("application/json"))
	c.SetStatusCode(status)
	c.SetBodyString(body)
}

func initMetrics(cfg *conf.Config) *prometheus.Registry {
	registry := prometheus.NewRegistry()
	if m := ikuai.Get(); m != nil && m.Client() != nil {
		collector := exportermetrics.NewCollector(cfg.Metrics.Namespace, m.Name(), m.Client())
		_ = registry.Register(collector)
	}
	return registry
}

func startMetricsServer(cfg *conf.Config, registry *prometheus.Registry) *http.Server {
	path := cfg.Metrics.Path
	if path == "" {
		path = "/metrics"
	}
	mux := http.NewServeMux()
	mux.Handle(path, promhttp.HandlerFor(registry, promhttp.HandlerOpts{}))
	addr := fmt.Sprintf("%s:%d", cfg.Server.Host, cfg.Metrics.Port)
	srv := &http.Server{Addr: addr, Handler: mux}
	async.GoSafe(func() {
		logger.Info("prometheus exporter listening", "addr", addr, "path", path)
		if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			logger.Error("metrics server error", "err", err)
		}
	})
	return srv
}

func tcpNetAddr(addr string) net.Addr {
	a, err := net.ResolveTCPAddr("tcp", addr)
	if err != nil {
		return &net.TCPAddr{IP: net.IPv4(0, 0, 0, 0), Port: 9898}
	}
	return a
}

// Cleanup releases all resources gracefully.
func agentRuntimeDir(cfg *conf.Config) string {
	if cfg == nil || cfg.Database.Driver != "sqlite" || cfg.Database.DBName == "" || cfg.Database.DBName == ":memory:" {
		return ""
	}
	return filepath.Dir(cfg.Database.DBName)
}

func Cleanup() {
	job.Stop()
	ikuai.GetRegistry().Close()
	_ = redis.Close()
	_ = db.Close()
	logger.Sync()
	_ = model.RouterModeAgent
}
