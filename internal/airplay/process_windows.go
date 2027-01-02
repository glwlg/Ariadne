//go:build windows

package airplay

import (
	"errors"
	"os"
	"os/exec"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

const wmClose = 0x0010

var (
	user32Airplay            = windows.NewLazySystemDLL("user32.dll")
	procEnumWindows          = user32Airplay.NewProc("EnumWindows")
	procGetWindowThreadPID   = user32Airplay.NewProc("GetWindowThreadProcessId")
	procPostMessageW         = user32Airplay.NewProc("PostMessageW")
	defaultGracefulStopDelay = 1200 * time.Millisecond
)

type processJob struct {
	mu     sync.Mutex
	handle windows.Handle
}

func newProcessJob() *processJob {
	h, err := windows.CreateJobObject(nil, nil)
	if err != nil || h == 0 {
		return &processJob{}
	}
	info := windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION{
		BasicLimitInformation: windows.JOBOBJECT_BASIC_LIMIT_INFORMATION{
			LimitFlags: windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE,
		},
	}
	if _, err := windows.SetInformationJobObject(
		h,
		windows.JobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&info)),
		uint32(unsafe.Sizeof(info)),
	); err != nil {
		_ = windows.CloseHandle(h)
		return &processJob{}
	}
	return &processJob{handle: h}
}

func (j *processJob) Assign(pid int) error {
	if j == nil || pid <= 0 {
		return nil
	}
	j.mu.Lock()
	h := j.handle
	j.mu.Unlock()
	if h == 0 {
		return nil
	}
	proc, err := windows.OpenProcess(windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE, false, uint32(pid))
	if err != nil {
		return err
	}
	defer windows.CloseHandle(proc)
	return windows.AssignProcessToJobObject(h, proc)
}

func (j *processJob) Close() {
	if j == nil {
		return
	}
	j.mu.Lock()
	h := j.handle
	j.handle = 0
	j.mu.Unlock()
	if h != 0 {
		_ = windows.CloseHandle(h)
	}
}

func hideConsole(cmd *exec.Cmd) {
	// SW_HIDE also hides GStreamer's first video window; suppress only the console.
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: 0x08000000}
}

func postCloseToProcessWindows(pid uint32) bool {
	if pid == 0 {
		return false
	}
	posted := false
	cb := syscall.NewCallback(func(hwnd uintptr, _ uintptr) uintptr {
		var winPID uint32
		_, _, _ = procGetWindowThreadPID.Call(hwnd, uintptr(unsafe.Pointer(&winPID)))
		if winPID == pid {
			r, _, _ := procPostMessageW.Call(hwnd, wmClose, 0, 0)
			if r != 0 {
				posted = true
			}
		}
		return 1
	})
	_, _, _ = procEnumWindows.Call(cb, 0)
	return posted
}

// gracefulStopProcess first sends WM_CLOSE to windows owned by cmd so UxPlay can
// emit mDNS goodbye packets and iPhoneControl can stop BLE advertising cleanly,
// then falls back to Process.Kill after grace elapses.
func gracefulStopProcess(cmd *exec.Cmd, done <-chan struct{}, grace time.Duration) error {
	if cmd == nil || cmd.Process == nil {
		return nil
	}
	if grace <= 0 {
		grace = defaultGracefulStopDelay
	}
	if postCloseToProcessWindows(uint32(cmd.Process.Pid)) {
		select {
		case <-done:
			return nil
		case <-time.After(grace):
		}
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
