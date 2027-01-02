//go:build windows

package workdocs

import (
	"crypto/rand"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"syscall"
	"unsafe"
)

var (
	crypt32WorkDocs           = syscall.NewLazyDLL("crypt32.dll")
	kernel32WorkDocs          = syscall.NewLazyDLL("kernel32.dll")
	procCryptProtectDataWD    = crypt32WorkDocs.NewProc("CryptProtectData")
	procCryptUnprotectDataWD  = crypt32WorkDocs.NewProc("CryptUnprotectData")
	procLocalFreeWD           = kernel32WorkDocs.NewProc("LocalFree")
)

type dpapiDataBlob struct {
	cbData uint32
	pbData *byte
}

func dpapiProtect(plain []byte) ([]byte, error) {
	if len(plain) == 0 {
		return nil, fmt.Errorf("empty dpapi payload")
	}
	in := dpapiDataBlob{cbData: uint32(len(plain)), pbData: &plain[0]}
	var out dpapiDataBlob
	// CRYPTPROTECT_UI_FORBIDDEN = 0x1
	r, _, err := procCryptProtectDataWD.Call(
		uintptr(unsafe.Pointer(&in)),
		0, 0, 0, 0,
		0x1,
		uintptr(unsafe.Pointer(&out)),
	)
	runtime.KeepAlive(plain)
	runtime.KeepAlive(&in)
	if r == 0 {
		return nil, fmt.Errorf("CryptProtectData: %w", err)
	}
	defer procLocalFreeWD.Call(uintptr(unsafe.Pointer(out.pbData)))
	res := make([]byte, out.cbData)
	copy(res, unsafe.Slice(out.pbData, out.cbData))
	return res, nil
}

func dpapiUnprotect(cipherBlob []byte) ([]byte, error) {
	if len(cipherBlob) == 0 {
		return nil, fmt.Errorf("empty dpapi blob")
	}
	in := dpapiDataBlob{cbData: uint32(len(cipherBlob)), pbData: &cipherBlob[0]}
	var out dpapiDataBlob
	r, _, err := procCryptUnprotectDataWD.Call(
		uintptr(unsafe.Pointer(&in)),
		0, 0, 0, 0,
		0x1,
		uintptr(unsafe.Pointer(&out)),
	)
	runtime.KeepAlive(cipherBlob)
	runtime.KeepAlive(&in)
	if r == 0 {
		return nil, fmt.Errorf("CryptUnprotectData: %w", err)
	}
	defer procLocalFreeWD.Call(uintptr(unsafe.Pointer(out.pbData)))
	res := make([]byte, out.cbData)
	copy(res, unsafe.Slice(out.pbData, out.cbData))
	return res, nil
}

func loadOrCreateVaultKEK(storageDir string) ([]byte, string, error) {
	kekPath := filepath.Join(storageDir, "vault.kek")
	raw, readErr := os.ReadFile(kekPath)
	if readErr == nil {
		if len(raw) == 0 {
			return nil, "", fmt.Errorf("本地保险库密钥文件 %s 为空，拒绝覆盖以避免丢失已有加密词库", kekPath)
		}
		key, unprotectErr := dpapiUnprotect(raw)
		if unprotectErr == nil && len(key) == 32 {
			return key, "windows_dpapi", nil
		}
		if len(raw) == 32 {
			return raw, "local_aes_gcm", nil
		}
		if unprotectErr == nil {
			unprotectErr = errors.New("解密后密钥长度异常")
		}
		return nil, "", fmt.Errorf("无法解密已存在的本地保险库密钥 %s（为防止清空已有加密词库已中止重建）：%w", kekPath, unprotectErr)
	}
	if !os.IsNotExist(readErr) {
		return nil, "", fmt.Errorf("读取本地保险库密钥失败 %s: %w", kekPath, readErr)
	}

	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		return nil, "", err
	}
	if err := os.MkdirAll(storageDir, 0o700); err != nil {
		return nil, "", err
	}
	if protected, err := dpapiProtect(key); err == nil {
		if writeErr := writeFileAtomic(kekPath, protected); writeErr == nil {
			return key, "windows_dpapi", nil
		} else {
			return nil, "", writeErr
		}
	}
	if err := writeFileAtomic(kekPath, key); err != nil {
		return nil, "", err
	}
	return key, "local_aes_gcm", nil
}
