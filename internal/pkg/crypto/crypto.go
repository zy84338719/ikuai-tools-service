package crypto

import (
	"crypto/rand"
	"encoding/base64"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/oekit/pkg/errors"
	"github.com/oekit/pkg/secretx"
)

var (
	mu       sync.RWMutex
	box      *secretx.Box
	initErr  error
)

// Init initializes the process-wide AES-256-GCM envelope box via oekit/pkg/secretx.
// If masterKeyB64 is empty, a random 32-byte key is loaded or created at keyFilePath
// with 0600 permissions so local deployments work securely out of the box.
func Init(masterKeyB64, keyFilePath string) error {
	mu.Lock()
	defer mu.Unlock()

	keyB64 := strings.TrimSpace(masterKeyB64)
	if keyB64 == "" {
		if keyFilePath == "" {
			keyFilePath = "data/.master.key"
		}
		if err := os.MkdirAll(filepath.Dir(keyFilePath), 0o700); err != nil {
			initErr = errors.Wrap(err, "create crypto key dir")
			return initErr
		}
		if raw, err := os.ReadFile(keyFilePath); err == nil {
			keyB64 = strings.TrimSpace(string(raw))
		} else {
			buf := make([]byte, 32)
			if _, err := rand.Read(buf); err != nil {
				initErr = errors.Wrap(err, "generate random master key")
				return initErr
			}
			keyB64 = base64.StdEncoding.EncodeToString(buf)
			if err := os.WriteFile(keyFilePath, []byte(keyB64+"\n"), 0o600); err != nil {
				initErr = errors.Wrap(err, "persist master key file")
				return initErr
			}
		}
	}

	keyBytes, err := secretx.ParseKey(keyB64)
	if err != nil {
		initErr = errors.Wrap(err, "parse master key")
		return initErr
	}
	b, err := secretx.NewBox(keyBytes)
	if err != nil {
		initErr = errors.Wrap(err, "init secretx box")
		return initErr
	}
	box = b
	initErr = nil
	return nil
}

// Encrypt seals a sensitive string (router token, LLM key, agent secret) into
// a "v1:..." AES-256-GCM ciphertext.
func Encrypt(plain string) (string, error) {
	if plain == "" {
		return "", nil
	}
	b, err := getBox()
	if err != nil {
		return "", err
	}
	return b.Seal([]byte(plain))
}

// Decrypt opens a ciphertext produced by Encrypt. Legacy plaintext rows without
// a "v1:" / "v2:" prefix are returned verbatim so existing DB records keep working.
func Decrypt(cipher string) (string, error) {
	if cipher == "" {
		return "", nil
	}
	if !strings.HasPrefix(cipher, secretx.VersionV1+":") && !strings.HasPrefix(cipher, secretx.VersionV2+":") {
		return cipher, nil
	}
	b, err := getBox()
	if err != nil {
		return "", err
	}
	plain, err := b.Open(cipher)
	if err != nil {
		return "", errors.Wrap(err, "decrypt secret")
	}
	return string(plain), nil
}

// Mask hides the middle characters of a token/key for safe UI display.
func Mask(raw string) string {
	n := len(raw)
	if n == 0 {
		return ""
	}
	if n <= 8 {
		return strings.Repeat("*", n)
	}
	return raw[:4] + "****" + raw[n-4:]
}

func getBox() (*secretx.Box, error) {
	mu.RLock()
	b := box
	err := initErr
	mu.RUnlock()
	if b != nil {
		return b, nil
	}
	if err != nil {
		return nil, err
	}
	// Lazy dev fallback if Init wasn't explicitly called (e.g. unit tests).
	if err := Init("", os.DevNull); err != nil {
		return nil, err
	}
	mu.RLock()
	defer mu.RUnlock()
	return box, initErr
}
