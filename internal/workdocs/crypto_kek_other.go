//go:build !windows && !darwin

package workdocs

import (
	"crypto/rand"
	"os"
	"path/filepath"
)

func loadOrCreateVaultKEK(storageDir string) ([]byte, string, error) {
	kekPath := filepath.Join(storageDir, "vault.kek")
	if raw, err := os.ReadFile(kekPath); err == nil && len(raw) == 32 {
		return raw, "local_aes_gcm", nil
	}
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		return nil, "", err
	}
	_ = os.MkdirAll(storageDir, 0o700)
	if err := os.WriteFile(kekPath, key, 0o600); err != nil {
		return nil, "", err
	}
	return key, "local_aes_gcm", nil
}
