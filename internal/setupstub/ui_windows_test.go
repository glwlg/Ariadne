//go:build windows

package setupstub

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestInteractiveSelectionArgsEnableFileSearchService(t *testing.T) {
	args := interactiveInstallSelection{
		InstallDir:               `C:\Apps\Fancun`,
		CreateDesktopShortcut:    true,
		InstallFileSearchService: true,
		AutoStart:                true,
	}.args()

	joined := " " + strings.Join(args, " ") + " "
	if !strings.Contains(joined, " --install-file-search-service ") {
		t.Fatalf("checked file search service should be passed explicitly: %#v", args)
	}
	if strings.Contains(joined, " --no-file-search-service ") {
		t.Fatalf("checked file search service should not pass disable flag: %#v", args)
	}
	if !strings.Contains(joined, " --autostart ") {
		t.Fatalf("checked autostart should be passed explicitly: %#v", args)
	}
	if strings.Contains(joined, " --no-autostart ") {
		t.Fatalf("checked autostart should not pass disable flag: %#v", args)
	}
}

func TestInteractiveSelectionArgsDisableDefaultAutostart(t *testing.T) {
	args := interactiveInstallSelection{
		InstallDir:            `C:\Apps\Fancun`,
		CreateDesktopShortcut: true,
	}.args()

	joined := " " + strings.Join(args, " ") + " "
	if !strings.Contains(joined, " --no-autostart ") {
		t.Fatalf("unchecked autostart should pass disable flag: %#v", args)
	}
	if strings.Contains(joined, " --autostart ") {
		t.Fatalf("unchecked autostart should not pass enable flag: %#v", args)
	}
}

func TestElevatedInstallArgsPreserveFileSearchServiceChoice(t *testing.T) {
	args := elevatedInstallArgs(commandOptions{
		InstallDir:               `C:\Apps\Fancun`,
		InstallFileSearchService: true,
		FileSearchSettingsConfig: `C:\Users\luwei\AppData\Roaming\Fancun\config.json`,
	})

	joined := " " + strings.Join(args, " ") + " "
	if !strings.Contains(joined, " --install-file-search-service ") {
		t.Fatalf("elevated retry should preserve file search service choice: %#v", args)
	}
	if strings.Contains(joined, " --no-file-search-service ") {
		t.Fatalf("elevated retry should not disable selected file search service: %#v", args)
	}
	if !strings.Contains(joined, ` --settings-config C:\Users\luwei\AppData\Roaming\Fancun\config.json `) {
		t.Fatalf("elevated retry should preserve settings config path: %#v", args)
	}
	argsWithBases := elevatedInstallArgs(commandOptions{
		InstallDir:         `C:\Apps\Fancun`,
		RoamingBase:        `C:\Users\luwei\AppData\Roaming`,
		LocalBase:          `C:\Users\luwei\AppData\Local`,
		PicturesBase:       `C:\Users\luwei\Pictures`,
		LaunchAfterInstall: false,
	})
	joinedWithBases := " " + strings.Join(argsWithBases, " ") + " "
	for _, want := range []string{
		` --roaming-base C:\Users\luwei\AppData\Roaming `,
		` --local-base C:\Users\luwei\AppData\Local `,
		` --pictures-base C:\Users\luwei\Pictures `,
	} {
		if !strings.Contains(joinedWithBases, want) {
			t.Fatalf("elevated args missing %q: %#v", want, argsWithBases)
		}
	}
	if strings.Contains(joinedWithBases, " --launch-after-install ") {
		t.Fatalf("elevated helper args must not include --launch-after-install: %#v", argsWithBases)
	}
}

func TestUpdateSelectionPreservesRecordedInstallOptions(t *testing.T) {
	installDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(installDir, "fancun.exe"), []byte("exe"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := writeReceipt(filepath.Join(installDir, "install_receipt.json"), installReceipt{
		ProductName: "Fancun",
		InstallDir:  installDir,
		InstallOptions: &receiptInstallOptions{
			CreateStartMenuShortcut:  false,
			CreateDesktopShortcut:    false,
			InstallFileSearchService: false,
			AutoStart:                false,
		},
	}); err != nil {
		t.Fatal(err)
	}

	selection := initialInteractiveSelection(Options{ProductName: "Fancun", UpdateDir: installDir})

	if selection.InstallDir != installDir || selection.CreateDesktopShortcut || selection.InstallFileSearchService || selection.AutoStart {
		t.Fatalf("update selection did not preserve recorded options: %#v", selection)
	}
	if _, err := parseCommandOptions(selection.args()); err != nil {
		t.Fatalf("an old disabled Start Menu choice must not disable it on upgrade: %v", err)
	}
	if !selection.LaunchAfterInstall {
		t.Fatal("interactive update should launch the refreshed application")
	}
}

func TestInstallerColorAndDPIScalingHelpers(t *testing.T) {
	if got := rgbColor(0xB8, 0x64, 0x17); got != 0x001764B8 {
		t.Fatalf("rgbColor BGR layout mismatch: got 0x%08x", got)
	}
	w := &installerWindow{dpi: 144} // 150% DPI
	if got := w.s(100); got != 150 {
		t.Fatalf("expected 150%% DPI scale of 100 to be 150, got %d", got)
	}
	w96 := &installerWindow{dpi: 96}
	if got := w96.s(100); got != 100 {
		t.Fatalf("expected 100%% DPI scale of 100 to be 100, got %d", got)
	}
	installOnly := interactiveInstallSelection{
		InstallDir:            `C:\Apps\FancunWorkDocs`,
		CreateDesktopShortcut: true,
		AutoStart:             true,
		LaunchAfterInstall:    true,
	}.installOnlyArgs()
	joined := " " + strings.Join(installOnly, " ") + " "
	if strings.Contains(joined, " --launch-after-install ") {
		t.Fatalf("installOnlyArgs must defer launch until completion UI: %#v", installOnly)
	}
	if highlights := installerFeatureHighlights(true); len(highlights) != 3 {
		t.Fatalf("expected 3 standalone highlights, got %d", len(highlights))
	}
	if agree := installerAgreementContent("方寸工作文档", "FancunWorkDocs"); !strings.Contains(agree, "%APPDATA%\\FancunWorkDocs") {
		t.Fatalf("agreement must document isolated APPDATA path: %q", agree)
	}
}
