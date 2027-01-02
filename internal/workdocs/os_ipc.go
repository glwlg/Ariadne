package workdocs

import (
	"bufio"
	"crypto/subtle"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const (
	redactCopyIPCFile    = "redact_copy_ipc.port"
	maxRedactIPCLineSize = 1 << 20 // 1 MiB cap against memory exhaustion
)

type redactCopyIPCInfo struct {
	Addr  string `json:"addr"`
	Token string `json:"token"`
}

type redactCopyIPCRequest struct {
	Token string   `json:"token"`
	Paths []string `json:"paths"`
}

type redactCopyIPCResponse struct {
	OK      bool   `json:"ok"`
	Summary string `json:"summary,omitempty"`
	Error   string `json:"error,omitempty"`
}

// StartRedactCopyIPCServer starts a local-only (127.0.0.1 ephemeral port) IPC listener
// that aggregates multi-selected Explorer right-click invocations (`--redact-copy "%1"`)
// arriving within a 180ms window into a single CF_HDROP clipboard batch so all selected
// files paste together cleanly into browser AI chat inputs.
func (s *Service) StartRedactCopyIPCServer(onReceipt func(ok bool, summary string)) func() {
	return s.StartRedactCopyIPCServerWithProgress(nil, nil, onReceipt)
}

// StartRedactCopyIPCServerWithProgress starts the Explorer right-click IPC listener with
// optional start & real-time progress callbacks for live status overlays.
func (s *Service) StartRedactCopyIPCServerWithProgress(
	onStart func(paths []string),
	onProgress RedactProgressFunc,
	onReceipt func(ok bool, summary string),
) func() {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return func() {}
	}
	ipcToken := randomHex(24)
	portFile := filepath.Join(s.storageDir, redactCopyIPCFile)
	if infoRaw, mErr := json.Marshal(redactCopyIPCInfo{Addr: ln.Addr().String(), Token: ipcToken}); mErr == nil {
		_ = os.WriteFile(portFile, infoRaw, 0o600)
	}

	var (
		mu      sync.Mutex
		pending []string
		timer   *time.Timer
		closed  bool
	)

	flush := func() {
		mu.Lock()
		batch := pending
		pending = nil
		timer = nil
		mu.Unlock()
		if len(batch) == 0 {
			return
		}
		if onStart != nil {
			onStart(batch)
		}
		res, err := s.CopyRedactedFilesToClipboardWithProgress(batch, "right_click", onProgress)
		if err != nil {
			if onReceipt != nil {
				onReceipt(false, "脱敏拦截: "+err.Error())
			}
			return
		}
		if onReceipt != nil {
			onReceipt(true, res.FormatReceiptSummary())
		}
	}

	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				_ = c.SetDeadline(time.Now().Add(3 * time.Second))
				line, err := bufio.NewReader(io.LimitReader(c, maxRedactIPCLineSize)).ReadBytes('\n')
				if err != nil && len(line) == 0 {
					return
				}
				var req redactCopyIPCRequest
				if err := json.Unmarshal(bytesTrimSpace(line), &req); err != nil {
					return
				}
				if len(req.Token) != len(ipcToken) || subtle.ConstantTimeCompare([]byte(req.Token), []byte(ipcToken)) != 1 {
					resp, _ := json.Marshal(redactCopyIPCResponse{OK: false, Error: "unauthorized"})
					_, _ = c.Write(append(resp, '\n'))
					return
				}
				mu.Lock()
				if !closed {
					for _, p := range req.Paths {
						p = strings.TrimSpace(p)
						if p != "" {
							pending = append(pending, p)
						}
					}
					if timer != nil {
						timer.Stop()
					}
					timer = time.AfterFunc(180*time.Millisecond, flush)
				}
				mu.Unlock()
				resp, _ := json.Marshal(redactCopyIPCResponse{OK: true, Summary: "queued"})
				_, _ = c.Write(append(resp, '\n'))
			}(conn)
		}
	}()

	return func() {
		mu.Lock()
		closed = true
		if timer != nil {
			timer.Stop()
		}
		mu.Unlock()
		_ = ln.Close()
		_ = os.Remove(portFile)
	}
}

func bytesTrimSpace(b []byte) []byte {
	return []byte(strings.TrimSpace(string(b)))
}

func readRedactCopyIPCInfo(storageDir string) (redactCopyIPCInfo, bool) {
	raw, err := os.ReadFile(filepath.Join(storageDir, redactCopyIPCFile))
	if err != nil {
		return redactCopyIPCInfo{}, false
	}
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" {
		return redactCopyIPCInfo{}, false
	}
	var info redactCopyIPCInfo
	if err := json.Unmarshal([]byte(trimmed), &info); err == nil && strings.TrimSpace(info.Addr) != "" {
		return info, true
	}
	return redactCopyIPCInfo{Addr: trimmed}, true
}

// TrySendRedactCopyIPC forwards `--redact-copy` file paths to an already-running instance
// so Explorer multi-select right-clicks batch cleanly without spawning redundant instances.
func TrySendRedactCopyIPC(storageDir string, paths []string) bool {
	if len(paths) == 0 {
		return false
	}
	info, ok := readRedactCopyIPCInfo(storageDir)
	if !ok || strings.TrimSpace(info.Addr) == "" {
		return false
	}
	conn, err := net.DialTimeout("tcp", strings.TrimSpace(info.Addr), 400*time.Millisecond)
	if err != nil {
		return false
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(2 * time.Second))
	payload, err := json.Marshal(redactCopyIPCRequest{Token: info.Token, Paths: paths})
	if err != nil {
		return false
	}
	if _, err := conn.Write(append(payload, '\n')); err != nil {
		return false
	}
	line, err := bufio.NewReader(io.LimitReader(conn, maxRedactIPCLineSize)).ReadBytes('\n')
	if err != nil && len(line) == 0 {
		return false
	}
	var resp redactCopyIPCResponse
	if err := json.Unmarshal(bytesTrimSpace(line), &resp); err != nil {
		return false
	}
	return resp.OK
}

// RunCLIFileRedactCopy executes headless single-shot `--redact-copy` when no GUI instance
// is running (or forwards via IPC to the active instance first).
func RunCLIFileRedactCopy(storageDir string, ocrProvider OCRProvider, imgRedactor ImageRedactorFunc, paths []string) (string, error) {
	if TrySendRedactCopyIPC(storageDir, paths) {
		return "已交由运行中的方寸安全工作台批量脱敏并写入剪贴板", nil
	}
	svc := NewServiceHeadless(storageDir, ocrProvider)
	defer svc.Close()
	if imgRedactor != nil {
		svc.SetImageRedactor(imgRedactor)
	}
	res, err := svc.CopyRedactedFilesToClipboard(paths, "right_click")
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("方寸安全脱敏完成：%s", res.FormatReceiptSummary()), nil
}
