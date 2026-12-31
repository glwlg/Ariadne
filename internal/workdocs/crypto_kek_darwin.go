//go:build darwin

package workdocs

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

func loadOrCreateVaultKEK(storageDir string) ([]byte, string, error) {
	absDir, err := filepath.Abs(storageDir)
	if err != nil {
		absDir = storageDir
	}
	sum := sha256.Sum256([]byte(absDir))
	service := "io.fancun.safedesk.vault"
	account := "kek-" + hex.EncodeToString(sum[:8])

	// Try macOS Keychain first (zero CGO via built-in `security` tool).
	if out, err := exec.Command("security", "find-generic-password", "-s", service, "-a", account, "-w").Output(); err == nil {
		if key, decErr := base64.RawStdEncoding.DecodeString(strings.TrimSpace(string(out))); decErr == nil && len(key) == 32 {
			return key, "macos_keychain", nil
		}
	}

	// Fallback check local key file (e.g. headless CI without unlocked keychain).
	kekPath := filepath.Join(storageDir, "vault.kek")
	if raw, err := os.ReadFile(kekPath); err == nil && len(raw) == 32 {
		return raw, "local_aes_gcm", nil
	}

	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		return nil, "", err
	}
	encoded := base64.RawStdEncoding.EncodeToString(key)
	if err := exec.Command("security", "add-generic-password", "-U", "-s", service, "-a", account, "-w", encoded).Run(); err == nil {
		return key, "macos_keychain", nil
	}

	_ = os.MkdirAll(storageDir, 0o700)
	_ = os.WriteFile(kekPath, key, 0o600)
	return key, "local_aes_gcm", nil
}
