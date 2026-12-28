package notepad

import (
	"os"
	"path/filepath"
	"testing"
)

func TestExtractOpenFileArgsHandlesFlagPositionalAndIgnoresInternalFlags(t *testing.T) {
	dir := t.TempDir()
	f1 := filepath.Join(dir, "script.py")
	f2 := filepath.Join(dir, "notes.txt")
	if err := os.WriteFile(f1, []byte("print(1)\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(f2, []byte("hello\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	got := ExtractOpenFileArgs([]string{"--hidden", "--open-notepad", f1, "notes.txt", "--restart-wait-pid", "1234"}, dir)
	if len(got) != 2 || got[0] != f1 || got[1] != f2 {
		t.Fatalf("unexpected extracted files: %#v", got)
	}

	if got := ExtractOpenFileArgs([]string{"--hidden"}, dir); len(got) != 0 {
		t.Fatalf("expected no files for --hidden launch, got %#v", got)
	}
	if got := ExtractOpenFileArgs([]string{"filesearch-service", f1}, dir); len(got) != 0 {
		t.Fatalf("expected no files for service subcommand, got %#v", got)
	}
	if got := ExtractOpenFileArgs([]string{dir}, ""); len(got) != 0 {
		t.Fatalf("expected directories to be ignored, got %#v", got)
	}
}
