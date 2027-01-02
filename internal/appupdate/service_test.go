package appupdate

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

type fakeUpdater struct {
	current     string
	state       State
	release     *Release
	checkErr    error
	downloaded  string
	downloadErr error
	downloads   int
}

func (f *fakeUpdater) Check(context.Context) (*Release, error) {
	if f.checkErr != nil {
		return nil, f.checkErr
	}
	if f.release == nil {
		f.state = StateUpToDate
		return nil, nil
	}
	f.state = StateAvailable
	return f.release, nil
}

func (f *fakeUpdater) DownloadAndInstall(context.Context) error {
	f.downloads++
	if f.downloadErr != nil {
		return f.downloadErr
	}
	f.state = StateReady
	return nil
}

func (f *fakeUpdater) DownloadedPath() string { return f.downloaded }
func (f *fakeUpdater) State() State           { return f.state }
func (f *fakeUpdater) CurrentVersion() string { return f.current }

func TestCheckForUpdatesExposesInstallerRelease(t *testing.T) {
	client := &fakeUpdater{
		current: "1.0.0",
		state:   StateIdle,
		release: &Release{
			Version:      "1.1.0",
			Name:         "Fancun 1.1.0",
			Notes:        "修复与改进",
			Verification: &Verification{DigestAlgo: "sha256", Digest: make([]byte, 32)},
			Artifact: Artifact{
				Filename: "FancunSetup-1.1.0-windows-x64.exe",
				Filetype: "exe",
			},
		},
	}
	service := NewService("1.0.0", client, nil)

	result := service.CheckForUpdates()

	if !result.OK || !result.Status.UpdateAvailable || result.Status.AvailableVersion != "1.1.0" {
		t.Fatalf("expected available installer update, got %#v", result)
	}
	if !result.Status.CanInstall || result.Status.ReleaseNotes != "修复与改进" {
		t.Fatalf("expected installable release details, got %#v", result.Status)
	}
}

func TestCheckRejectsInstallerWithoutSHA256Verification(t *testing.T) {
	client := &fakeUpdater{
		current: "1.0.0",
		state:   StateIdle,
		release: &Release{
			Version:  "1.1.0",
			Artifact: Artifact{Filename: "FancunSetup-1.1.0-windows-x64.exe", Filetype: "exe"},
		},
	}

	result := NewService("1.0.0", client, nil).CheckForUpdates()

	if result.OK || result.Status.UpdateAvailable {
		t.Fatalf("unverified installer must be rejected, got %#v", result)
	}
}

func TestRejectedCheckClearsPreviouslyAvailableRelease(t *testing.T) {
	client := &fakeUpdater{
		current: "1.0.0",
		state:   StateIdle,
		release: &Release{
			Version:      "1.1.0",
			Verification: &Verification{DigestAlgo: "sha256", Digest: make([]byte, 32)},
			Artifact:     Artifact{Filename: "FancunSetup-1.1.0-windows-x64.exe", Filetype: "exe"},
		},
	}
	service := NewService("1.0.0", client, nil)
	if result := service.CheckForUpdates(); !result.OK || !result.Status.UpdateAvailable {
		t.Fatalf("initial verified check failed: %#v", result)
	}
	client.release = &Release{
		Version:  "1.2.0",
		Artifact: Artifact{Filename: "FancunSetup-1.2.0-windows-x64.exe", Filetype: "exe"},
	}
	client.state = StateIdle

	result := service.CheckForUpdates()

	if result.OK || result.Status.UpdateAvailable || result.Status.CanInstall {
		t.Fatalf("rejected check retained a stale release: %#v", result)
	}
}

func TestDownloadAndLaunchInstallerUsesVerifiedStagedSetup(t *testing.T) {
	setupPath := filepath.Join(t.TempDir(), "FancunSetup-1.1.0-windows-x64.exe")
	if err := os.WriteFile(setupPath, []byte("setup"), 0o644); err != nil {
		t.Fatal(err)
	}
	client := &fakeUpdater{
		current:    "1.0.0",
		state:      StateIdle,
		downloaded: setupPath,
		release: &Release{
			Version:      "1.1.0",
			Verification: &Verification{DigestAlgo: "sha256", Digest: make([]byte, 32)},
			Artifact:     Artifact{Filename: filepath.Base(setupPath), Filetype: "exe"},
		},
	}
	launched := ""
	service := NewService("1.0.0", client, func(path string) error {
		launched = path
		return nil
	})
	if result := service.CheckForUpdates(); !result.OK {
		t.Fatalf("check update: %#v", result)
	}

	result := service.DownloadAndLaunchInstaller()

	if !result.OK || launched != setupPath {
		t.Fatalf("expected staged setup to launch, got result=%#v launched=%q", result, launched)
	}
	if !result.Status.InstallerLaunched || result.Status.CanInstall {
		t.Fatalf("expected launched status to disable duplicate installs, got %#v", result.Status)
	}
}

func TestSetupAssetMatcherSelectsOnlyWindowsInstaller(t *testing.T) {
	assets := []ReleaseAsset{
		{Name: "fancun-1.1.0-windows-x64.zip"},
		{Name: "SHA256SUMS"},
		{Name: "FancunSetup-1.1.0-linux-amd64.exe"},
		{Name: "FancunSetup-1.1.0-windows-x64.exe"},
	}

	index := setupAssetMatcher(CheckRequest{Platform: "windows", Arch: "amd64"}, assets)

	if index != 3 {
		t.Fatalf("expected Windows setup asset index 3, got %d", index)
	}
	if got := setupAssetMatcher(CheckRequest{Platform: "linux", Arch: "amd64"}, assets); got != -1 {
		t.Fatalf("expected unsupported platform to have no installer, got %d", got)
	}
}

func TestUpdateVersionRequiresSemanticVersion(t *testing.T) {
	for _, version := range []string{"", "dev", "0.0.0-dev", "20260904-color-fix", "not-a-version"} {
		if updateVersionEnabled(version) {
			t.Fatalf("expected %q to disable update checks", version)
		}
	}
	for _, version := range []string{"1.0.0", "v1.2.3", "0.1.0-beta.1"} {
		if !updateVersionEnabled(version) {
			t.Fatalf("expected %q to enable update checks", version)
		}
	}
}

func TestDownloadRejectsUnexpectedStagedExecutable(t *testing.T) {
	badPath := filepath.Join(t.TempDir(), "untrusted.exe")
	if err := os.WriteFile(badPath, []byte("not an installer"), 0o644); err != nil {
		t.Fatal(err)
	}
	client := &fakeUpdater{
		current:    "1.0.0",
		state:      StateIdle,
		downloaded: badPath,
		release: &Release{
			Version:      "1.1.0",
			Verification: &Verification{DigestAlgo: "sha256", Digest: make([]byte, 32)},
			Artifact:     Artifact{Filename: "FancunSetup-1.1.0-windows-x64.exe", Filetype: "exe"},
		},
	}
	launched := false
	service := NewService("1.0.0", client, func(string) error {
		launched = true
		return nil
	})
	if result := service.CheckForUpdates(); !result.OK {
		t.Fatalf("check update: %#v", result)
	}

	result := service.DownloadAndLaunchInstaller()

	if result.OK || launched {
		t.Fatalf("unexpected executable must not launch: result=%#v launched=%t", result, launched)
	}
}

func TestDownloadRejectsInstallerThatDoesNotMatchCheckedRelease(t *testing.T) {
	stagedPath := filepath.Join(t.TempDir(), "FancunSetup-1.2.0-windows-x64.exe")
	if err := os.WriteFile(stagedPath, []byte("setup"), 0o644); err != nil {
		t.Fatal(err)
	}
	client := &fakeUpdater{
		current:    "1.0.0",
		state:      StateIdle,
		downloaded: stagedPath,
		release: &Release{
			Version:      "1.1.0",
			Verification: &Verification{DigestAlgo: "sha256", Digest: make([]byte, 32)},
			Artifact:     Artifact{Filename: "FancunSetup-1.1.0-windows-x64.exe", Filetype: "exe"},
		},
	}
	launched := false
	service := NewService("1.0.0", client, func(string) error {
		launched = true
		return nil
	})
	if result := service.CheckForUpdates(); !result.OK {
		t.Fatalf("check update: %#v", result)
	}

	result := service.DownloadAndLaunchInstaller()

	if result.OK || launched {
		t.Fatalf("mismatched installer must not launch: result=%#v launched=%t", result, launched)
	}
}

func TestConfigureKeepsDevelopmentBuildOffline(t *testing.T) {
	service, err := Configure("dev")
	if err != nil {
		t.Fatal(err)
	}
	if status := service.Status(); status.Enabled || status.CanCheck {
		t.Fatalf("development build must not contact update provider, got %#v", status)
	}
}

func TestConfigureInitializesUpdaterForSemanticVersion(t *testing.T) {
	service, err := Configure("1.0.0")
	if err != nil {
		t.Fatal(err)
	}
	status := service.Status()
	if !status.Enabled || !status.CanCheck || status.State != string(StateIdle) {
		t.Fatalf("expected configured updater, got %#v", status)
	}
}

func TestConcurrentUpdateOperationIsRejected(t *testing.T) {
	client := &fakeUpdater{current: "1.0.0", state: StateIdle}
	service := NewService("1.0.0", client, nil)
	service.operationMu.Lock()
	defer service.operationMu.Unlock()

	result := service.CheckForUpdates()

	if result.OK || result.Status.LastError == "" {
		t.Fatalf("concurrent updater operation should be rejected: %#v", result)
	}
}

func TestInstallStopsWhenPreUpdateCheckpointFails(t *testing.T) {
	client := &fakeUpdater{
		current: "1.0.0",
		state:   StateIdle,
		release: &Release{
			Version:      "1.1.0",
			Verification: &Verification{DigestAlgo: "sha256", Digest: make([]byte, 32)},
			Artifact:     Artifact{Filename: "FancunSetup-1.1.0-windows-x64.exe", Filetype: "exe"},
		},
	}
	service := NewServiceWithPreparation("1.0.0", client, func(string) error {
		return nil
	}, func() error {
		return os.ErrPermission
	})
	if result := service.CheckForUpdates(); !result.OK {
		t.Fatalf("check update: %#v", result)
	}

	result := service.DownloadAndLaunchInstaller()

	if result.OK || client.downloads != 0 {
		t.Fatalf("checkpoint failure must stop before download, got result=%#v downloads=%d", result, client.downloads)
	}
}

func TestDownloadAndLaunchInstallerRejectsConcurrentOperationWithoutTOCTOU(t *testing.T) {
	client := &fakeUpdater{
		current: "1.0.0",
		state:   StateIdle,
		release: &Release{
			Version:      "1.1.0",
			Verification: &Verification{DigestAlgo: "sha256", Digest: make([]byte, 32)},
			Artifact:     Artifact{Filename: "FancunSetup-1.1.0-windows-x64.exe", Filetype: "exe"},
		},
	}
	service := NewService("1.0.0", client, func(string) error { return nil })
	if res := service.CheckForUpdates(); !res.OK {
		t.Fatalf("check failed: %#v", res)
	}
	service.operationMu.Lock()
	defer service.operationMu.Unlock()

	res := service.DownloadAndLaunchInstaller()
	if res.OK || res.Message != "已有更新操作正在进行" {
		t.Fatalf("expected busy rejection under operationMu, got %#v", res)
	}
}

func TestCleanupStaleUpdateDirsRemovesOnlyExpiredStagingDirs(t *testing.T) {
	root := t.TempDir()
	staleDir := filepath.Join(root, "fancun-update-old")
	freshDir := filepath.Join(root, "fancun-update-fresh")
	otherDir := filepath.Join(root, "unrelated-dir")
	for _, dir := range []string{staleDir, freshDir, otherDir} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	oldTime := time.Now().Add(-48 * time.Hour)
	if err := os.Chtimes(staleDir, oldTime, oldTime); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(otherDir, oldTime, oldTime); err != nil {
		t.Fatal(err)
	}

	cleanupStaleUpdateDirs(root, 24*time.Hour, "")

	if _, err := os.Stat(staleDir); !os.IsNotExist(err) {
		t.Fatalf("expected stale fancun-update dir to be removed, err=%v", err)
	}
	if _, err := os.Stat(freshDir); err != nil {
		t.Fatalf("expected fresh fancun-update dir to remain, err=%v", err)
	}
	if _, err := os.Stat(otherDir); err != nil {
		t.Fatalf("expected unrelated dir to remain, err=%v", err)
	}
}
