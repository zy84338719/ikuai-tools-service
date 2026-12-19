package crypto

import (
	"path/filepath"
	"testing"
)

func TestEncryptDecryptAndMask(t *testing.T) {
	dir := t.TempDir()
	if err := Init("", filepath.Join(dir, ".master.key")); err != nil {
		t.Fatalf("init crypto: %v", err)
	}

	plain := "MGVlMTIzNDU2Nzg5M2Qt"
	sealed, err := Encrypt(plain)
	if err != nil {
		t.Fatalf("encrypt: %v", err)
	}
	if sealed == plain {
		t.Fatal("expected sealed ciphertext != plaintext")
	}
	got, err := Decrypt(sealed)
	if err != nil {
		t.Fatalf("decrypt: %v", err)
	}
	if got != plain {
		t.Fatalf("roundtrip mismatch: got %q want %q", got, plain)
	}

	// Legacy plaintext without v1:/v2: prefix passes through cleanly.
	legacy := "legacy-plain-token"
	if out, err := Decrypt(legacy); err != nil || out != legacy {
		t.Fatalf("expected legacy passthrough, got %q err=%v", out, err)
	}

	if m := Mask(plain); m != "MGVl****M2Qt" {
		t.Fatalf("unexpected mask: %q", m)
	}
}
