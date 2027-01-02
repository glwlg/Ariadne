//go:build !windows

package diskradar

import (
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

func TestSafeDeleteNeverHardDeletesOnEXDEV(t *testing.T) {
	tmp := t.TempDir()
	victim := filepath.Join(tmp, "important.dat")
	if err := os.WriteFile(victim, []byte("precious user data"), 0o644); err != nil {
		t.Fatal(err)
	}

	origRename := trashRename
	trashRename = func(_, _ string) error {
		return &os.LinkError{Op: "rename", Old: victim, New: "/other-mount/trash", Err: syscall.EXDEV}
	}
	t.Cleanup(func() { trashRename = origRename })

	err := SafeDeleteToRecycleBin(victim)
	if err == nil {
		t.Fatal("expected SafeDeleteToRecycleBin to return an error on EXDEV")
	}
	if !errors.Is(err, syscall.EXDEV) {
		t.Fatalf("expected error wrapping EXDEV, got %v", err)
	}

	// CRITICAL: File MUST still exist intact on disk — never silently os.RemoveAll'd!
	got, readErr := os.ReadFile(victim)
	if readErr != nil {
		t.Fatalf("CRITICAL: file was deleted despite EXDEV failure: %v", readErr)
	}
	if string(got) != "precious user data" {
		t.Fatalf("unexpected file contents: %q", string(got))
	}
}

func TestRevealInExplorerValidation(t *testing.T) {
	if err := RevealInExplorer(""); err == nil {
		t.Fatal("expected error for empty path")
	}
	tmp := t.TempDir()
	if err := RevealInExplorer(tmp); err != nil {
		t.Fatalf("unexpected error for valid path: %v", err)
	}
}
