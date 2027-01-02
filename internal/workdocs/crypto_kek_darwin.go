//go:build darwin

package workdocs

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

func isKeychainItemNotFound(err error, stderr string) bool {
	if err == nil {
		return false
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) && exitErr.ExitCode() == 44 {
		return true
	}
	low := strings.ToLower(stderr)
	return strings.Contains(low, "could not be found") || strings.Contains(low, "errsecitemnotfound")
}

func isKeychainLockedOrDenied(err error, stderr string) bool {
	if err == nil {
		return false
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		switch exitErr.ExitCode() {
		case 36, 51, 128: // interaction not allowed / auth failed / user canceled
			return true
		}
	}
	low := strings.ToLower(stderr)
	return strings.Contains(low, "locked") ||
		strings.Contains(low, "interaction is not allowed") ||
		strings.Contains(low, "canceled") ||
		strings.Contains(low, "cancelled") ||
		strings.Contains(low, "authorization") ||
		strings.Contains(low, "denied")
}

func storeMacOSKeychainKEK(service, account, encoded string) error {
	// Pass the secret over stdin to `security -i` so raw KEK never appears in CLI argv (`ps`).
	cmd := exec.Command("security", "-i")
	cmd.Stdin = strings.NewReader(fmt.Sprintf("add-generic-password -U -s %q -a %q -w %q\n", service, account, encoded))
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("security -i add-generic-password: %w (%s)", err, strings.TrimSpace(stderr.String()))
	}
	return nil
}

func loadOrCreateVaultKEK(storageDir string) ([]byte, string, error) {
	absDir, err := filepath.Abs(storageDir)
	if err != nil {
		absDir = storageDir
	}
	sum := sha256.Sum256([]byte(absDir))
	service := "io.fancun.safedesk.vault"
	account := "kek-" + hex.EncodeToString(sum[:8])
	kekPath := filepath.Join(storageDir, "vault.kek")
	markerPath := filepath.Join(storageDir, "vault.kek.backend")

	markerBackend := ""
	if rawMarker, mErr := os.ReadFile(markerPath); mErr == nil {
		markerBackend = strings.TrimSpace(string(rawMarker))
	}

	// Try macOS Keychain first (zero CGO via built-in `security` tool).
	findCmd := exec.Command("security", "find-generic-password", "-s", service, "-a", account, "-w")
	var findStderr bytes.Buffer
	findCmd.Stderr = &findStderr
	out, findErr := findCmd.Output()
	if findErr == nil {
		key, decErr := base64.RawStdEncoding.DecodeString(strings.TrimSpace(string(out)))
		if decErr != nil || len(key) != 32 {
			return nil, "", errors.New("macOS 钥匙串中的保险库密钥格式异常，已中止重建以保护已有加密词库")
		}
		return key, "macos_keychain", nil
	}

	stderrStr := findStderr.String()
	// Never split-brain into a local file when Keychain is locked or was already the authoritative backend.
	if markerBackend == "macos_keychain" {
		return nil, "", fmt.Errorf("macOS 钥匙串无法访问或已锁定，拒绝另建本地密钥以避免覆盖已有加密词库: %w (%s)", findErr, strings.TrimSpace(stderrStr))
	}
	if !isKeychainItemNotFound(findErr, stderrStr) && isKeychainLockedOrDenied(findErr, stderrStr) {
		return nil, "", fmt.Errorf("macOS 钥匙串已锁定或拒绝访问，请解锁钥匙串后重试: %w (%s)", findErr, strings.TrimSpace(stderrStr))
	}

	// Check existing local key file (e.g. headless CI without Keychain).
	raw, readErr := os.ReadFile(kekPath)
	if readErr == nil {
		if len(raw) == 32 {
			return raw, "local_aes_gcm", nil
		}
		return nil, "", fmt.Errorf("本地保险库密钥文件 %s 长度异常（%d 字节），拒绝覆盖以避免丢失加密词库", kekPath, len(raw))
	}
	if !os.IsNotExist(readErr) {
		return nil, "", fmt.Errorf("读取本地保险库密钥失败 %s: %w", kekPath, readErr)
	}

	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		return nil, "", err
	}
	encoded := base64.RawStdEncoding.EncodeToString(key)
	if err := storeMacOSKeychainKEK(service, account, encoded); err == nil {
		_ = os.MkdirAll(storageDir, 0o700)
		_ = os.WriteFile(markerPath, []byte("macos_keychain\n"), 0o600)
		return key, "macos_keychain", nil
	}

	// Fallback to local key file only when Keychain is unavailable (e.g. headless CI) and no prior key exists.
	if err := os.MkdirAll(storageDir, 0o700); err != nil {
		return nil, "", err
	}
	if err := os.WriteFile(kekPath, key, 0o600); err != nil {
		return nil, "", err
	}
	return key, "local_aes_gcm", nil
}
