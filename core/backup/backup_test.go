package backup

import (
	"bytes"
	"os"
	"path/filepath"
	"sort"
	"testing"
	"time"

	"github.com/kylegrover/boredroom/core/store"
)

func TestDailySnapshotNeverClobbers(t *testing.T) {
	db, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ms, err := store.CoreMigrations()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.Migrate(db, ms, ""); err != nil {
		t.Fatal(err)
	}
	dir, day := t.TempDir(), time.Now()
	path, err := Snapshot(db, dir, day)
	if err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("CREATE TABLE changed (id INTEGER)"); err != nil {
		t.Fatal(err)
	}
	if _, err := Snapshot(db, dir, day); err == nil {
		t.Error("overwrote existing daily snapshot")
	}
	if after, err := os.ReadFile(path); err != nil || !bytes.Equal(before, after) {
		t.Fatalf("lost original snapshot: %v", err)
	}
}

func TestPruneKeepsDailyAndMonthly(t *testing.T) {
	dir := t.TempDir()
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	for d := 0; d < 75; d++ { // Jan 1 to Mar 16
		name := Prefix + start.AddDate(0, 0, d).Format("2006-01-02") + Suffix
		os.WriteFile(filepath.Join(dir, name), []byte("x"), 0o600)
	}
	for _, name := range []string{"notes.txt", "manual-20260102-090000.000000000.db", "pre-migrate-20260102-090000.000000000.db"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("keep me"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := Prune(dir, 14); err != nil {
		t.Fatal(err)
	}
	ents, _ := os.ReadDir(dir)
	var names []string
	for _, e := range ents {
		names = append(names, e.Name())
	}
	sort.Strings(names)
	// 14 newest (Mar 3..16) + Jan 1 + Feb 1 + Mar 1 + three non-daily files.
	if len(names) != 20 {
		t.Fatalf("kept %d files: %v", len(names), names)
	}
	for _, must := range []string{"ledger-2026-01-01.db", "ledger-2026-02-01.db", "ledger-2026-03-01.db", "ledger-2026-03-16.db", "ledger-2026-03-03.db", "notes.txt"} {
		if _, err := os.Stat(filepath.Join(dir, must)); err != nil {
			t.Errorf("%s was removed", must)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "ledger-2026-03-02.db")); err == nil {
		t.Error("ledger-2026-03-02.db should have been pruned")
	}
}
