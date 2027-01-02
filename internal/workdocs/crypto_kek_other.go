//go:build !windows && !darwin

package workdocs

import (
	"crypto/rand"
	"fmt"
	"os"
	"path/filepath"
)

func loadOrCreateVaultKEK(storageDir string) ([]byte, string, error) {
	kekPath := filepath.Join(storageDir, "vault.kek")
	raw, err := os.ReadFile(kekPath)
	if err == nil {
		if len(raw) == 32 {
			return raw, "local_aes_gcm", nil
		}
		return nil, "", fmt.Errorf("本地保险库密钥文件 %s 长度异常（%d 字节），拒绝覆盖以避免丢失加密词库", kekPath, len(raw))
	}
	if !os.IsNotExist(err) {
		return nil, "", fmt.Errorf("读取本地保险库密钥失败 %s: %w", kekPath, err)
	}
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		return nil, "", err
	}
	if err := os.MkdirAll(storageDir, 0o700); err != nil {
		return nil, "", err
	}
	if err := os.WriteFile(kekPath, key, 0o600); err != nil {
		return nil, "", err
	}
	return key, "local_aes_gcm", nil
}
