//go:build windows

package shell

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/windows/registry"
)

type autostartStatus struct {
	Supported bool
	Enabled   bool
	Path      string
}

func setAutostartEnabled(identifier string, enabled bool) error {
	identifier = strings.TrimSpace(identifier)
	if identifier == "" {
		return fmt.Errorf("autostart identifier is empty")
	}
	key, _, err := registry.CreateKey(registry.CURRENT_USER, autostartRegistrySubKey, registry.QUERY_VALUE|registry.SET_VALUE)
	if err != nil {
		return err
	}
	defer key.Close()

	if !enabled {
		if err := key.DeleteValue(identifier); err != nil && err != registry.ErrNotExist {
			return err
		}
		return nil
	}

	exePath, err := os.Executable()
	if err != nil {
		return err
	}
	if absPath, err := filepath.Abs(exePath); err == nil {
		exePath = absPath
	}
	command := fmt.Sprintf(`"%s" --hidden`, filepath.Clean(exePath))
	return key.SetStringValue(identifier, command)
}

func queryAutostartStatus(identifier string) (autostartStatus, error) {
	identifier = strings.TrimSpace(identifier)
	regPath := `HKCU\` + autostartRegistrySubKey + `\` + identifier
	value, err := readAutostartRegistryValue(identifier)
	if err != nil {
		if err == registry.ErrNotExist {
			return autostartStatus{Supported: true, Enabled: false, Path: regPath}, nil
		}
		return autostartStatus{Supported: true, Enabled: false, Path: regPath}, err
	}
	return autostartStatus{
		Supported: true,
		Enabled:   strings.TrimSpace(value) != "",
		Path:      regPath,
	}, nil
}
