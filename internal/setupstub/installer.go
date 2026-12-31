package setupstub

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

const (
	ActionInstall            = "install"
	ActionUninstall          = "uninstall"
	ActionUninstallScheduled = "uninstall_scheduled"
	ActionCancelled             = "cancelled"
	processStopTimeout          = 10 * time.Second
	processStopPollInterval     = 200 * time.Millisecond
	defaultKeepPreviousInstalls = 2
)

type Options struct {
	ProductName              string
	DisplayName              string
	Version                  string
	Args                     []string
	UpdateDir                string
	KeepTemp                 bool
	DisableFileSearchService bool
	DisableNotepadShellAssoc bool
}

func (o Options) effectiveDisplayName() string {
	if s := strings.TrimSpace(o.DisplayName); s != "" {
		return s
	}
	if s := strings.TrimSpace(o.ProductName); s != "" {
		return s
	}
	return "Fancun"
}

type Result struct {
	Action     string
	InstallDir string
	UIHandled  bool
}

type ParsedArgs struct {
	Quiet       bool
	InstallArgs []string
	UpdateDir   string
}

type commandOptions struct {
	Uninstall                bool
	Synchronous              bool
	RemoveUserData           bool
	CreateDesktopShortcut    bool
	AutoStart                bool
	LaunchAfterInstall       bool
	InstallFileSearchService bool
	SkipProcessStop          bool
	SkipServiceChanges       bool
	ElevatedInstallRetry     bool
	KeepPreviousBackups      int
	InstallDir               string
	StartMenuDir             string
	DesktopDir               string
	FileSearchServiceCommand string
	FileSearchServiceExePath string
	FileSearchSettingsConfig string
	RoamingBase              string
	LocalBase                string
	PicturesBase             string
}

var (
	processElevatedFn  = processElevated
	elevateInstallFn   = runElevatedInstallerInstall
	launchAppFn        = launchInstalledApp
	setAutostartFn             = setAutostart
	cleanupAutostartFn         = cleanupAutostart
	registerNotepadShellAssocFn = registerNotepadShellAssoc
	cleanupNotepadShellAssocFn  = cleanupNotepadShellAssoc
)

type installReceipt struct {
	ProductName    string                 `json:"productName"`
	Version        string                 `json:"version"`
	InstalledAt    string                 `json:"installedAt"`
	InstallDir     string                 `json:"installDir"`
	ExePath        string                 `json:"exePath"`
	IconPath       string                 `json:"iconPath"`
	InstallerPath  string                 `json:"installerPath"`
	Shortcuts      []string               `json:"shortcuts"`
	InstallOptions *receiptInstallOptions `json:"installOptions,omitempty"`
}

type receiptInstallOptions struct {
	CreateStartMenuShortcut  bool `json:"createStartMenuShortcut"`
	CreateDesktopShortcut    bool `json:"createDesktopShortcut"`
	InstallFileSearchService bool `json:"installFileSearchService"`
	AutoStart                bool `json:"autoStart"`
}

func ParseArgs(args []string) ParsedArgs {
	parsed := ParsedArgs{}
	for index := 0; index < len(args); index++ {
		arg := args[index]
		switch strings.ToLower(strings.TrimSpace(arg)) {
		case "--quiet", "-quiet", "/quiet", "--silent", "-silent", "/silent":
			parsed.Quiet = true
		case "--update-from":
			if index+1 >= len(args) {
				parsed.InstallArgs = append(parsed.InstallArgs, arg)
				continue
			}
			index++
			parsed.UpdateDir = strings.TrimSpace(args[index])
		default:
			parsed.InstallArgs = append(parsed.InstallArgs, arg)
		}
	}
	return parsed
}

// HasFlag reports whether any of targets (case-insensitive, ignoring leading '-'/'/')
// appears in args.
func HasFlag(args []string, targets ...string) bool {
	norm := func(s string) string {
		s = strings.TrimSpace(strings.ToLower(s))
		s = strings.TrimLeft(s, "-/")
		if eq := strings.IndexByte(s, '='); eq >= 0 {
			s = s[:eq]
		}
		return s
	}
	for _, a := range args {
		na := norm(a)
		for _, t := range targets {
			if na == norm(t) {
				return true
			}
		}
	}
	return false
}

func Run(payload []byte, options Options) (Result, error) {
	if options.ProductName == "" {
		options.ProductName = "Fancun"
	}
	if options.Version == "" {
		options.Version = "dev"
	}

	command, err := parseCommandOptions(options.Args)
	if err != nil {
		return Result{}, err
	}
	if options.DisableFileSearchService {
		command.InstallFileSearchService = false
		command.SkipServiceChanges = true
	}
	if command.Uninstall {
		return uninstall(options, command)
	}
	if command.FileSearchServiceCommand != "" {
		return runFileSearchServiceCommand(options.ProductName, command.FileSearchServiceCommand, command.FileSearchServiceExePath, command.FileSearchSettingsConfig)
	}
	if command.InstallFileSearchService && !command.SkipServiceChanges && !command.ElevatedInstallRetry && !processElevatedFn() {
		resolved := resolveUserInstallContext(options.ProductName, command)
		if resolved.StartMenuDir == "" {
			return Result{}, errors.New("无法确定开始菜单目录，安装未完成")
		}
		elevated := resolved
		elevated.ElevatedInstallRetry = true
		elevated.LaunchAfterInstall = false
		if err := elevateInstallFn(elevated); err != nil {
			return Result{}, err
		}
		return finishElevatedInstallInCaller(options, resolved)
	}
	if len(payload) == 0 {
		return Result{}, errors.New("installer payload is empty")
	}

	tempDir, err := os.MkdirTemp("", "fancun-setup-*")
	if err != nil {
		return Result{}, fmt.Errorf("create setup temp dir: %w", err)
	}
	if !options.KeepTemp {
		defer os.RemoveAll(tempDir)
	}

	packageRoot, err := ExtractPayload(payload, tempDir, options.ProductName)
	if err != nil {
		return Result{}, err
	}
	return install(packageRoot, options, command)
}

func parseCommandOptions(args []string) (commandOptions, error) {
	command := commandOptions{
		CreateDesktopShortcut:    true,
		AutoStart:                true,
		InstallFileSearchService: true,
		KeepPreviousBackups:      defaultKeepPreviousInstalls,
	}
	var ignored bool
	var noShortcuts bool
	var createStartMenuShortcut bool
	var noStartMenuShortcut bool
	var noDesktopShortcut bool
	var noAutostart bool
	var noFileSearchService bool
	flags := flag.NewFlagSet("fancun-setup", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	for _, name := range []string{"uninstall", "Uninstall"} {
		flags.BoolVar(&command.Uninstall, name, false, "")
	}
	for _, name := range []string{"synchronous", "Synchronous"} {
		flags.BoolVar(&command.Synchronous, name, false, "")
	}
	for _, name := range []string{"remove-user-data", "RemoveUserData"} {
		flags.BoolVar(&command.RemoveUserData, name, false, "")
	}
	for _, name := range []string{"no-shortcuts", "NoShortcuts"} {
		flags.BoolVar(&noShortcuts, name, false, "")
	}
	for _, name := range []string{"create-start-menu-shortcut", "CreateStartMenuShortcut"} {
		flags.BoolVar(&createStartMenuShortcut, name, true, "")
	}
	for _, name := range []string{"no-start-menu-shortcut", "NoStartMenuShortcut"} {
		flags.BoolVar(&noStartMenuShortcut, name, false, "")
	}
	for _, name := range []string{"create-desktop-shortcut", "CreateDesktopShortcut"} {
		flags.BoolVar(&command.CreateDesktopShortcut, name, true, "")
	}
	for _, name := range []string{"no-desktop-shortcut", "NoDesktopShortcut"} {
		flags.BoolVar(&noDesktopShortcut, name, false, "")
	}
	for _, name := range []string{"autostart", "AutoStart"} {
		flags.BoolVar(&command.AutoStart, name, true, "")
	}
	for _, name := range []string{"no-autostart", "NoAutoStart"} {
		flags.BoolVar(&noAutostart, name, false, "")
	}
	for _, name := range []string{"launch-after-install", "LaunchAfterInstall"} {
		flags.BoolVar(&command.LaunchAfterInstall, name, false, "")
	}
	for _, name := range []string{"install-file-search-service", "InstallFileSearchService"} {
		flags.BoolVar(&command.InstallFileSearchService, name, true, "")
	}
	for _, name := range []string{"no-file-search-service", "NoFileSearchService"} {
		flags.BoolVar(&noFileSearchService, name, false, "")
	}
	for _, name := range []string{"skip-process-stop", "SkipProcessStop"} {
		flags.BoolVar(&command.SkipProcessStop, name, false, "")
	}
	for _, name := range []string{"skip-service-changes", "SkipServiceChanges"} {
		flags.BoolVar(&command.SkipServiceChanges, name, false, "")
	}
	for _, name := range []string{"elevated-install-retry", "ElevatedInstallRetry"} {
		flags.BoolVar(&command.ElevatedInstallRetry, name, false, "")
	}
	for _, name := range []string{"keep-previous-backups", "KeepPreviousBackups"} {
		flags.IntVar(&command.KeepPreviousBackups, name, defaultKeepPreviousInstalls, "")
	}
	for _, name := range []string{"install-dir", "InstallDir"} {
		flags.StringVar(&command.InstallDir, name, "", "")
	}
	for _, name := range []string{"start-menu-dir", "StartMenuDir"} {
		flags.StringVar(&command.StartMenuDir, name, "", "")
	}
	for _, name := range []string{"desktop-dir", "DesktopDir"} {
		flags.StringVar(&command.DesktopDir, name, "", "")
	}
	for _, name := range []string{"file-search-service-command", "FileSearchServiceCommand"} {
		flags.StringVar(&command.FileSearchServiceCommand, name, "", "")
	}
	for _, name := range []string{"file-search-service-exe", "FileSearchServiceExe"} {
		flags.StringVar(&command.FileSearchServiceExePath, name, "", "")
	}
	for _, name := range []string{"settings-config", "SettingsConfig"} {
		flags.StringVar(&command.FileSearchSettingsConfig, name, "", "")
	}
	for _, name := range []string{"roaming-base", "RoamingBase"} {
		flags.StringVar(&command.RoamingBase, name, "", "")
	}
	for _, name := range []string{"local-base", "LocalBase"} {
		flags.StringVar(&command.LocalBase, name, "", "")
	}
	for _, name := range []string{"pictures-base", "PicturesBase"} {
		flags.StringVar(&command.PicturesBase, name, "", "")
	}
	for _, name := range []string{"Force", "force", "SkipLegacyCheck", "skip-legacy-check"} {
		flags.BoolVar(&ignored, name, false, "")
	}
	if err := flags.Parse(args); err != nil {
		return commandOptions{}, err
	}
	if flags.NArg() > 0 {
		return commandOptions{}, fmt.Errorf("unexpected installer arguments: %s", strings.Join(flags.Args(), " "))
	}
	if noStartMenuShortcut || !createStartMenuShortcut {
		return commandOptions{}, errors.New("开始菜单入口为必需项；如不需要桌面快捷方式，请使用 --no-desktop-shortcut")
	}
	// Keep legacy automation discoverable: --no-shortcuts now only skips the desktop link.
	if noShortcuts || noDesktopShortcut {
		command.CreateDesktopShortcut = false
	}
	if noAutostart {
		command.AutoStart = false
	}
	if noFileSearchService {
		command.InstallFileSearchService = false
	}
	if command.KeepPreviousBackups < 0 {
		command.KeepPreviousBackups = 0
	}
	return command, nil
}

func install(packageRoot string, options Options, command commandOptions) (Result, error) {
	appSource := filepath.Join(packageRoot, "app")
	if info, err := os.Stat(filepath.Join(appSource, strings.ToLower(options.ProductName)+".exe")); err != nil || info.IsDir() {
		return Result{}, fmt.Errorf("installer payload is missing app/%s.exe", strings.ToLower(options.ProductName))
	}

	installDir := firstNonEmpty(command.InstallDir, defaultInstallDir(options.ProductName))
	startMenuDir := firstNonEmpty(command.StartMenuDir, defaultStartMenuDir())
	if startMenuDir == "" {
		return Result{}, errors.New("无法确定开始菜单目录，安装未完成")
	}
	if !command.SkipServiceChanges {
		if err := removeFileSearchService(options.ProductName, filepath.Join(installDir, strings.ToLower(options.ProductName)+".exe")); err != nil {
			return Result{}, err
		}
	}
	if !command.SkipProcessStop {
		if err := stopProductProcesses(options.ProductName); err != nil {
			return Result{}, err
		}
	}
	if err := rotateExistingInstall(installDir, options.ProductName); err != nil {
		if shouldRetryInstallElevated(command, err) {
			return retryInstallElevated(options, command, installDir)
		}
		return Result{}, err
	}
	if err := os.MkdirAll(installDir, 0o755); err != nil {
		return Result{}, err
	}
	if err := copyDir(appSource, installDir); err != nil {
		return Result{}, err
	}

	// Prefer the lightweight payload-free <ProductName>Uninstall.exe bundled in app/
	// so the install directory never stores a ~245 MB copy of the full setup installer.
	// Fall back to copying the running setup EXE only for legacy/synthetic payloads.
	installerPath := filepath.Join(installDir, options.ProductName+"Uninstall.exe")
	if info, err := os.Stat(installerPath); err != nil || info.IsDir() {
		installerPath = filepath.Join(installDir, options.ProductName+"Setup.exe")
		if err := copyCurrentExecutable(installerPath); err != nil {
			return Result{}, err
		}
	}

	exePath := filepath.Join(installDir, strings.ToLower(options.ProductName)+".exe")
	iconPath := filepath.Join(installDir, "logo.ico")
	displayName := options.effectiveDisplayName()
	startShortcut := filepath.Join(startMenuDir, displayName+".lnk")
	if err := createShortcut(exePath, startShortcut, iconPath, ""); err != nil {
		return Result{}, err
	}
	uninstallShortcut := filepath.Join(startMenuDir, "Uninstall "+displayName+".lnk")
	if err := createShortcut(installerPath, uninstallShortcut, iconPath, "--uninstall"); err != nil {
		return Result{}, err
	}
	shortcuts := []string{startShortcut, uninstallShortcut}
	if command.CreateDesktopShortcut {
		desktopDir := firstNonEmpty(command.DesktopDir, defaultDesktopDir())
		if desktopDir != "" {
			desktopShortcut := filepath.Join(desktopDir, displayName+".lnk")
			if err := createShortcut(exePath, desktopShortcut, iconPath, ""); err != nil {
				return Result{}, err
			}
			shortcuts = append(shortcuts, desktopShortcut)
		}
	}
	refreshShell()

	receipt := installReceipt{
		ProductName:   options.ProductName,
		Version:       options.Version,
		InstalledAt:   time.Now().UTC().Format(time.RFC3339Nano),
		InstallDir:    installDir,
		ExePath:       exePath,
		IconPath:      iconPath,
		InstallerPath: installerPath,
		Shortcuts:     shortcuts,
		InstallOptions: &receiptInstallOptions{
			CreateStartMenuShortcut:  true,
			CreateDesktopShortcut:    command.CreateDesktopShortcut,
			InstallFileSearchService: command.InstallFileSearchService,
			AutoStart:                command.AutoStart,
		},
	}
	if err := writeReceipt(filepath.Join(installDir, "install_receipt.json"), receipt); err != nil {
		return Result{}, err
	}
	prunePreviousInstalls(installDir, options.ProductName, command.KeepPreviousBackups)
	if !command.ElevatedInstallRetry {
		if err := applyUserAutostart(options.ProductName, exePath, command); err != nil {
			return Result{}, err
		}
		if !options.DisableNotepadShellAssoc {
			registerNotepadShellAssocFn(options.ProductName, exePath, iconPath)
		}
	}
	if command.InstallFileSearchService && !command.SkipServiceChanges {
		if err := installFileSearchService(options.ProductName, exePath, command.FileSearchSettingsConfig); err != nil {
			return Result{}, err
		}
	}
	if command.LaunchAfterInstall && !command.ElevatedInstallRetry {
		_ = launchAppFn(exePath)
	}
	return Result{Action: ActionInstall, InstallDir: installDir}, nil
}

func uninstall(options Options, command commandOptions) (Result, error) {
	installDir := firstNonEmpty(command.InstallDir, detectInstallDir(options.ProductName))
	if installDir == "" {
		installDir = defaultInstallDir(options.ProductName)
	}
	if executableInside(installDir) && !command.Synchronous {
		if err := scheduleUninstallFromTemp(options, command, installDir); err != nil {
			return Result{}, err
		}
		return Result{Action: ActionUninstallScheduled, InstallDir: installDir}, nil
	}

	receipt := readReceipt(filepath.Join(installDir, "install_receipt.json"))
	if !command.SkipServiceChanges {
		if err := removeFileSearchService(options.ProductName, firstNonEmpty(receipt.ExePath, filepath.Join(installDir, strings.ToLower(options.ProductName)+".exe"))); err != nil {
			return Result{}, err
		}
	}
	if !command.SkipProcessStop {
		if err := stopProductProcesses(options.ProductName); err != nil {
			return Result{}, err
		}
	}
	removeShortcuts(receipt)
	cleanupAutostart(options.ProductName)
	if !options.DisableNotepadShellAssoc {
		cleanupNotepadShellAssocFn(options.ProductName)
	}
	if command.RemoveUserData {
		removeUserData(options.ProductName)
	}
	if err := os.RemoveAll(installDir); err != nil {
		return Result{}, err
	}
	refreshShell()
	if command.Synchronous {
		if exe, err := os.Executable(); err == nil && sameOrInside(exe, os.TempDir()) {
			scheduleTempFileCleanup(exe)
		}
	}
	return Result{Action: ActionUninstall, InstallDir: installDir}, nil
}

func ExtractPayload(payload []byte, targetDir string, productName string) (string, error) {
	reader, err := zip.NewReader(bytes.NewReader(payload), int64(len(payload)))
	if err != nil {
		return "", fmt.Errorf("open installer payload: %w", err)
	}

	cleanTargetDir, err := filepath.Abs(targetDir)
	if err != nil {
		return "", err
	}

	var appExe string
	for _, item := range reader.File {
		entryName, err := cleanZipEntryName(item.Name)
		if err != nil {
			return "", err
		}
		if item.FileInfo().IsDir() {
			continue
		}

		targetPath := filepath.Join(cleanTargetDir, entryName)
		if !sameOrInside(targetPath, cleanTargetDir) {
			return "", fmt.Errorf("refusing to extract zip entry outside target: %s", item.Name)
		}
		if err := os.MkdirAll(filepath.Dir(targetPath), 0o755); err != nil {
			return "", err
		}
		if err := extractZipFile(item, targetPath); err != nil {
			return "", err
		}

		parts := strings.Split(filepath.ToSlash(entryName), "/")
		if len(parts) >= 3 && strings.EqualFold(parts[len(parts)-2], "app") && strings.EqualFold(parts[len(parts)-1], productName+".exe") {
			appExe = targetPath
		}
	}

	if appExe == "" {
		return "", fmt.Errorf("installer payload is missing app/%s.exe", strings.ToLower(productName))
	}
	return filepath.Clean(filepath.Join(filepath.Dir(appExe), "..")), nil
}

func cleanZipEntryName(name string) (string, error) {
	normalized := strings.ReplaceAll(name, "\\", "/")
	if path.IsAbs(normalized) {
		return "", fmt.Errorf("refusing absolute zip entry: %s", name)
	}
	clean := path.Clean(normalized)
	if clean == "." || clean == ".." || strings.HasPrefix(clean, "../") {
		return "", fmt.Errorf("refusing unsafe zip entry: %s", name)
	}

	native := filepath.Clean(filepath.FromSlash(clean))
	if filepath.IsAbs(native) || filepath.VolumeName(native) != "" || native == ".." || strings.HasPrefix(native, ".."+string(os.PathSeparator)) {
		return "", fmt.Errorf("refusing unsafe zip entry: %s", name)
	}
	return native, nil
}

func extractZipFile(item *zip.File, targetPath string) error {
	source, err := item.Open()
	if err != nil {
		return err
	}
	defer source.Close()

	mode := item.Mode()
	if mode == 0 {
		mode = 0o644
	}
	target, err := os.OpenFile(targetPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, mode)
	if err != nil {
		return err
	}
	defer target.Close()

	_, err = io.Copy(target, source)
	return err
}

func rotateExistingInstall(installDir string, productName string) error {
	info, err := os.Stat(installDir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return fmt.Errorf("install path exists and is not a directory: %s", installDir)
	}
	parent := filepath.Dir(installDir)
	stamp := time.Now().Format("20060102-150405")
	for index := 0; index < 20; index++ {
		name := productName + ".previous-" + stamp
		if index > 0 {
			name = fmt.Sprintf("%s.previous-%s-%02d", productName, stamp, index)
		}
		target := filepath.Join(parent, name)
		if _, err := os.Stat(target); errors.Is(err, os.ErrNotExist) {
			return os.Rename(installDir, target)
		}
	}
	return fmt.Errorf("could not choose previous install directory for %s", installDir)
}

// prunePreviousInstalls removes older <ProductName>.previous-* sibling backup
// directories, retaining only the newest keep backups. Best-effort so a locked
// legacy backup never fails an already-completed install.
func prunePreviousInstalls(installDir string, productName string, keep int) {
	if strings.TrimSpace(installDir) == "" || strings.TrimSpace(productName) == "" {
		return
	}
	if keep < 0 {
		keep = 0
	}
	cleanInstall := filepath.Clean(installDir)
	parent := filepath.Dir(cleanInstall)
	activeBase := filepath.Base(cleanInstall)
	prefix := strings.ToLower(productName + ".previous-")

	entries, err := os.ReadDir(parent)
	if err != nil {
		return
	}
	type backupDir struct {
		name    string
		modTime time.Time
	}
	var backups []backupDir
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		name := entry.Name()
		if strings.EqualFold(name, activeBase) {
			continue
		}
		lower := strings.ToLower(name)
		if !strings.HasPrefix(lower, prefix) || len(lower) <= len(prefix) {
			continue
		}
		var mt time.Time
		if info, err := entry.Info(); err == nil {
			mt = info.ModTime()
		}
		backups = append(backups, backupDir{name: name, modTime: mt})
	}
	if len(backups) <= keep {
		return
	}
	// Sort newest-first by timestamped directory name descending (ModTime tie-breaker).
	sort.Slice(backups, func(i, j int) bool {
		li := strings.ToLower(backups[i].name)
		lj := strings.ToLower(backups[j].name)
		if li != lj {
			return li > lj
		}
		return backups[i].modTime.After(backups[j].modTime)
	})
	for _, old := range backups[keep:] {
		_ = os.RemoveAll(filepath.Join(parent, old.name))
	}
}

func shouldRetryInstallElevated(command commandOptions, err error) bool {
	if command.ElevatedInstallRetry || err == nil {
		return false
	}
	message := strings.ToLower(err.Error())
	return strings.Contains(message, "access is denied") ||
		strings.Contains(message, "permission denied") ||
		strings.Contains(message, "拒绝访问")
}

func retryInstallElevated(options Options, command commandOptions, installDir string) (Result, error) {
	resolved := resolveUserInstallContext(options.ProductName, command)
	resolved.InstallDir = installDir
	elevated := resolved
	elevated.ElevatedInstallRetry = true
	elevated.LaunchAfterInstall = false
	if err := elevateInstallFn(elevated); err != nil {
		return Result{}, fmt.Errorf("安装程序需要关闭正在运行的 %s: %w", options.ProductName, err)
	}
	return finishElevatedInstallInCaller(options, resolved)
}

func resolveUserInstallContext(productName string, command commandOptions) commandOptions {
	resolved := command
	resolved.InstallDir = firstNonEmpty(resolved.InstallDir, defaultInstallDir(productName))
	resolved.StartMenuDir = firstNonEmpty(resolved.StartMenuDir, defaultStartMenuDir())
	if strings.TrimSpace(resolved.DesktopDir) == "" {
		resolved.DesktopDir = defaultDesktopDir()
	}
	resolved.RoamingBase = firstNonEmpty(resolved.RoamingBase, defaultRoamingBase())
	resolved.LocalBase = firstNonEmpty(resolved.LocalBase, defaultLocalBase())
	resolved.PicturesBase = firstNonEmpty(resolved.PicturesBase, defaultPicturesBase())
	if strings.TrimSpace(resolved.FileSearchSettingsConfig) == "" && resolved.RoamingBase != "" {
		resolved.FileSearchSettingsConfig = filepath.Join(resolved.RoamingBase, productName, "config.json")
	}
	return resolved
}

func finishElevatedInstallInCaller(options Options, command commandOptions) (Result, error) {
	installDir := firstNonEmpty(command.InstallDir, defaultInstallDir(options.ProductName))
	exePath := filepath.Join(installDir, strings.ToLower(options.ProductName)+".exe")
	if err := applyUserAutostart(options.ProductName, exePath, command); err != nil {
		return Result{}, err
	}
	if command.LaunchAfterInstall {
		_ = launchAppFn(exePath)
	}
	return Result{Action: ActionInstall, InstallDir: installDir}, nil
}

func applyUserAutostart(productName string, exePath string, command commandOptions) error {
	if command.AutoStart {
		if err := setAutostartFn(productName, exePath); err != nil {
			return err
		}
	} else {
		cleanupAutostartFn(productName)
	}
	return nil
}

func copyDir(source string, target string) error {
	return filepath.WalkDir(source, func(path string, entry os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		rel, err := filepath.Rel(source, path)
		if err != nil {
			return err
		}
		targetPath := filepath.Join(target, rel)
		if entry.IsDir() {
			return os.MkdirAll(targetPath, 0o755)
		}
		return copyFile(path, targetPath)
	})
}

func copyCurrentExecutable(target string) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	return copyFile(exe, target)
}

func copyFile(source string, target string) error {
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		return err
	}
	input, err := os.Open(source)
	if err != nil {
		return err
	}
	defer input.Close()
	output, err := os.Create(target)
	if err != nil {
		return err
	}
	defer output.Close()
	_, err = io.Copy(output, input)
	return err
}

func writeReceipt(path string, receipt installReceipt) error {
	raw, err := json.MarshalIndent(receipt, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, append(raw, '\n'), 0o644)
}

func readReceipt(path string) installReceipt {
	raw, err := os.ReadFile(path)
	if err != nil {
		return installReceipt{}
	}
	var receipt installReceipt
	if err := json.Unmarshal(raw, &receipt); err != nil {
		return installReceipt{}
	}
	return receipt
}

func removeShortcuts(receipt installReceipt) {
	seen := map[string]bool{}
	for _, shortcut := range receipt.Shortcuts {
		removeShortcut(shortcut, seen)
	}
}

func removeShortcut(path string, seen map[string]bool) {
	if path == "" {
		return
	}
	clean, err := filepath.Abs(path)
	if err != nil {
		clean = path
	}
	key := strings.ToLower(clean)
	if seen[key] {
		return
	}
	seen[key] = true
	_ = os.Remove(path)
}

func scheduleUninstallFromTemp(options Options, command commandOptions, installDir string) error {
	tempExe := filepath.Join(os.TempDir(), fmt.Sprintf("%sUninstall-%d.exe", options.ProductName, time.Now().UnixNano()))
	if err := copyCurrentExecutable(tempExe); err != nil {
		return err
	}
	args := []string{"--uninstall", "--synchronous", "--quiet", "-InstallDir", installDir}
	if command.RemoveUserData {
		args = append(args, "--remove-user-data")
	}
	if command.SkipProcessStop {
		args = append(args, "--skip-process-stop")
	}
	if command.StartMenuDir != "" {
		args = append(args, "-StartMenuDir", command.StartMenuDir)
	}
	if command.DesktopDir != "" {
		args = append(args, "-DesktopDir", command.DesktopDir)
	}
	cmd := exec.Command(tempExe, args...)
	configureCommand(cmd)
	return cmd.Start()
}

func executableInside(root string) bool {
	exe, err := os.Executable()
	if err != nil || root == "" {
		return false
	}
	return sameOrInside(exe, root)
}

func detectInstallDir(productName string) string {
	exe, err := os.Executable()
	if err == nil {
		dir := filepath.Dir(exe)
		if _, statErr := os.Stat(filepath.Join(dir, strings.ToLower(productName)+".exe")); statErr == nil {
			return dir
		}
	}
	return defaultInstallDir(productName)
}

func defaultInstallDir(productName string) string {
	base := os.Getenv("LOCALAPPDATA")
	if base == "" {
		if dir, err := os.UserCacheDir(); err == nil {
			base = dir
		}
	}
	if base == "" {
		return filepath.Join(os.TempDir(), productName)
	}
	return filepath.Join(base, "Programs", productName)
}

func defaultStartMenuDir() string {
	appData := os.Getenv("APPDATA")
	if appData == "" {
		return ""
	}
	return filepath.Join(appData, "Microsoft", "Windows", "Start Menu", "Programs")
}

func defaultDesktopDir() string {
	profile := os.Getenv("USERPROFILE")
	if profile == "" {
		return ""
	}
	return filepath.Join(profile, "Desktop")
}

func defaultRoamingBase() string {
	if roaming := os.Getenv("APPDATA"); strings.TrimSpace(roaming) != "" {
		return roaming
	}
	if dir, err := os.UserConfigDir(); err == nil {
		return dir
	}
	return ""
}

func defaultLocalBase() string {
	if local := os.Getenv("LOCALAPPDATA"); strings.TrimSpace(local) != "" {
		return local
	}
	if dir, err := os.UserCacheDir(); err == nil {
		return dir
	}
	return ""
}

func defaultPicturesBase() string {
	if profile := os.Getenv("USERPROFILE"); strings.TrimSpace(profile) != "" {
		return filepath.Join(profile, "Pictures")
	}
	if home, err := os.UserHomeDir(); err == nil && strings.TrimSpace(home) != "" {
		return filepath.Join(home, "Pictures")
	}
	return ""
}

func removeUserData(productName string) {
	if appData := os.Getenv("APPDATA"); appData != "" {
		_ = os.RemoveAll(filepath.Join(appData, productName))
	}
	if localAppData := os.Getenv("LOCALAPPDATA"); localAppData != "" {
		_ = os.RemoveAll(filepath.Join(localAppData, productName))
	}
}

func stopProductProcesses(productName string) error {
	for _, imageName := range productProcessImageNames(productName) {
		if err := stopProcess(imageName); err != nil {
			return err
		}
	}
	return nil
}

func productProcessImageNames(productName string) []string {
	productName = strings.TrimSpace(productName)
	if productName == "" {
		productName = "Fancun"
	}
	return []string{
		strings.ToLower(productName) + ".exe",
		productName + ".CaptureHost.exe",
		productName + ".iPhoneControl.exe",
	}
}

func stopProcess(imageName string) error {
	imageName = strings.TrimSpace(imageName)
	if imageName == "" {
		return nil
	}
	cmd := exec.Command("taskkill.exe", "/IM", imageName, "/F", "/T")
	configureCommand(cmd)
	_ = cmd.Run()
	return waitForProcessExit(imageName, processStopTimeout)
}

func waitForProcessExit(imageName string, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	var lastErr error
	for {
		running, err := processImageRunning(imageName)
		if err == nil && !running {
			return nil
		}
		if err != nil {
			lastErr = err
		}
		if time.Now().After(deadline) {
			if lastErr != nil {
				return fmt.Errorf("确认 %s 是否已退出失败: %w", imageName, lastErr)
			}
			return fmt.Errorf("%s 仍在运行，请先退出后重试", imageName)
		}
		time.Sleep(processStopPollInterval)
	}
}

func processImageRunning(imageName string) (bool, error) {
	cmd := exec.Command("tasklist.exe", "/FI", "IMAGENAME eq "+imageName, "/NH")
	configureCommand(cmd)
	raw, err := cmd.Output()
	if err != nil {
		return false, err
	}
	return processListContainsImage(string(raw), imageName), nil
}

func processListContainsImage(output string, imageName string) bool {
	imageName = strings.ToLower(strings.TrimSpace(imageName))
	if imageName == "" {
		return false
	}
	for _, line := range strings.Split(output, "\n") {
		fields := strings.Fields(strings.TrimSpace(line))
		if len(fields) > 0 && strings.EqualFold(fields[0], imageName) {
			return true
		}
	}
	return strings.Contains(strings.ToLower(output), imageName)
}

func launchInstalledApp(exePath string) error {
	cmd := exec.Command(exePath)
	cmd.Dir = filepath.Dir(exePath)
	return cmd.Start()
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return value
		}
	}
	return ""
}

func sameOrInside(path string, root string) bool {
	cleanPath, err := filepath.Abs(path)
	if err != nil {
		return false
	}
	cleanRoot, err := filepath.Abs(root)
	if err != nil {
		return false
	}
	if strings.EqualFold(cleanPath, cleanRoot) {
		return true
	}
	relative, err := filepath.Rel(cleanRoot, cleanPath)
	return err == nil && relative != "." && relative != ".." && !strings.HasPrefix(relative, ".."+string(os.PathSeparator))
}
