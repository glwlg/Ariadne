//go:build !windows

package apitesting

import "os/exec"

func configureGitCommand(_ *exec.Cmd) {}
