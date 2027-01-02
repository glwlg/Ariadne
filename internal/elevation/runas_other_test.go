//go:build !windows

package elevation

import (
	"context"
	"errors"
	"strings"
	"testing"
)

func TestPosixAndAppleScriptEscaping(t *testing.T) {
	cmd := posixCommandLine("/Applications/Fancun App/fancun", []string{"--apply-hosts", "--target", "/etc/hosts", "--note", `O'Brien "test" $HOME`})
	if !strings.Contains(cmd, `'/Applications/Fancun App/fancun'`) {
		t.Fatalf("expected quoted executable path, got %q", cmd)
	}
	if !strings.Contains(cmd, `'O'\''Brien "test" $HOME'`) {
		t.Fatalf("expected single-quote safe escaping without shell expansion, got %q", cmd)
	}
	script := appleScriptAdminCommand(cmd)
	if !strings.HasPrefix(script, `do shell script "`) || !strings.HasSuffix(script, `" with administrator privileges`) {
		t.Fatalf("unexpected AppleScript command: %q", script)
	}
	if !strings.Contains(script, `\"test\"`) {
		t.Fatalf("expected escaped double quotes in AppleScript: %q", script)
	}
}

func TestRunasWaitDarwinUsesOsascriptAndMapsCancel(t *testing.T) {
	origGOOS := currentGOOS
	origRun := runCmdFn
	t.Cleanup(func() {
		currentGOOS = origGOOS
		runCmdFn = origRun
	})
	currentGOOS = "darwin"

	var gotName string
	var gotArgs []string
	runCmdFn = func(_ context.Context, name string, args []string) (string, int, error) {
		gotName = name
		gotArgs = append([]string{}, args...)
		return "", 0, nil
	}
	if err := RunasWaitHidden("/usr/local/bin/fancun", []string{"--apply-hosts", "--target", "/etc/hosts"}); err != nil {
		t.Fatalf("expected darwin elevation success, got %v", err)
	}
	if gotName != "osascript" || len(gotArgs) != 2 || gotArgs[0] != "-e" || !strings.Contains(gotArgs[1], "with administrator privileges") {
		t.Fatalf("unexpected osascript invocation: %s %#v", gotName, gotArgs)
	}

	runCmdFn = func(_ context.Context, _ string, _ []string) (string, int, error) {
		return "execution error: User canceled. (-128)", 1, errors.New("exit status 1")
	}
	err := RunasWait("/usr/local/bin/fancun", []string{"--apply-hosts"})
	if err == nil || !strings.Contains(err.Error(), "取消") {
		t.Fatalf("expected cancel message on darwin -128, got %v", err)
	}
}

func TestRunasWaitLinuxUsesPkexecAndMapsCancel(t *testing.T) {
	origGOOS := currentGOOS
	origLook := lookPathFn
	origRun := runCmdFn
	t.Cleanup(func() {
		currentGOOS = origGOOS
		lookPathFn = origLook
		runCmdFn = origRun
	})
	currentGOOS = "linux"
	lookPathFn = func(file string) (string, error) {
		if file != "pkexec" {
			t.Fatalf("expected pkexec lookup, got %q", file)
		}
		return "/usr/bin/pkexec", nil
	}

	var gotName string
	var gotArgs []string
	runCmdFn = func(_ context.Context, name string, args []string) (string, int, error) {
		gotName = name
		gotArgs = append([]string{}, args...)
		return "", 0, nil
	}
	if err := RunasWaitHidden("/opt/fancun/fancun", []string{"--apply-hosts", "--target", "/etc/hosts"}); err != nil {
		t.Fatalf("expected linux pkexec elevation success, got %v", err)
	}
	if gotName != "/usr/bin/pkexec" || len(gotArgs) != 4 || gotArgs[0] != "/opt/fancun/fancun" {
		t.Fatalf("unexpected pkexec invocation: %s %#v", gotName, gotArgs)
	}

	runCmdFn = func(_ context.Context, _ string, _ []string) (string, int, error) {
		return "Error executing command as another user: Request dismissed", 126, errors.New("exit status 126")
	}
	err := RunasWait("/opt/fancun/fancun", []string{"--apply-hosts"})
	if err == nil || !strings.Contains(err.Error(), "取消") {
		t.Fatalf("expected cancel message on pkexec 126, got %v", err)
	}
}
