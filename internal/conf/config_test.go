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
