package conf

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"reflect"
	"strings"
	"time"

	"github.com/oekit/core/config"
	"github.com/oekit/logx"
	"github.com/oekit/pkg/errors"
	nacosreg "github.com/oekit/registry/nacos"
)

var confLog = logx.Delegating("conf")

// Config holds the full service configuration loaded via oekit/core/config.
type Config struct {
	Server       ServerConfig       `yaml:"server" json:"server"`
	AgentGateway AgentGatewayConfig `yaml:"agent_gateway" json:"agent_gateway"`
	Database     DatabaseConfig     `yaml:"database" json:"database"`
	Redis        RedisConfig        `yaml:"redis" json:"redis"`
	Log          LogConfig          `yaml:"log" json:"log"`
	App          AppConfig          `yaml:"app" json:"app"`
	IKuai        IKuaiConfig        `yaml:"ikuai" json:"ikuai"`
	Metrics      MetricsConfig      `yaml:"metrics" json:"metrics"`
	Jobs         JobsConfig         `yaml:"jobs" json:"jobs"`
	Auth         AuthConfig         `yaml:"auth" json:"auth"`
	Crypto       CryptoConfig       `yaml:"crypto" json:"crypto"`
	Web          WebConfig          `yaml:"web" json:"web"`
	// Nacos is the oekit registry/nacos bootstrap block: service registration
	// (bootstrap/nacos NNS) plus optional remote-config overlay (LoadAndMerge).
	// Empty addr disables the whole integration.
	Nacos nacosreg.Bootstrap `yaml:"nacos" json:"nacos"`
}

type ServerConfig struct {
	Host         string   `yaml:"host" default:"0.0.0.0"`
	Port         int      `yaml:"port" default:"9997" range:"[1,65535]"`
	Mode         string   `yaml:"mode" default:"debug" options:"debug,release"`
	ReadTimeout  int      `yaml:"read_timeout" default:"30"`
	WriteTimeout int      `yaml:"write_timeout" default:"30"`
	CORSOrigins  []string `yaml:"cors_origins"`
}

// AgentGatewayConfig configures the CloudWeGo Kitex bidirectional streaming
// endpoint that cross-network ikuai-agent instances dial into.
type AgentGatewayConfig struct {
	Enabled                bool   `yaml:"enabled" default:"true"`
	Host                   string `yaml:"host" default:"0.0.0.0"`
	Port                   int    `yaml:"port" default:"9898" range:"[1,65535]"`
	ServiceName            string `yaml:"service_name" default:"ikuai-agent-gateway"`
	Insecure               bool   `yaml:"insecure" default:"true"`
	TLSCert                string `yaml:"tls_cert"`
	TLSKey                 string `yaml:"tls_key"`
	DefaultReportInterval  int    `yaml:"default_report_interval_sec" default:"15"`
	ViewerReportInterval   int    `yaml:"viewer_report_interval_sec" default:"5"`
	TelemetryRetentionDays int    `yaml:"telemetry_retention_days" default:"7"`
	RPCTimeoutSec          int    `yaml:"rpc_timeout_sec" default:"20"`
}

type DatabaseConfig struct {
	Driver   string `yaml:"driver" default:"sqlite" options:"sqlite,mysql,postgres"`
	Host     string `yaml:"host" default:"localhost"`
	Port     int    `yaml:"port" default:"3306"`
	User     string `yaml:"user" default:"root"`
	Password string `yaml:"password"`
	DBName   string `yaml:"db_name" default:"data/ikuai-tools-service.db"`
	SSLMode  string `yaml:"ssl_mode" default:"disable"`
}

func (c *DatabaseConfig) DSN() string {
	switch c.Driver {
	case "mysql":
		return c.User + ":" + c.Password + "@tcp(" + c.Host + ":" + itoa(c.Port) + ")/" + c.DBName + "?charset=utf8mb4&parseTime=True&loc=Local"
	case "postgres":
		return "host=" + c.Host + " port=" + itoa(c.Port) + " user=" + c.User + " password=" + c.Password + " dbname=" + c.DBName + " sslmode=" + c.SSLMode
	case "sqlite":
		return c.DBName
	default:
		return ""
	}
}

type RedisConfig struct {
	Enabled  bool   `yaml:"enabled" default:"false"`
	Host     string `yaml:"host" default:"localhost"`
	Port     int    `yaml:"port" default:"6379"`
	Password string `yaml:"password"`
	DB       int    `yaml:"db" default:"0"`
}

func (c *RedisConfig) Addr() string {
	return c.Host + ":" + itoa(c.Port)
}

type LogConfig struct {
	Level      string `yaml:"level" default:"info" options:"debug,info,warn,error"`
	Filename   string `yaml:"filename"`
	MaxSize    int    `yaml:"max_size" default:"100"`
	MaxBackups int    `yaml:"max_backups" default:"10"`
	MaxAge     int    `yaml:"max_age" default:"30"`
	Compress   bool   `yaml:"compress" default:"true"`
}

type AppConfig struct {
	Name    string `yaml:"name" default:"ikuai-tools-service"`
	Version string `yaml:"version" default:"2.0.0"`
}

type IKuaiConfig struct {
	BaseURL  string `yaml:"base_url"`
	Token    string `yaml:"token"`
	Insecure bool   `yaml:"insecure" default:"true"`
	Timeout  int    `yaml:"timeout" default:"30"`
	Username string `yaml:"username" env:"IKUAI_USERNAME"`
	Password string `yaml:"password" env:"IKUAI_PASSWORD"`
}

type MetricsConfig struct {
	Enabled   bool   `yaml:"enabled" default:"true"`
	Namespace string `yaml:"namespace" default:"ikuai"`
	Path      string `yaml:"path" default:"/metrics"`
	Port      int    `yaml:"port" default:"9100"`
}

type AuthConfig struct {
	APIKey string `yaml:"api_key"`
	Realm  string `yaml:"realm" default:"ikuai-tools-service"`
}

type CryptoConfig struct {
	MasterKey     string `yaml:"master_key" env:"IKUAI_MASTER_KEY"`
	MasterKeyFile string `yaml:"master_key_file" default:"data/.master.key"`
}

type WebConfig struct {
	// StaticDir optionally points to ikuai-frontend/dist; when empty, the server
	// also checks ./web/dist and ./ikuai-frontend/dist automatically.
	StaticDir string `yaml:"static_dir" default:""`
}

type JobsConfig struct {
	SkipStart    bool                     `yaml:"skip_start"`
	GhProxy      string                   `yaml:"gh_proxy"`
	MaxPerRecord MaxPerRecordConfig       `yaml:"max_per_record"`
	CustomISP    []CronCustomISPConfig    `yaml:"custom_isp"`
	StreamDomain []CronStreamDomainConfig `yaml:"stream_domain"`
}

type MaxPerRecordConfig struct {
	ISP    int `yaml:"isp" default:"5000"`
	Domain int `yaml:"domain" default:"1000"`
}

func (c *MaxPerRecordConfig) ISPLimit() int {
	if c.ISP <= 0 {
		return 5000
	}
	return c.ISP
}

func (c *MaxPerRecordConfig) DomainLimit() int {
	if c.Domain <= 0 {
		return 1000
	}
	return c.Domain
}

type CronCustomISPConfig struct {
	Cron    string   `yaml:"cron"`
	Tag     string   `yaml:"tag"`
	Name    string   `yaml:"name"`
	Url     []string `yaml:"url"`
	Comment string   `yaml:"comment"`
}

func (c *CronCustomISPConfig) GetTag() string {
	if c.Tag != "" {
		return c.Tag
	}
	return c.Name
}

type CronStreamDomainConfig struct {
	Cron              string   `yaml:"cron"`
	Tag               string   `yaml:"tag"`
	Interface         []string `yaml:"interface"`
	Url               []string `yaml:"url"`
	SrcAddr           string   `yaml:"src_addr"`
	SrcAddrOptIpGroup string   `yaml:"src_addr_opt_ipgroup"`
	Comment           string   `yaml:"comment"`
}

func (c *CronStreamDomainConfig) GetTag() string {
	if c.Tag != "" {
		return c.Tag
	}
	return c.Comment
}

var GlobalConfig *Config

// snap holds the effective config for runtime readers (conf.Current). Startup
// publishes once; Nacos hot-reload publishes new copies. Get() never returns
// nil (Snapshot contract), so Current() is always safe to dereference.
var snap = config.NewSnapshot(Default())

// Current returns the effective configuration. Unlike GlobalConfig (the startup
// snapshot), this reflects validated Nacos hot-reloads at runtime.
func Current() *Config {
	return snap.Get()
}

// nacosEnvOverrides maps the oekit registry/nacos.Bootstrap yaml paths to their
// env names. The struct is external (no env tags) and ApplyEnvOverlay only reads
// env-tagged fields by default, so the nacos block is wired via an explicit
// override table (oekit core/config EnvNaming.Overrides).
var nacosEnvOverrides = map[string]string{
	"nacos.addr":                       "NACOS_ADDR",
	"nacos.context_path":               "NACOS_CONTEXT_PATH",
	"nacos.namespace_id":               "NACOS_NAMESPACE_ID",
	"nacos.group":                      "NACOS_GROUP",
	"nacos.data_id":                    "NACOS_DATA_ID",
	"nacos.username":                   "NACOS_USERNAME",
	"nacos.password":                   "NACOS_PASSWORD",
	"nacos.service_name":               "NACOS_SERVICE_NAME",
	"nacos.grpc_port":                  "NACOS_GRPC_PORT",
	"nacos.first_read_attempts":        "NACOS_FIRST_READ_ATTEMPTS",
	"nacos.first_read_backoff_seconds": "NACOS_FIRST_READ_BACKOFF_SECONDS",
}

// load runs the full config pipeline: defaults + local file (strict mode) +
// env overlays + optional Nacos remote merge + validation.
func load(configPath string) (*Config, error) {
	cfg := Default()
	if configPath != "" {
		if _, err := os.Stat(configPath); err == nil {
			if err := config.LoadFile(configPath, cfg, config.WithStrict()); err != nil {
				return nil, errors.Wrap(err, "load config file")
			}
		}
	}
	if err := config.ApplyEnvOverlay(cfg, config.WithEnvNaming(config.EnvNaming{Overrides: nacosEnvOverrides})); err != nil {
		return nil, errors.Wrap(err, "apply env overlay")
	}
	if err := applyNacosOverlay(cfg); err != nil {
		return nil, err
	}
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	return cfg, nil
}

// Init loads config from path using oekit/core/config in strict mode
// (rejecting unknown keys to prevent silent config typos) and applies env overlays.
// When nacos.addr and nacos.data_id are both set, the remote Nacos config is
// merged over the local file via oekit registry/nacos.LoadAndMerge (fail-fast:
// the remote config is an explicit source of truth, a silent local fallback
// would run with stale settings).
func Init(configPath string) error {
	cfg, err := load(configPath)
	if err != nil {
		return err
	}
	GlobalConfig = cfg
	snap.Publish(cfg)
	return nil
}

// applyNacosOverlay merges the remote Nacos config (data_id) over the local
// configuration. No-op when nacos is not configured for remote config.
func applyNacosOverlay(cfg *Config) error {
	if cfg.Nacos.Addr == "" || cfg.Nacos.DataId == "" {
		return nil
	}
	cli, err := nacosreg.NewConfigClient(cfg.Nacos)
	if err != nil {
		return errors.Wrap(err, "create nacos config client")
	}
	defer cli.CloseClient()
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	if err := nacosreg.LoadAndMerge(ctx, cli, cfg.Nacos, cfg); err != nil {
		return errors.Wrap(err, "merge nacos remote config")
	}
	return nil
}

// WatchNacos starts hot-reload of the remote Nacos config (nacos.data_id) via
// oekit registry/nacos.ListenCtx: each remote push is merged over the last
// effective config, validated, and published to Current(). Invalid pushes are
// rejected (the previous config stays live). onApplied runs after a successful
// publish (side effects like log level live outside this package).
// Returns nil when remote config is not configured; the watch is bound to ctx.
func WatchNacos(ctx context.Context, onApplied func(old, new *Config)) error {
	cur := Current()
	if cur.Nacos.Addr == "" || cur.Nacos.DataId == "" {
		return nil
	}
	cli, err := nacosreg.NewConfigClient(cur.Nacos)
	if err != nil {
		return errors.Wrap(err, "create nacos config client for watch")
	}
	if ctx.Done() != nil {
		go func() {
			<-ctx.Done()
			cli.CloseClient()
		}()
	}
	return nacosreg.ListenCtx[Config](ctx, cli, cur.Nacos, cur, func(next *Config) {
		applyReload(next, onApplied)
	})
}

// applyReload validates and publishes a hot-reloaded config. The pointer from
// ListenCtx is library-owned; publish an independent deep copy so the watcher's
// baseline and the runtime snapshot can never alias.
func applyReload(next *Config, onApplied func(old, new *Config)) {
	merged, err := copyConfig(next)
	if err != nil {
		confLog.Error("hot-reload copy failed; keeping current config", logx.ErrKey, err)
		return
	}
	if err := merged.Validate(); err != nil {
		confLog.Error("hot-reload rejected (invalid config); keeping current config", logx.ErrKey, err)
		return
	}
	old := Current()
	GlobalConfig = merged
	snap.Publish(merged)
	if changed := restartFieldsChanged(old, merged); len(changed) > 0 {
		confLog.Warn("hot-reload applied; these fields need a restart to take effect",
			"fields", strings.Join(changed, ","))
	}
	confLog.Info("config hot-reloaded", "dataId", merged.Nacos.DataId)
	if onApplied != nil {
		onApplied(old, merged)
	}
}

// copyConfig deep-copies via a JSON round-trip (Config is plain data).
func copyConfig(src *Config) (*Config, error) {
	b, err := json.Marshal(src)
	if err != nil {
		return nil, errors.Wrap(err, "marshal config copy")
	}
	dst := &Config{}
	if err := json.Unmarshal(b, dst); err != nil {
		return nil, errors.Wrap(err, "unmarshal config copy")
	}
	return dst, nil
}

// restartFieldsChanged lists top-level config sections whose infrastructure
// wiring is fixed at startup (ports, connections, listeners). Changes to them
// take effect only after a restart; everything else is read via Current().
func restartFieldsChanged(old, new *Config) []string {
	sections := []struct {
		name string
		old  any
		nw   any
	}{
		{"server", old.Server, new.Server},
		{"agent_gateway", old.AgentGateway, new.AgentGateway},
		{"database", old.Database, new.Database},
		{"redis", old.Redis, new.Redis},
		{"nacos", old.Nacos, new.Nacos},
		{"crypto", old.Crypto, new.Crypto},
		{"web", old.Web, new.Web},
		{"metrics", old.Metrics, new.Metrics},
	}
	var changed []string
	for _, s := range sections {
		if !reflect.DeepEqual(s.old, s.nw) {
			changed = append(changed, s.name)
		}
	}
	return changed
}

// NacosHTTPBootstrap returns the Nacos registration block for the HTTP API
// service (registration name defaults to app.name).
func (c *Config) NacosHTTPBootstrap() nacosreg.Bootstrap {
	b := c.Nacos
	if b.ServiceName == "" {
		b.ServiceName = c.App.Name
	}
	return b
}

// NacosGatewayBootstrap returns the Nacos registration block for the Kitex
// AgentGateway service.
func (c *Config) NacosGatewayBootstrap() nacosreg.Bootstrap {
	b := c.Nacos
	b.ServiceName = c.AgentGateway.ServiceName
	return b
}

// NacosEnabled reports whether the Nacos integration is configured.
func (c *Config) NacosEnabled() bool {
	return c.Nacos.Addr != ""
}

// Default returns a ready-to-run local development configuration (SQLite, debug mode).
func Default() *Config {
	return &Config{
		Server: ServerConfig{
			Host:         "0.0.0.0",
			Port:         9997,
			Mode:         "debug",
			ReadTimeout:  30,
			WriteTimeout: 30,
			CORSOrigins:  []string{"*"},
		},
		AgentGateway: AgentGatewayConfig{
			Enabled:                true,
			Host:                   "0.0.0.0",
			Port:                   9898,
			ServiceName:            "ikuai-agent-gateway",
			Insecure:               true,
			DefaultReportInterval:  15,
			ViewerReportInterval:   5,
			TelemetryRetentionDays: 7,
			RPCTimeoutSec:          20,
		},
		Database: DatabaseConfig{
			Driver:  "sqlite",
			DBName:  "data/ikuai-tools-service.db",
			Host:    "localhost",
			Port:    3306,
			SSLMode: "disable",
		},
		Redis: RedisConfig{
			Enabled: false,
			Host:    "localhost",
			Port:    6379,
		},
		Log: LogConfig{
			Level: "info",
		},
		App: AppConfig{
			Name:    "ikuai-tools-service",
			Version: "2.0.0",
		},
		IKuai: IKuaiConfig{
			Insecure: true,
			Timeout:  30,
		},
		Metrics: MetricsConfig{
			Enabled:   false,
			Namespace: "ikuai",
			Path:      "/metrics",
			Port:      9100,
		},
		Auth: AuthConfig{
			Realm: "ikuai-tools-service",
		},
		Crypto: CryptoConfig{
			MasterKeyFile: "data/.master.key",
		},
	}
}

func (c *Config) Validate() error {
	if c.Server.Port < 1 || c.Server.Port > 65535 {
		return errors.New(fmt.Sprintf("server.port %d is out of range", c.Server.Port))
	}
	if c.AgentGateway.Enabled && (c.AgentGateway.Port < 1 || c.AgentGateway.Port > 65535) {
		return errors.New(fmt.Sprintf("agent_gateway.port %d is out of range", c.AgentGateway.Port))
	}
	if c.Server.Mode == "release" && c.Auth.APIKey == "" {
		return errors.New("auth.api_key is required in release mode")
	}
	if c.IKuai.BaseURL != "" {
		if u, err := url.Parse(c.IKuai.BaseURL); err != nil || !strings.HasPrefix(u.Scheme, "http") {
			return errors.New(fmt.Sprintf("ikuai.base_url %q is not a valid HTTP URL", c.IKuai.BaseURL))
		}
	}
	if c.Nacos.Addr == "" && c.Nacos.DataId != "" {
		return errors.New("nacos.addr is required when nacos.data_id is set")
	}
	return nil
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var b [20]byte
	i := len(b)
	neg := n < 0
	if neg {
		n = -n
	}
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		i--
		b[i] = '-'
	}
	return string(b[i:])
}
