package workdocs

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"io"
	"strings"
)

const encryptedValuePrefix = "enc:v1:"

// VaultSecurityStatus reports the active OS-native KEK protection state for local mappings.
type VaultSecurityStatus struct {
	Backend           string `json:"backend"` // windows_dpapi | macos_keychain | local_aes_gcm
	Encrypted         bool   `json:"encrypted"`
	DictEntries       int    `json:"dictEntries"`
	CompanyEntries    int    `json:"companyEntries"`
	PersonalEntries   int    `json:"personalEntries"`
	RuntimeTokenCount int    `json:"runtimeTokenCount"`
}

type mappingCipher struct {
	aead    cipher.AEAD
	backend string
}

func newMappingCipher(storageDir string) (*mappingCipher, error) {
	key, backend, err := loadOrCreateVaultKEK(storageDir)
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	return &mappingCipher{aead: aead, backend: backend}, nil
}

func (c *mappingCipher) Encrypt(plaintext string) string {
	if c == nil || c.aead == nil || plaintext == "" || strings.HasPrefix(plaintext, encryptedValuePrefix) {
		return plaintext
	}
	nonce := make([]byte, c.aead.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return plaintext
	}
	sealed := c.aead.Seal(nonce, nonce, []byte(plaintext), nil)
	return encryptedValuePrefix + base64.RawStdEncoding.EncodeToString(sealed)
}

// Decrypt decodes an encrypted DB column. If stored is legacy unencrypted plaintext,
// it returns (stored, true, nil) so callers can transparently migrate it to encrypted form.
func (c *mappingCipher) Decrypt(stored string) (plaintext string, wasLegacyPlain bool, err error) {
	if !strings.HasPrefix(stored, encryptedValuePrefix) {
		return stored, true, nil
	}
	if c == nil || c.aead == nil {
		return "", false, errors.New("本地映射加密引擎未就绪")
	}
	raw, err := base64.RawStdEncoding.DecodeString(strings.TrimPrefix(stored, encryptedValuePrefix))
	if err != nil {
		return "", false, err
	}
	ns := c.aead.NonceSize()
	if len(raw) < ns {
		return "", false, errors.New("密文数据长度异常")
	}
	plain, err := c.aead.Open(nil, raw[:ns], raw[ns:], nil)
	if err != nil {
		return "", false, err
	}
	return string(plain), false, nil
}
