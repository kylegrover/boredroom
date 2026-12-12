package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kylegrover/boredroom/core/app"
)

func TestBackupRestoreCLI(t *testing.T) {
	root := t.TempDir()
	source, dest := filepath.Join(root, "source"), filepath.Join(root, "restored")
	t.Setenv(app.EnvPrefix()+"DATA", filepath.Join(root, "default"))
	for _, args := range [][]string{
		{"init", "--data", source},
		{"backup", "--data", source},
		{"pack", "add", "../../examples/packs/demo", "--data", source},
		{"backup", "--data", source},
	} {
		if err := run(args); err != nil {
			t.Fatal(err)
		}
	}
	files, err := filepath.Glob(filepath.Join(source, "backups", "manual-*.db"))
	if err != nil || len(files) != 2 {
		t.Fatalf("expected two distinct backups, got %v: %v", files, err)
	}
	snapshot := files[1]
	if err := run([]string{"restore", snapshot}); err == nil || !strings.Contains(err.Error(), "--data") {
		t.Fatalf("expected explicit destination: %v", err)
	}
	if err := run([]string{"restore", snapshot, "--data", source}); err == nil {
		t.Fatal("restored over the original instance")
	}
	if err := run([]string{"restore", "--data", dest, snapshot}); err != nil {
		t.Fatal(err)
	}
	if err := run([]string{"rebuild", "catalog", "--data", dest}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dest, app.DBFile)); err != nil {
		t.Fatal(err)
	}
}
