//go:build windows

package workdocs

import (
	"crypto/rand"
	"fmt"
	"os"
	"path/filepath"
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
	if raw, err := os.ReadFile(kekPath); err == nil && len(raw) > 0 {
		if key, err := dpapiUnprotect(raw); err == nil && len(key) == 32 {
			return key, "windows_dpapi", nil
		}
		if len(raw) == 32 {
			return raw, "local_aes_gcm", nil
		}
	}
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		return nil, "", err
	}
	_ = os.MkdirAll(storageDir, 0o700)
	if protected, err := dpapiProtect(key); err == nil {
		if writeErr := os.WriteFile(kekPath, protected, 0o600); writeErr == nil {
			return key, "windows_dpapi", nil
		}
	}
	_ = os.WriteFile(kekPath, key, 0o600)
	return key, "local_aes_gcm", nil
}
