//go:build !windows

package shell

type autostartStatus struct {
	Supported bool
	Enabled   bool
	Path      string
}

func setAutostartEnabled(_ string, _ bool) error {
	return nil
}

func queryAutostartStatus(_ string) (autostartStatus, error) {
	return autostartStatus{Supported: false}, nil
}
