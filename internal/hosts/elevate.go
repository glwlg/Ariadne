package hosts

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"fancun/internal/elevation"
)

var (
	runasWaitHiddenFn = elevation.RunasWaitHidden
	executablePathFn  = os.Executable
)

// RunElevatedApplyCLI parses arguments passed to the elevated `--apply-hosts` helper
// subprocess (wired by main.go) and applies the verified hosts payload.
//
// Supported forms:
//   - --payload <path> --sha256 <hex> --target <path> [--result <path>]
//   - <payloadPath> <expectedSHA256> <targetPath>
func RunElevatedApplyCLI(args []string) error {
	fs := flag.NewFlagSet("apply-hosts", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	var payloadPath, expectedSHA256, targetPath, resultPath string
	fs.StringVar(&payloadPath, "payload", "", "staged hosts payload file")
	fs.StringVar(&expectedSHA256, "sha256", "", "expected SHA-256 hex digest of payload")
	fs.StringVar(&targetPath, "target", "", "destination hosts file path")
	fs.StringVar(&resultPath, "result", "", "optional result status file")

	if err := fs.Parse(args); err != nil {
		return fmt.Errorf("解析 --apply-hosts 参数失败: %w", err)
	}
	pos := fs.Args()
	if payloadPath == "" && len(pos) >= 1 {
		payloadPath = pos[0]
	}
	if expectedSHA256 == "" && len(pos) >= 2 {
		expectedSHA256 = pos[1]
	}
	if targetPath == "" && len(pos) >= 3 {
		targetPath = pos[2]
	}

	err := RunElevatedApply(payloadPath, expectedSHA256, targetPath)
	if strings.TrimSpace(resultPath) != "" {
		if err != nil {
			_ = os.WriteFile(resultPath, []byte("ERROR: "+err.Error()+"\n"), 0o600)
		} else {
			_ = os.WriteFile(resultPath, []byte("SUCCESS\n"), 0o600)
		}
	}
	return err
}

// RunElevatedApply verifies the staged payload's SHA-256 digest before touching the
// destination hosts file, stages an in-memory safety backup, preserves existing file
// NTFS ACLs/permissions via O_WRONLY|O_TRUNC, preserves Windows CRLF line endings on
// Windows, and best-effort flushes the OS DNS resolver cache.
func RunElevatedApply(payloadPath, expectedSHA256, targetPath string) error {
	payloadPath = strings.TrimSpace(payloadPath)
	expectedSHA256 = strings.ToLower(strings.TrimSpace(expectedSHA256))
	targetPath = strings.TrimSpace(targetPath)

	if payloadPath == "" {
		return fmt.Errorf("缺少待写入 Hosts 临时文件路径")
	}
	if len(expectedSHA256) != 64 {
		return fmt.Errorf("无效的 SHA-256 校验摘要")
	}
	if _, err := hex.DecodeString(expectedSHA256); err != nil {
		return fmt.Errorf("无效的 SHA-256 十六进制摘要: %w", err)
	}
	if targetPath == "" {
		return fmt.Errorf("缺少目标 Hosts 文件路径")
	}
	if !filepath.IsAbs(targetPath) {
		abs, err := filepath.Abs(targetPath)
		if err != nil {
			return fmt.Errorf("无法解析目标 Hosts 路径: %w", err)
		}
		targetPath = abs
	}

	raw, err := os.ReadFile(payloadPath)
	if err != nil {
		return fmt.Errorf("读取待写入 Hosts 内容失败: %w", err)
	}

	actualSum := sha256.Sum256(raw)
	actualHex := hex.EncodeToString(actualSum[:])
	if subtle.ConstantTimeCompare([]byte(actualHex), []byte(expectedSHA256)) != 1 {
		return fmt.Errorf("待写入 Hosts 内容校验失败（SHA-256 不匹配），已拒绝写入")
	}

	data := raw
	if isWindowsTarget() {
		data = []byte(ensureWindowsCRLF(string(raw)))
	}

	if err := writeFilePreservingACLs(targetPath, data); err != nil {
		return err
	}
	_ = FlushDNSCache()
	return nil
}

// writeFilePreservingACLs opens an existing file with O_WRONLY|O_TRUNC so Windows NTFS
// ACLs and Unix file ownership/mode are preserved instead of replaced by temp-file rename.
// A safety copy of the prior contents is staged beforehand and restored on partial write error.
func writeFilePreservingACLs(targetPath string, data []byte) error {
	var prior []byte
	hadPrior := false
	if existing, err := os.ReadFile(targetPath); err == nil {
		prior = existing
		hadPrior = true
	} else if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("写入前读取目标 Hosts 失败: %w", err)
	}

	f, err := os.OpenFile(targetPath, os.O_WRONLY|os.O_TRUNC, 0)
	if errors.Is(err, os.ErrNotExist) {
		f, err = os.OpenFile(targetPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	}
	if err != nil {
		return err
	}

	writeErr := writeAllAndSync(f, data)
	closeErr := f.Close()
	if writeErr != nil || closeErr != nil {
		if hadPrior {
			if rf, rErr := os.OpenFile(targetPath, os.O_WRONLY|os.O_TRUNC, 0); rErr == nil {
				_, _ = rf.Write(prior)
				_ = rf.Sync()
				_ = rf.Close()
			}
		}
		if writeErr != nil {
			return writeErr
		}
		return closeErr
	}
	return nil
}

func writeAllAndSync(f *os.File, data []byte) error {
	if len(data) > 0 {
		n, err := f.Write(data)
		if err != nil {
			return err
		}
		if n != len(data) {
			return io.ErrShortWrite
		}
	}
	return f.Sync()
}

func writeHostsContent(path string, content string) error {
	if strings.TrimSpace(path) == "" {
		return fmt.Errorf("缺少 Hosts 路径")
	}
	if isWindowsTarget() {
		return writeHostsContentElevated(path, content)
	}
	err := writeFilePreservingACLs(path, []byte(content))
	if err != nil && errors.Is(err, os.ErrPermission) {
		return writeHostsContentElevated(path, content)
	}
	return err
}

func writeHostsContentElevated(hostsPath string, content string) error {
	if strings.TrimSpace(hostsPath) == "" {
		return fmt.Errorf("缺少 Hosts 路径")
	}
	exePath, err := executablePathFn()
	if err != nil || strings.TrimSpace(exePath) == "" {
		return fmt.Errorf("无法定位当前可执行文件路径: %w", err)
	}

	payloadStr := content
	if isWindowsTarget() {
		payloadStr = ensureWindowsCRLF(content)
	}
	payloadBytes := []byte(payloadStr)
	sum := sha256.Sum256(payloadBytes)
	sumHex := hex.EncodeToString(sum[:])

	payloadFile, err := os.CreateTemp("", "fancun-hosts-payload-*.tmp")
	if err != nil {
		return err
	}
	payloadPath := payloadFile.Name()
	defer os.Remove(payloadPath)
	_ = payloadFile.Chmod(0o600)
	if _, err := payloadFile.Write(payloadBytes); err != nil {
		_ = payloadFile.Close()
		return err
	}
	if err := payloadFile.Close(); err != nil {
		return err
	}

	resultFile, err := os.CreateTemp("", "fancun-hosts-result-*.tmp")
	if err != nil {
		return err
	}
	resultPath := resultFile.Name()
	defer os.Remove(resultPath)
	_ = resultFile.Chmod(0o600)
	if err := resultFile.Close(); err != nil {
		return err
	}

	args := []string{
		"--apply-hosts",
		"--payload", payloadPath,
		"--sha256", sumHex,
		"--target", hostsPath,
		"--result", resultPath,
	}

	if err := runasWaitHiddenFn(exePath, args); err != nil {
		if detail := readResultError(resultPath); detail != "" {
			return errors.New(detail)
		}
		return err
	}

	if raw, readErr := os.ReadFile(resultPath); readErr == nil {
		res := strings.TrimSpace(strings.TrimPrefix(string(raw), "\ufeff"))
		if strings.HasPrefix(res, "ERROR:") {
			return errors.New(strings.TrimSpace(strings.TrimPrefix(res, "ERROR:")))
		}
	}
	return nil
}

func readResultError(resultPath string) string {
	raw, err := os.ReadFile(resultPath)
	if err != nil {
		return ""
	}
	res := strings.TrimSpace(strings.TrimPrefix(string(raw), "\ufeff"))
	if res == "" || res == "SUCCESS" {
		return ""
	}
	return strings.TrimSpace(strings.TrimPrefix(res, "ERROR:"))
}

func ensureWindowsCRLF(content string) string {
	normalized := strings.ReplaceAll(content, "\r\n", "\n")
	normalized = strings.ReplaceAll(normalized, "\r", "\n")
	return strings.ReplaceAll(normalized, "\n", "\r\n")
}

func isWindowsTarget() bool {
	return runtime.GOOS == "windows" || strings.EqualFold(os.Getenv("OS"), "Windows_NT")
}
