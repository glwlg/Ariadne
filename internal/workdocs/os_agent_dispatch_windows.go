//go:build windows

package workdocs

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"syscall"
	"unsafe"
)

var (
	procEnumWindowsWD                = user32WD.NewProc("EnumWindows")
	procIsWindowVisibleWD            = user32WD.NewProc("IsWindowVisible")
	procIsIconicWD                   = user32WD.NewProc("IsIconic")
	procShowWindowWD                 = user32WD.NewProc("ShowWindow")
	procGetWindowTextW               = user32WD.NewProc("GetWindowTextW")
	procGetWindowTextLengthW         = user32WD.NewProc("GetWindowTextLengthW")
	procGetWindowThreadProcessIdWD   = user32WD.NewProc("GetWindowThreadProcessId")
	procGetForegroundWindowWD        = user32WD.NewProc("GetForegroundWindow")
	procSetForegroundWindowWD        = user32WD.NewProc("SetForegroundWindow")
	procBringWindowToTopWD           = user32WD.NewProc("BringWindowToTop")
	procAttachThreadInputWD          = user32WD.NewProc("AttachThreadInput")
	procOpenProcessWD                = kernel32WorkDocs.NewProc("OpenProcess")
	procCloseHandleWD                = kernel32WorkDocs.NewProc("CloseHandle")
	procQueryFullProcessImageNameWWD = kernel32WorkDocs.NewProc("QueryFullProcessImageNameW")
)

const (
	processQueryLimitedInfo = 0x1000
	swRestoreWD             = 9
)

type agentMatchRule struct {
	appID        string
	label        string
	exePatterns  []string
	titleHints   []string
	supportsMCP  bool
	priority     int
	browserOnly  bool
}

var knownAgentWindowRules = []agentMatchRule{
	{appID: "astrorder", label: "星序 Astrorder", exePatterns: []string{"astrorder"}, titleHints: []string{"星序", "astrorder"}, supportsMCP: true, priority: 100},
	{appID: "antigravity", label: "Antigravity", exePatterns: []string{"antigravity"}, titleHints: []string{"antigravity"}, supportsMCP: true, priority: 95},
	{appID: "cursor", label: "Cursor", exePatterns: []string{"cursor.exe"}, titleHints: []string{" - cursor", "cursor"}, supportsMCP: true, priority: 90},
	{appID: "claude", label: "Claude", exePatterns: []string{"claude.exe"}, titleHints: []string{"claude"}, supportsMCP: true, priority: 88},
	{appID: "trae", label: "Trae", exePatterns: []string{"trae.exe", "trae cn.exe"}, titleHints: []string{" - trae"}, supportsMCP: true, priority: 86},
	{appID: "windsurf", label: "Windsurf", exePatterns: []string{"windsurf.exe"}, titleHints: []string{" - windsurf"}, supportsMCP: true, priority: 84},
	{appID: "workbuddy", label: "WorkBuddy", exePatterns: []string{"workbuddy", "codebuddy"}, titleHints: []string{"workbuddy", "codebuddy"}, supportsMCP: true, priority: 82},
	{appID: "qoderwork", label: "千问办公 / Qoder", exePatterns: []string{"qoder", "qianwen"}, titleHints: []string{"千问办公", "qoder"}, supportsMCP: true, priority: 80},
	{appID: "cherrystudio", label: "Cherry Studio", exePatterns: []string{"cherry studio", "cherrystudio"}, titleHints: []string{"cherry studio"}, supportsMCP: true, priority: 78},
	{appID: "codex", label: "Codex", exePatterns: []string{"codex.exe"}, titleHints: []string{"codex"}, supportsMCP: true, priority: 76},
	{appID: "doubao", label: "豆包", exePatterns: []string{"doubao"}, titleHints: []string{"豆包"}, supportsMCP: false, priority: 60},
	{appID: "deepseek", label: "DeepSeek", exePatterns: []string{"deepseek"}, titleHints: []string{"deepseek"}, supportsMCP: false, priority: 58},
	{appID: "kimi", label: "Kimi", exePatterns: []string{"kimi"}, titleHints: []string{"kimi"}, supportsMCP: false, priority: 56},
	{appID: "chatgpt", label: "ChatGPT", exePatterns: []string{"chatgpt"}, titleHints: []string{"chatgpt"}, supportsMCP: false, priority: 54},
	{appID: "qianwen_web", label: "通义千问", titleHints: []string{"通义千问", "千问"}, supportsMCP: false, priority: 52, browserOnly: true},
}

func isBrowserProcessName(exeLower string) bool {
	switch exeLower {
	case "chrome.exe", "msedge.exe", "firefox.exe", "brave.exe", "arc.exe", "opera.exe", "vivaldi.exe", "360chrome.exe", "qqbrowser.exe":
		return true
	default:
		return false
	}
}

func classifyAgentWindow(exeBase, title string) (agentMatchRule, bool) {
	exeLower := strings.ToLower(strings.TrimSpace(exeBase))
	titleLower := strings.ToLower(strings.TrimSpace(title))
	if titleLower == "" {
		return agentMatchRule{}, false
	}
	isBrowser := isBrowserProcessName(exeLower)

	// Pass 1: exact / substring executable match (highest precision).
	for _, r := range knownAgentWindowRules {
		if r.browserOnly {
			continue
		}
		for _, pat := range r.exePatterns {
			if pat != "" && (exeLower == pat || strings.Contains(exeLower, pat)) {
				return r, true
			}
		}
	}

	// Pass 2: browser tab or Electron host title match.
	if isBrowser || exeLower == "electron.exe" || exeLower == "webview2.exe" || exeLower == "windowsterminal.exe" {
		for _, r := range knownAgentWindowRules {
			for _, hint := range r.titleHints {
				if hint != "" && strings.Contains(titleLower, hint) {
					return r, true
				}
			}
		}
	}
	return agentMatchRule{}, false
}

func processBaseNameByPID(pid uint32) string {
	h, _, _ := procOpenProcessWD.Call(processQueryLimitedInfo, 0, uintptr(pid))
	if h == 0 {
		return ""
	}
	defer procCloseHandleWD.Call(h)
	buf := make([]uint16, 512)
	size := uint32(len(buf))
	r, _, _ := procQueryFullProcessImageNameWWD.Call(h, 0, uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&size)))
	runtime.KeepAlive(buf)
	if r == 0 || size == 0 {
		return ""
	}
	if int(size) > len(buf) {
		size = uint32(len(buf))
	}
	return filepath.Base(syscall.UTF16ToString(buf[:size]))
}

func windowTitleByHWND(hwnd uintptr) string {
	n, _, _ := procGetWindowTextLengthW.Call(hwnd)
	if n == 0 || n > 512 {
		return ""
	}
	buf := make([]uint16, n+1)
	procGetWindowTextW.Call(hwnd, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
	runtime.KeepAlive(buf)
	return strings.TrimSpace(syscall.UTF16ToString(buf))
}

type scoredAgentWindow struct {
	target   AgentWindowTarget
	priority int
	order    int
}

var (
	enumAgentWindowsMu   sync.Mutex
	enumAgentWindowsOnce sync.Once
	enumAgentWindowsCB   uintptr
	enumAgentSelfPID     uint32
	enumAgentOrder       int
	enumAgentFound       []scoredAgentWindow
)

func getEnumAgentWindowsCallback() uintptr {
	enumAgentWindowsOnce.Do(func() {
		enumAgentWindowsCB = syscall.NewCallback(func(hwnd uintptr, _ uintptr) uintptr {
			vis, _, _ := procIsWindowVisibleWD.Call(hwnd)
			if vis == 0 {
				return 1
			}
			var pid uint32
			procGetWindowThreadProcessIdWD.Call(hwnd, uintptr(unsafe.Pointer(&pid)))
			if pid == 0 || pid == enumAgentSelfPID {
				return 1
			}
			title := windowTitleByHWND(hwnd)
			if title == "" {
				return 1
			}
			exeBase := processBaseNameByPID(pid)
			rule, ok := classifyAgentWindow(exeBase, title)
			if !ok {
				return 1
			}
			enumAgentOrder++
			enumAgentFound = append(enumAgentFound, scoredAgentWindow{
				target: AgentWindowTarget{
					HWND:        hwnd,
					AppID:       rule.appID,
					Label:       rule.label,
					Title:       title,
					ProcessName: exeBase,
					SupportsMCP: rule.supportsMCP,
				},
				priority: rule.priority,
				order:    enumAgentOrder,
			})
			return 1
		})
	})
	return enumAgentWindowsCB
}

// ListRunningAgentWindows detects currently visible AI Agent / Chat AI windows on Windows.
func ListRunningAgentWindows() []AgentWindowTarget {
	enumAgentWindowsMu.Lock()
	enumAgentSelfPID = uint32(os.Getpid())
	enumAgentOrder = 0
	enumAgentFound = enumAgentFound[:0]
	cb := getEnumAgentWindowsCallback()
	procEnumWindowsWD.Call(cb, 0)
	found := append([]scoredAgentWindow(nil), enumAgentFound...)
	enumAgentFound = nil
	enumAgentWindowsMu.Unlock()

	sort.SliceStable(found, func(i, j int) bool {
		if found[i].priority != found[j].priority {
			return found[i].priority > found[j].priority
		}
		return found[i].order < found[j].order
	})

	out := make([]AgentWindowTarget, 0, len(found))
	seenApp := make(map[string]int)
	for _, item := range found {
		seenApp[item.target.AppID]++
		if seenApp[item.target.AppID] > 2 {
			continue // keep at most 2 windows per Agent app to keep context menu tidy
		}
		out = append(out, item.target)
		if len(out) >= 8 {
			break
		}
	}
	return out
}

func focusWindowByHWND(hwnd uintptr) error {
	if hwnd == 0 {
		return errors.New("invalid window handle")
	}
	if iconic, _, _ := procIsIconicWD.Call(hwnd); iconic != 0 {
		procShowWindowWD.Call(hwnd, swRestoreWD)
	}
	fg, _, _ := procGetForegroundWindowWD.Call()
	curTID, _, _ := procGetCurrentThreadIDWD.Call()
	var fgPID, tgtPID uint32
	fgTID, _, _ := procGetWindowThreadProcessIdWD.Call(fg, uintptr(unsafe.Pointer(&fgPID)))
	tgtTID, _, _ := procGetWindowThreadProcessIdWD.Call(hwnd, uintptr(unsafe.Pointer(&tgtPID)))

	attachedFg := false
	attachedTgt := false
	if fgTID != 0 && fgTID != curTID {
		if r, _, _ := procAttachThreadInputWD.Call(curTID, fgTID, 1); r != 0 {
			attachedFg = true
		}
	}
	if tgtTID != 0 && tgtTID != curTID && tgtTID != fgTID {
		if r, _, _ := procAttachThreadInputWD.Call(curTID, tgtTID, 1); r != 0 {
			attachedTgt = true
		}
	}
	procBringWindowToTopWD.Call(hwnd)
	ok, _, _ := procSetForegroundWindowWD.Call(hwnd)
	if attachedTgt {
		procAttachThreadInputWD.Call(curTID, tgtTID, 0)
	}
	if attachedFg {
		procAttachThreadInputWD.Call(curTID, fgTID, 0)
	}
	if ok == 0 {
		// One extra direct attempt without thread attachment
		ok2, _, _ := procSetForegroundWindowWD.Call(hwnd)
		if ok2 == 0 {
			return errors.New("SetForegroundWindow denied by Windows")
		}
	}
	return nil
}
