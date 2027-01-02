//go:build !windows

package airplay

import (
	"errors"
	"os"
	"os/exec"
	"syscall"
	"time"
)

const defaultGracefulStopDelay = 1200 * time.Millisecond

type processJob struct{}

func newProcessJob() *processJob   { return &processJob{} }
func (j *processJob) Assign(int) error { return nil }
func (j *processJob) Close()           {}

func hideConsole(cmd *exec.Cmd) {}

// gracefulStopProcess sends SIGTERM first so the child can flush mDNS goodbye packets
// and tear down sockets cleanly, falling back to SIGKILL if it does not exit in time.
func gracefulStopProcess(cmd *exec.Cmd, done <-chan struct{}, grace time.Duration) error {
	if cmd == nil || cmd.Process == nil {
		return nil
	}
	if grace <= 0 {
		grace = defaultGracefulStopDelay
	}
	if err := cmd.Process.Signal(syscall.SIGTERM); err == nil {
		select {
		case <-done:
			return nil
		case <-time.After(grace):
		}
	} else if errors.Is(err, os.ErrProcessDone) {
		select {
		case <-done:
		default:
		}
		return nil
	}
	if err := cmd.Process.Kill(); err != nil && !errors.Is(err, os.ErrProcessDone) {
		return err
	}
	select {
	case <-done:
		return nil
	case <-time.After(5 * time.Second):
		return errors.New("等待进程退出超时")
	}
}
