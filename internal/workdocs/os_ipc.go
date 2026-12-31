package workdocs

import (
	"bufio"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const redactCopyIPCFile = "redact_copy_ipc.port"

type redactCopyIPCRequest struct {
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
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return func() {}
	}
	portFile := filepath.Join(s.storageDir, redactCopyIPCFile)
	_ = os.WriteFile(portFile, []byte(ln.Addr().String()), 0o600)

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
		res, err := s.CopyRedactedFilesToClipboard(batch, "right_click")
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
				line, err := bufio.NewReader(c).ReadBytes('\n')
				if err != nil && len(line) == 0 {
					return
				}
				var req redactCopyIPCRequest
				if err := json.Unmarshal(bytesTrimSpace(line), &req); err != nil {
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

// TrySendRedactCopyIPC forwards `--redact-copy` file paths to an already-running instance
// so Explorer multi-select right-clicks batch cleanly without spawning redundant instances.
func TrySendRedactCopyIPC(storageDir string, paths []string) bool {
	if len(paths) == 0 {
		return false
	}
	rawAddr, err := os.ReadFile(filepath.Join(storageDir, redactCopyIPCFile))
	if err != nil {
		return false
	}
	addr := strings.TrimSpace(string(rawAddr))
	if addr == "" {
		return false
	}
	conn, err := net.DialTimeout("tcp", addr, 400*time.Millisecond)
	if err != nil {
		return false
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(2 * time.Second))
	payload, err := json.Marshal(redactCopyIPCRequest{Paths: paths})
	if err != nil {
		return false
	}
	if _, err := conn.Write(append(payload, '\n')); err != nil {
		return false
	}
	line, err := bufio.NewReader(conn).ReadBytes('\n')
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
	svc := NewServiceWithDir(storageDir, ocrProvider)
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
