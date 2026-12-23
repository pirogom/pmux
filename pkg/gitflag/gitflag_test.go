package gitflag

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestLoadSaveAndNormalize(t *testing.T) {
	home := t.TempDir()
	t.Setenv("USERPROFILE", home)
	t.Setenv("HOME", home)

	workDir := filepath.Join(home, "proj-a")
	otherDir := filepath.Join(home, "proj-b")

	// Empty initially.
	got, err := Load(workDir)
	if err != nil {
		t.Fatalf("Load empty: %v", err)
	}
	if len(got) != 0 {
		t.Fatalf("expected empty slice, got %v", got)
	}

	// Save with duplicates and whitespace.
	input := []string{" abc123 ", "def456", "abc123", "", "   "}
	if err := Save(workDir, input); err != nil {
		t.Fatalf("Save: %v", err)
	}

	// Verify file lives under ~/.pmux/git-flags/.
	dir, err := GetDir()
	if err != nil {
		t.Fatalf("GetDir: %v", err)
	}
	if filepath.Base(dir) != "git-flags" {
		t.Fatalf("unexpected dir: %s", dir)
	}
	file, err := getFlagsFile(workDir)
	if err != nil {
		t.Fatalf("getFlagsFile: %v", err)
	}
	if _, err := os.Stat(file); err != nil {
		t.Fatalf("expected flags file to exist at %s: %v", file, err)
	}

	// Reload from same workDir (and uncleaned equivalent path).
	want := []string{"abc123", "def456"}
	got, err = Load(workDir + string(os.PathSeparator) + ".")
	if err != nil {
		t.Fatalf("Load saved: %v", err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}

	// Different project is isolated.
	other, err := Load(otherDir)
	if err != nil {
		t.Fatalf("Load otherDir: %v", err)
	}
	if len(other) != 0 {
		t.Fatalf("expected other project empty, got %v", other)
	}
}

func TestCorruptFileBackup(t *testing.T) {
	home := t.TempDir()
	t.Setenv("USERPROFILE", home)
	t.Setenv("HOME", home)

	workDir := filepath.Join(home, "proj-corrupt")
	file, err := getFlagsFile(workDir)
	if err != nil {
		t.Fatalf("getFlagsFile: %v", err)
	}
	if err := os.WriteFile(file, []byte("{bad json"), 0600); err != nil {
		t.Fatalf("write corrupt file: %v", err)
	}

	got, err := Load(workDir)
	if err != nil {
		t.Fatalf("Load corrupt: %v", err)
	}
	if len(got) != 0 {
		t.Fatalf("expected empty slice on corrupt file, got %v", got)
	}

	matches, err := filepath.Glob(file + ".corrupt-*")
	if err != nil {
		t.Fatalf("glob backups: %v", err)
	}
	if len(matches) != 1 {
		t.Fatalf("expected 1 backup file, got %v", matches)
	}
}
