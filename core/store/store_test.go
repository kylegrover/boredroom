package store_test

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"modernc.org/sqlite"

	"github.com/kylegrover/boredroom/core/ledger"
	"github.com/kylegrover/boredroom/core/store"
)

func open(t *testing.T, path string) *sql.DB {
	t.Helper()
	db, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return db
}

func baseline(t *testing.T, path string) (*sql.DB, []store.Migration) {
	t.Helper()
	db := open(t, path)
	ms, err := store.CoreMigrations()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.Migrate(db, ms, ""); err != nil {
		t.Fatal(err)
	}
	if err := ledger.Append(db, &ledger.Event{Actor: "me", Verb: ledger.Noted, ID: "original"}); err != nil {
		t.Fatal(err)
	}
	return db, ms
}

func TestRefuseUnknownSchema(t *testing.T) {
	for _, tc := range []struct{ name, change string }{
		{"newer", `INSERT INTO schema_migrations VALUES ('core',9999,'future.sql',0)`},
		{"gap", `DELETE FROM schema_migrations WHERE version=1`},
		{"renamed", `UPDATE schema_migrations SET name='other.sql' WHERE version=1`},
		{"unknown owner", `INSERT INTO schema_migrations VALUES ('other',1,'other.sql',0)`},
		{"missing history", `DROP TABLE schema_migrations`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db, ms := baseline(t, ":memory:")
			if _, err := db.Exec(tc.change); err != nil {
				t.Fatal(err)
			}
			dir := t.TempDir()
			if _, err := store.Migrate(db, ms, dir); err == nil || !strings.Contains(err.Error(), "schema") {
				t.Fatalf("expected schema refusal, got %v", err)
			}
			if files, err := os.ReadDir(dir); err != nil || len(files) != 0 {
				t.Fatalf("preflight created backups: %v, %v", files, err)
			}
		})
	}
}

func upgrade(ms []store.Migration, last string) []store.Migration {
	n := ms[len(ms)-1].Version
	return append(ms,
		store.Migration{Owner: "core", Version: n + 1, Name: "first.sql", SQL: `CREATE TABLE upgraded(id INTEGER); INSERT INTO upgraded VALUES (1)`},
		store.Migration{Owner: "core", Version: n + 2, Name: "second.sql", SQL: `ALTER TABLE upgraded ADD COLUMN title TEXT; ` + last})
}

func unchanged(t *testing.T, db *sql.DB, ms []store.Migration) {
	t.Helper()
	var n int
	if err := db.QueryRow(`SELECT count(*) FROM sqlite_schema WHERE name='upgraded'`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("partial DDL: count=%d, err=%v", n, err)
	}
	if err := db.QueryRow(`SELECT count(*) FROM schema_migrations`).Scan(&n); err != nil || n != len(ms) {
		t.Fatalf("partial markers: count=%d, err=%v", n, err)
	}
	if _, err := ledger.Get(db, "original"); err != nil {
		t.Fatal(err)
	}
}

func TestMigrationAtomicAndRecoverable(t *testing.T) {
	path := filepath.Join(t.TempDir(), "instance.db")
	db, ms := baseline(t, path)
	dir := t.TempDir()
	if _, err := store.Migrate(db, upgrade(ms, "INVALID SQL"), dir); err == nil || !strings.Contains(err.Error(), "second.sql") {
		t.Fatalf("expected migration failure, got %v", err)
	}
	unchanged(t, db, ms)
	if n, err := store.Migrate(db, upgrade(ms, "UPDATE upgraded SET title='ok'"), dir); err != nil || n != 2 {
		t.Fatalf("retry applied %d: %v", n, err)
	}
	if _, err := store.Migrate(db, ms, dir); err == nil {
		t.Fatal("old binary accepted newer schema")
	}
	files, err := filepath.Glob(filepath.Join(dir, "pre-migrate-*.db"))
	if err != nil || len(files) != 2 {
		t.Fatalf("expected separate rollback points: %v, %v", files, err)
	}
	for _, file := range files {
		unchanged(t, open(t, file), ms)
	}
}

func TestUpgradeNeedsBackup(t *testing.T) {
	path := filepath.Join(t.TempDir(), "instance.db")
	db, ms := baseline(t, path)
	if _, err := store.Migrate(db, upgrade(ms, ""), path); err == nil {
		t.Fatal("upgraded with unavailable backup directory")
	}
	unchanged(t, db, ms)
}

func TestInterruptedUpgrade(t *testing.T) {
	const stop = 47
	if path := os.Getenv("BOREDROOM_TEST_UPGRADE_DB"); path != "" {
		// Exit from SQLite in the middle of migration two. No Go defers,
		// explicit rollback, or clean connection shutdown can run.
		sqlite.MustRegisterScalarFunction("stop_here", 0, func(*sqlite.FunctionContext, []driver.Value) (driver.Value, error) {
			os.Exit(stop)
			return nil, nil
		})
		ms, err := store.CoreMigrations()
		if err != nil {
			t.Fatal(err)
		}
		_, err = store.Migrate(open(t, path), upgrade(ms, "SELECT stop_here()"), filepath.Dir(path))
		t.Fatalf("never reached interruption: %v", err)
	}
	path := filepath.Join(t.TempDir(), "instance.db")
	db, ms := baseline(t, path)
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestInterruptedUpgrade$")
	cmd.Env = append(os.Environ(), "BOREDROOM_TEST_UPGRADE_DB="+path)
	out, err := cmd.CombinedOutput()
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != stop {
		t.Fatalf("child: %v: %s", err, out)
	}
	unchanged(t, open(t, path), ms)
}
