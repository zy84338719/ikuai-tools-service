package conf

import (
	"os"
	"path/filepath"
	"testing"
)

func TestStrictConfigLoadAndValidation(t *testing.T) {
	dir := t.TempDir()
	goodPath := filepath.Join(dir, "good.yaml")
	if err := os.WriteFile(goodPath, []byte(`
server:
  host: "0.0.0.0"
  port: 9997
  mode: "release"
agent_gateway:
  enabled: true
  port: 9898
auth:
  api_key: "strong-secret-key"
`), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := Init(goodPath); err != nil {
		t.Fatalf("expected valid config, got err=%v", err)
	}
	if GlobalConfig.Server.Port != 9997 || GlobalConfig.AgentGateway.Port != 9898 {
		t.Fatalf("unexpected loaded config: %+v", GlobalConfig)
	}

	// Release mode without api_key must fail validation.
	badRelease := filepath.Join(dir, "bad_release.yaml")
	_ = os.WriteFile(badRelease, []byte("server:\n  port: 9997\n  mode: release\n"), 0o600)
	if err := Init(badRelease); err == nil {
		t.Fatal("expected release mode without api_key to fail")
	}

	// Strict mode rejects unknown keys (e.g. misspelled config field).
	typoCfg := filepath.Join(dir, "typo.yaml")
	_ = os.WriteFile(typoCfg, []byte("server:\n  prot: 9997\n"), 0o600)
	if err := Init(typoCfg); err == nil {
		t.Fatal("expected strict config mode to reject unknown key 'server.prot'")
	}
}

func TestNacosConfigSection(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "nacos.yaml")
	// addr only (no data_id): registration enabled, no remote-config overlay
	// attempted, so Init must succeed without a live Nacos.
	if err := os.WriteFile(path, []byte(`
app:
  name: "svc-a"
agent_gateway:
  service_name: "gw-b"
nacos:
  addr: "nacos.example.com:8848"
  namespace_id: "prod"
  group: "MY_GROUP"
`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := Init(path); err != nil {
		t.Fatalf("nacos section should load: %v", err)
	}
	if !GlobalConfig.NacosEnabled() {
		t.Fatal("expected nacos to be enabled")
	}
	if GlobalConfig.Nacos.Group != "MY_GROUP" || GlobalConfig.Nacos.NamespaceId != "prod" {
		t.Fatalf("unexpected nacos bootstrap decode: %+v", GlobalConfig.Nacos)
	}
	if got := GlobalConfig.NacosHTTPBootstrap().ServiceName; got != "svc-a" {
		t.Fatalf("http registration name = %q, want app.name", got)
	}
	if got := GlobalConfig.NacosGatewayBootstrap().ServiceName; got != "gw-b" {
		t.Fatalf("gateway registration name = %q, want agent_gateway.service_name", got)
	}

	// data_id without addr is a config error.
	bad := filepath.Join(dir, "bad_nacos.yaml")
	_ = os.WriteFile(bad, []byte("nacos:\n  data_id: \"x.yaml\"\n"), 0o600)
	if err := Init(bad); err == nil {
		t.Fatal("expected nacos.data_id without nacos.addr to fail validation")
	}

	// Env overlay wires the external nacos block (NACOS_ADDR etc.).
	t.Setenv("NACOS_ADDR", "env-nacos:8848")
	if err := Init(""); err != nil {
		t.Fatalf("env-only nacos config should load: %v", err)
	}
	if GlobalConfig.Nacos.Addr != "env-nacos:8848" {
		t.Fatalf("NACOS_ADDR overlay failed, got %q", GlobalConfig.Nacos.Addr)
	}
}

func TestHotReloadApply(t *testing.T) {
	if err := Init(""); err != nil {
		t.Fatal(err)
	}
	old := Current()
	next := Default()
	next.Log.Level = "debug"
	next.Server.Port = 12345 // restart-only field

	applied := 0
	applyReload(next, func(o, n *Config) {
		applied++
		if n.Log.Level != "debug" {
			t.Fatalf("callback got level %q", n.Log.Level)
		}
	})
	if applied != 1 {
		t.Fatalf("onApplied called %d times", applied)
	}
	got := Current()
	if got == old {
		t.Fatal("hot-reload must publish a new config object")
	}
	if got.Log.Level != "debug" {
		t.Fatalf("published level %q, want debug", got.Log.Level)
	}
	if got.Server.Port != 12345 {
		t.Fatalf("published port %d, want 12345", got.Server.Port)
	}

	// An invalid push must be rejected and leave the live config untouched.
	bad := Default()
	bad.Server.Mode = "release" // release without api_key fails validation
	applyReload(bad, func(o, n *Config) { t.Fatal("callback must not run for rejected config") })
	if Current().Log.Level != "debug" {
		t.Fatal("rejected hot-reload must keep the previous config")
	}
}

func TestRestartFieldsChanged(t *testing.T) {
	old := Default()
	if got := restartFieldsChanged(old, Default()); len(got) != 0 {
		t.Fatalf("identical configs reported changed fields: %v", got)
	}

	nw := Default()
	nw.Server.Port = 1
	nw.Jobs.GhProxy = "https://ghproxy.example" // hot-applied, not restart-only
	nw.Auth.APIKey = "rotated"                  // hot-applied
	changed := restartFieldsChanged(old, nw)
	if len(changed) != 1 || changed[0] != "server" {
		t.Fatalf("changed = %v, want [server]", changed)
	}
}

func TestCopyConfigIndependence(t *testing.T) {
	src := Default()
	src.Server.CORSOrigins = []string{"a"}
	dst, err := copyConfig(src)
	if err != nil {
		t.Fatal(err)
	}
	dst.Server.CORSOrigins[0] = "b"
	if src.Server.CORSOrigins[0] != "a" {
		t.Fatal("copyConfig must not share backing arrays with the source")
	}
}
