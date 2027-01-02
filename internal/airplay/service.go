package airplay

import (
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"math/big"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"fancun/internal/contracts"
	"fancun/internal/elevation"
)

const unsupportedPlatformMsg = "当前仅支持 Windows 端 AirPlay 接收"

type Status struct {
	Ready               bool          `json:"ready"`
	ControlReady        bool          `json:"controlReady"`
	UnsupportedPlatform bool          `json:"unsupportedPlatform,omitempty"`
	Running             bool          `json:"running"`
	ReceiverName        string        `json:"receiverName"`
	PIN                 string        `json:"pin"`
	ProcessID           int           `json:"processId"`
	LogPath             string        `json:"logPath"`
	LastError           string        `json:"lastError"`
	Phase               string        `json:"phase"`
	FrameRate           int           `json:"frameRate"`
	Width               int           `json:"width"`
	Height              int           `json:"height"`
	ContentTitle        string        `json:"contentTitle"`
	ClientName          string        `json:"clientName"`
	Control             ControlStatus `json:"control"`
}

type receiverProcess struct {
	cmd      *exec.Cmd
	done     chan struct{}
	stopping bool
	pin      string
	stream   videoEvent
}

type Service struct {
	operations          sync.Mutex
	mu                  sync.Mutex
	runtimeDir          string
	dataDir             string
	defaultName         string
	name                string
	customName          string
	unsupportedPlatform bool
	initError           string
	preferencesError    string
	lastError           string
	process             *receiverProcess
	frameRate           int
	command             func(string, ...string) *exec.Cmd
	elevate             func(string, []string) error
	queryControl        func() (ControlStatus, error)
	controlProcess      *controlProcess
	controlError        string
	job                 *processJob

	handlersMu    sync.Mutex
	nextHandlerID uint64
	handlers      map[uint64]func(Status)
}

func NewService() *Service {
	executable, exeErr := os.Executable()
	configDir, configErr := os.UserConfigDir()
	s := newService(filepath.Join(filepath.Dir(executable), "uxplay"), filepath.Join(configDir, "Fancun", "airplay"))
	s.unsupportedPlatform = runtime.GOOS != "windows"
	if err := errors.Join(exeErr, configErr); err != nil {
		s.initError = err.Error()
	}
	return s
}

func newService(runtimeDir, dataDir string) *Service {
	hostname, err := os.Hostname()
	initError := ""
	if err != nil {
		initError = err.Error()
	}
	defaultName := sanitizeReceiverName("Fancun · " + hostname)
	if defaultName == "" {
		defaultName = "Fancun"
	}
	s := &Service{
		runtimeDir:   runtimeDir,
		dataDir:      dataDir,
		defaultName:  defaultName,
		name:         defaultName,
		initError:    initError,
		command:      exec.Command,
		elevate:      elevation.RunasWait,
		frameRate:    30,
		queryControl: queryControlStatus,
		job:          newProcessJob(),
		handlers:     make(map[uint64]func(Status)),
	}
	if err := s.loadPreferences(); err != nil {
		s.preferencesError = err.Error()
	}
	return s
}

// RegisterStatusHandler subscribes fn to AirPlay state/video/control change notifications.
// Notifications are delivered asynchronously without holding Service locks.
func (s *Service) RegisterStatusHandler(fn func(Status)) (unregister func()) {
	if fn == nil {
		return func() {}
	}
	s.handlersMu.Lock()
	s.nextHandlerID++
	id := s.nextHandlerID
	if s.handlers == nil {
		s.handlers = make(map[uint64]func(Status))
	}
	s.handlers[id] = fn
	s.handlersMu.Unlock()
	return func() {
		s.handlersMu.Lock()
		delete(s.handlers, id)
		s.handlersMu.Unlock()
	}
}

func (s *Service) notifyStatusChange() {
	s.handlersMu.Lock()
	if len(s.handlers) == 0 {
		s.handlersMu.Unlock()
		return
	}
	cbs := make([]func(Status), 0, len(s.handlers))
	for _, fn := range s.handlers {
		cbs = append(cbs, fn)
	}
	s.handlersMu.Unlock()

	go func() {
		status := s.Status()
		for _, fn := range cbs {
			fn(status)
		}
	}()
}

func (s *Service) Status() Status {
	s.mu.Lock()
	unsupported := s.unsupportedPlatform
	info, err := os.Stat(filepath.Join(s.runtimeDir, "uxplay.exe"))
	status := Status{
		Ready:               !unsupported && s.initError == "" && s.preferencesError == "" && err == nil && !info.IsDir(),
		UnsupportedPlatform: unsupported,
		ReceiverName:        s.name,
		LogPath:             filepath.Join(s.dataDir, "uxplay.log"),
		LastError:           s.lastError,
		Phase:               "stopped",
		FrameRate:           s.frameRate,
	}
	controlInfo, controlErr := os.Stat(s.controlExecutable())
	status.ControlReady = !unsupported && controlErr == nil && !controlInfo.IsDir()
	if s.initError != "" {
		status.LastError = s.initError
	}
	if s.preferencesError != "" {
		status.LastError = s.preferencesError
	}
	if p := s.process; p != nil {
		status.Running = true
		status.PIN = p.pin
		if p.cmd != nil && p.cmd.Process != nil {
			status.ProcessID = p.cmd.Process.Pid
		}
		status.Phase = p.stream.Phase
		status.Width, status.Height = p.stream.Width, p.stream.Height
		status.ContentTitle, status.ClientName = p.stream.Title, p.stream.Client
	}
	s.mu.Unlock()
	status.Control = s.controlStatus(status.ControlReady)
	return status
}

func (s *Service) Execute(command string) contracts.ActionResult {
	trimmed := strings.TrimSpace(command)
	lower := strings.ToLower(trimmed)
	switch lower {
	case "start":
		return s.Start()
	case "stop":
		return s.Stop()
	case "control":
		return s.OpenControl()
	case "fps 30":
		return s.SetFrameRate(30)
	case "fps 60":
		return s.SetFrameRate(60)
	case "status":
		status := s.Status()
		if status.UnsupportedPlatform {
			return contracts.ActionResult{Message: unsupportedPlatformMsg}
		}
		if status.Running {
			return contracts.ActionResult{OK: true, Message: fmt.Sprintf("%s：%s，配对码 %s", status.StateLabel(), status.ReceiverName, status.PIN)}
		}
		if status.LastError != "" {
			return contracts.ActionResult{Message: "投屏已停止：" + status.LastError}
		}
		if !status.Ready {
			return contracts.ActionResult{Message: "投屏组件缺失，请重新安装 Fancun。"}
		}
		return contracts.ActionResult{OK: true, Message: "投屏接收服务未启动"}
	case "firewall":
		status := s.Status()
		if status.UnsupportedPlatform {
			return contracts.ActionResult{Message: unsupportedPlatformMsg}
		}
		if !status.Ready {
			return contracts.ActionResult{Message: "投屏组件缺失，请重新安装 Fancun。"}
		}
		path := strings.ReplaceAll(filepath.Join(s.runtimeDir, "uxplay.exe"), "'", "''")
		script := "$ErrorActionPreference='Stop'; " +
			"$rule=Get-NetFirewallRule -Name 'Fancun-UxPlay' -ErrorAction SilentlyContinue; " +
			"if ($rule) { $rule | Remove-NetFirewallRule }; " +
			"New-NetFirewallRule -Name 'Fancun-UxPlay' -DisplayName 'Fancun iPhone 投屏' " +
			"-Direction Inbound -Action Allow -Enabled True -Profile Private -RemoteAddress LocalSubnet -Program '" + path + "' | Out-Null"
		if err := s.elevate("powershell.exe", []string{"-NoProfile", "-NonInteractive", "-WindowStyle", "Hidden", "-Command", script}); err != nil {
			return contracts.ActionResult{Message: "允许局域网投屏失败：" + err.Error()}
		}
		return contracts.ActionResult{OK: true, Message: "已允许专用网络内的设备投屏"}
	default:
		return contracts.ActionResult{Message: "未知投屏命令"}
	}
}

func (s *Service) Start() contracts.ActionResult {
	s.operations.Lock()
	defer s.operations.Unlock()
	return s.startLocked()
}

func (s *Service) startLocked() contracts.ActionResult {
	status := s.Status()
	if status.UnsupportedPlatform {
		return contracts.ActionResult{Message: unsupportedPlatformMsg}
	}
	if status.Running {
		return contracts.ActionResult{OK: true, Message: "接收服务已在运行，配对码 " + status.PIN}
	}
	if !status.Ready {
		if status.LastError != "" {
			return contracts.ActionResult{Message: "启动投屏失败：" + status.LastError}
		}
		return contracts.ActionResult{Message: "投屏组件缺失，请重新安装 Fancun。"}
	}
	if err := os.MkdirAll(s.dataDir, 0o700); err != nil {
		return s.startFailure(err)
	}
	// UTF-8 config avoids MinGW's Windows command-line code page for receiver names.
	configPath := filepath.Join(s.dataDir, "receiver.conf")
	if err := os.WriteFile(configPath, []byte(formatReceiverConfig(status.ReceiverName)), 0o600); err != nil {
		return s.startFailure(err)
	}
	number, err := rand.Int(rand.Reader, big.NewInt(9000))
	if err != nil {
		return s.startFailure(err)
	}
	pin := fmt.Sprintf("%04d", number.Int64()+1000)
	logWriter, err := newCappedLogWriter(status.LogPath, maxLogFileBytes)
	if err != nil {
		return s.startFailure(err)
	}
	cmd := s.command(filepath.Join(s.runtimeDir, "uxplay.exe"),
		"-rc", "receiver.conf", "-nh", "-pin", pin,
		"-vs", "d3d11videosink fullscreen-toggle-mode=none", "-as", "wasapisink", "-nofreeze",
		"-fps", fmt.Sprint(status.FrameRate))
	cmd.Dir = s.dataDir
	cmd.Env = s.environment()
	p := &receiverProcess{cmd: cmd, done: make(chan struct{}), pin: pin, stream: videoEvent{Phase: "waiting"}}
	events := &videoEventWriter{accept: func(event videoEvent) {
		s.acceptVideoEvent(p, event)
	}}
	cmd.Stdout, cmd.Stderr = io.MultiWriter(logWriter, events), logWriter
	hideConsole(cmd)
	if err := cmd.Start(); err != nil {
		_ = logWriter.Close()
		return s.startFailure(err)
	}
	if cmd.Process != nil {
		_ = s.job.Assign(cmd.Process.Pid)
	}
	s.mu.Lock()
	s.lastError = ""
	s.process = p
	s.mu.Unlock()
	s.notifyStatusChange()

	go func() {
		err := cmd.Wait()
		_ = logWriter.Close()
		s.mu.Lock()
		if !p.stopping {
			s.lastError = "UxPlay 已退出"
			if err != nil {
				s.lastError += "：" + err.Error()
			}
		}
		if s.process == p {
			s.process = nil
		}
		close(p.done)
		s.mu.Unlock()
		s.notifyStatusChange()
	}()
	// Catch missing DLLs and startup failures before reporting that the process is running.
	select {
	case <-p.done:
		return contracts.ActionResult{Message: s.Status().LastError + "，请查看投屏日志。"}
	case <-time.After(time.Second):
		return contracts.ActionResult{OK: true, Message: "接收服务已启动，配对码 " + pin + "；在 iPhone「屏幕镜像」中选择 " + status.ReceiverName}
	}
}

func (s *Service) acceptVideoEvent(p *receiverProcess, event videoEvent) {
	s.mu.Lock()
	if s.process != p {
		s.mu.Unlock()
		return
	}
	connected := event.Phase == "mirroring" && p.stream.Phase != "mirroring"
	changed := p.stream != event
	p.stream = event
	s.mu.Unlock()
	if changed {
		s.notifyStatusChange()
	}
	if connected {
		// Do not block UxPlay's output pipe while starting Bluetooth.
		go func() {
			s.operations.Lock()
			defer s.operations.Unlock()
			s.mu.Lock()
			active := s.process == p && !p.stopping && p.stream.Phase == "mirroring"
			s.mu.Unlock()
			if active {
				s.startControlLocked(true)
			}
		}()
	}
}

func (s *Service) Stop() contracts.ActionResult {
	s.operations.Lock()
	defer s.operations.Unlock()
	return s.stopLocked()
}

func (s *Service) stopLocked() contracts.ActionResult {
	receiverRes := s.stopReceiverLocked()
	controlErr := s.stopControlLocked()
	s.notifyStatusChange()
	if !receiverRes.OK {
		return receiverRes
	}
	if controlErr != nil {
		return contracts.ActionResult{Message: "投屏已停止，但停止手机控制组件失败：" + controlErr.Error()}
	}
	return contracts.ActionResult{OK: true, Message: "投屏接收服务已停止"}
}

func (s *Service) stopReceiverLocked() contracts.ActionResult {
	s.mu.Lock()
	p := s.process
	if p == nil {
		s.mu.Unlock()
		return contracts.ActionResult{OK: true, Message: "投屏接收服务已停止"}
	}
	p.stopping = true
	s.mu.Unlock()

	if err := gracefulStopProcess(p.cmd, p.done, defaultGracefulStopDelay); err != nil {
		s.mu.Lock()
		p.stopping = false
		s.mu.Unlock()
		return contracts.ActionResult{Message: "停止投屏失败：" + err.Error()}
	}
	return contracts.ActionResult{OK: true, Message: "投屏接收服务已停止"}
}

func (s *Service) startFailure(err error) contracts.ActionResult {
	s.mu.Lock()
	s.lastError = err.Error()
	s.mu.Unlock()
	s.notifyStatusChange()
	return contracts.ActionResult{Message: "启动投屏失败：" + err.Error()}
}

func (s *Service) environment() []string {
	environment := os.Environ()
	// Keep GStreamer discovery and its cache inside the packaged runtime and user data.
	for key, value := range map[string]string{
		"PATH":                       s.runtimeDir + string(os.PathListSeparator) + os.Getenv("PATH"),
		"GST_PLUGIN_SYSTEM_PATH_1_0": filepath.Join(s.runtimeDir, "lib", "gstreamer-1.0"),
		"GST_PLUGIN_PATH_1_0":        "",
		"GST_PLUGIN_PATH":            "",
		"GST_PLUGIN_SCANNER_1_0":     filepath.Join(s.runtimeDir, "libexec", "gstreamer-1.0", "gst-plugin-scanner.exe"),
		"GST_REGISTRY_1_0":           filepath.Join(s.dataDir, "gstreamer-registry.bin"),
	} {
		prefix := key + "="
		env := environment[:0]
		for _, item := range environment {
			if !strings.EqualFold(strings.SplitN(item, "=", 2)[0], key) {
				env = append(env, item)
			}
		}
		environment = append(env, prefix+value)
	}
	return environment
}

func (s *Service) Logs() (string, error) {
	text, err := readLogTail(s.Status().LogPath, 64*1024)
	if os.IsNotExist(err) {
		return "", nil
	}
	return text, err
}

func ReadLog(path string) (string, error) {
	return readLogTail(path, 4096)
}

func readLogTail(path string, limit int64) (string, error) {
	file, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return "", err
	}
	if limit <= 0 {
		limit = 4096
	}
	if info.Size() > limit {
		if _, err := file.Seek(-limit, io.SeekEnd); err != nil {
			return "", err
		}
	}
	raw, err := io.ReadAll(io.LimitReader(file, limit))
	return strings.ToValidUTF8(string(raw), ""), err
}

func sanitizeReceiverName(raw string) string {
	cleaned := strings.Map(func(r rune) rune {
		if r == '\r' || r == '\n' || r == '\t' {
			return ' '
		}
		if r < 0x20 || r == 0x7f {
			return -1
		}
		return r
	}, raw)
	fields := strings.Fields(cleaned)
	return strings.Join(fields, " ")
}

func formatReceiverConfig(name string) string {
	clean := sanitizeReceiverName(name)
	if clean == "" {
		clean = "Fancun"
	}
	escaped := strings.ReplaceAll(clean, `\`, `\\`)
	escaped = strings.ReplaceAll(escaped, `"`, `\"`)
	return fmt.Sprintf("n \"%s\"\n", escaped)
}
