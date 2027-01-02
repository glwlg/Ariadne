//go:build !windows

package elevation

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"runtime"
	"strings"
	"time"
)

const elevatedProcessTimeout = 2 * time.Minute

var (
	currentGOOS = runtime.GOOS
	lookPathFn  = exec.LookPath
	runCmdFn    = runElevatedCommand
)

// RunasWait runs file with administrator privileges on macOS (osascript) or Linux (pkexec).
func RunasWait(file string, args []string) error {
	file = strings.TrimSpace(file)
	if file == "" {
		return fmt.Errorf("缺少程序路径")
	}
	ctx, cancel := context.WithTimeout(context.Background(), elevatedProcessTimeout)
	defer cancel()

	switch currentGOOS {
	case "darwin":
		script := appleScriptAdminCommand(posixCommandLine(file, args))
		out, exitCode, err := runCmdFn(ctx, "osascript", []string{"-e", script})
		if err != nil {
			if errors.Is(ctx.Err(), context.DeadlineExceeded) {
				return fmt.Errorf("等待管理员授权进程超时")
			}
			lower := strings.ToLower(out)
			if strings.Contains(lower, "user canceled") || strings.Contains(out, "(-128)") {
				return fmt.Errorf("用户取消了管理员授权")
			}
			if msg := strings.TrimSpace(out); msg != "" {
				return fmt.Errorf("管理员授权执行失败: %s", msg)
			}
			if exitCode != 0 {
				return fmt.Errorf("提权进程退出码 %d", exitCode)
			}
			return err
		}
		return nil

	case "linux":
		pkexecPath, err := lookPathFn("pkexec")
		if err != nil {
			return fmt.Errorf("未找到 pkexec，无法请求管理员授权: %w", err)
		}
		cmdArgs := make([]string, 0, len(args)+1)
		cmdArgs = append(cmdArgs, file)
		cmdArgs = append(cmdArgs, args...)
		out, exitCode, err := runCmdFn(ctx, pkexecPath, cmdArgs)
		if err != nil {
			if errors.Is(ctx.Err(), context.DeadlineExceeded) {
				return fmt.Errorf("等待管理员授权进程超时")
			}
			if exitCode == 126 || exitCode == 127 || strings.Contains(strings.ToLower(out), "dismissed") {
				return fmt.Errorf("用户取消了管理员授权")
			}
			if msg := strings.TrimSpace(out); msg != "" {
				return fmt.Errorf("管理员授权执行失败: %s", msg)
			}
			if exitCode != 0 {
				return fmt.Errorf("提权进程退出码 %d", exitCode)
			}
			return err
		}
		return nil

	default:
		return fmt.Errorf("当前平台 (%s) 暂不支持管理员授权", currentGOOS)
	}
}

// RunasWaitHidden runs an elevated helper without opening a console window.
func RunasWaitHidden(file string, args []string) error {
	return RunasWait(file, args)
}

func runElevatedCommand(ctx context.Context, name string, args []string) (string, int, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	err := cmd.Run()
	exitCode := 0
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			exitCode = exitErr.ExitCode()
		}
	}
	return out.String(), exitCode, err
}

func posixQuote(arg string) string {
	return "'" + strings.ReplaceAll(arg, "'", `'\''`) + "'"
}

func posixCommandLine(file string, args []string) string {
	parts := make([]string, 0, len(args)+1)
	parts = append(parts, posixQuote(file))
	for _, arg := range args {
		parts = append(parts, posixQuote(arg))
	}
	return strings.Join(parts, " ")
}

func appleScriptAdminCommand(shellCmd string) string {
	escaped := strings.ReplaceAll(shellCmd, `\`, `\\`)
	escaped = strings.ReplaceAll(escaped, `"`, `\"`)
	return fmt.Sprintf(`do shell script "%s" with administrator privileges`, escaped)
}
