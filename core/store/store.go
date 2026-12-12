// Package store opens the SQLite database and runs schema migrations.
package store

import (
	"database/sql"
	"embed"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	_ "modernc.org/sqlite" // pure-Go SQLite driver
)

//go:embed migrations/*.sql
var coreMigrations embed.FS

// Open opens (and creates) the database at path with the pragmas the engine
// relies on: WAL, foreign keys and a busy timeout.
func Open(path string) (*sql.DB, error) {
	if path != ":memory:" {
		if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
			return nil, err
		}
	}
	dsn := "file:" + path + "?_pragma=foreign_keys(1)&_pragma=busy_timeout(10000)&_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)"
	if path == ":memory:" {
		dsn = "file::memory:?_pragma=foreign_keys(1)"
	}
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	// One learner, one writer: a single connection keeps writes serialised
	// and makes an in-memory database behave like a file.
	db.SetMaxOpenConns(1)
	if err := checkFormat(db); err != nil {
		db.Close()
		return nil, err
	}
	return db, nil
}

// SQLite's application ID identifies this file format; schema migrations
// version it. Only stamp an empty database, never adopt an unknown ledger.
func checkFormat(db *sql.DB) error {
	const appID = 0x42524f4d // BROM
	var id int
	if err := db.QueryRow("PRAGMA application_id").Scan(&id); err != nil {
		return err
	}
	if id == appID {
		return nil
	}
	var empty bool
	if err := db.QueryRow("SELECT NOT EXISTS (SELECT 1 FROM sqlite_schema)").Scan(&empty); err != nil {
		return err
	}
	if id != 0 || !empty {
		return fmt.Errorf("unsupported database format; use --data with a fresh folder and re-import your packs")
	}
	_, err := db.Exec(fmt.Sprintf("PRAGMA application_id = %d", appID))
	return err
}

// Migration is one forward-only schema step.
type Migration struct {
	Owner   string // "core" or a plugin id
	Version int
	Name    string
	SQL     string
}

// CoreMigrations returns the engine's own migrations in order.
func CoreMigrations() ([]Migration, error) {
	return LoadMigrations("core", coreMigrations, "migrations")
}

// LoadMigrations reads files named NNNN_name.sql from dir in fsys.
func LoadMigrations(owner string, fsys fs.FS, dir string) ([]Migration, error) {
	entries, err := fs.ReadDir(fsys, dir)
	if err != nil {
		return nil, err
	}
	var out []Migration
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".sql") {
			continue
		}
		num, _, ok := strings.Cut(e.Name(), "_")
		v, err := strconv.Atoi(num)
		if !ok || err != nil {
			return nil, fmt.Errorf("migration %s: name must start with a number", e.Name())
		}
		b, err := fs.ReadFile(fsys, dir+"/"+e.Name())
		if err != nil {
			return nil, err
		}
		out = append(out, Migration{Owner: owner, Version: v, Name: e.Name(), SQL: string(b)})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Version < out[j].Version })
	return out, nil
}

// Pending lists the migrations not yet applied.
func Pending(db *sql.DB, ms []Migration) ([]Migration, error) {
	if _, err := db.Exec(`CREATE TABLE IF NOT EXISTS schema_migrations (
		owner TEXT NOT NULL, version INTEGER NOT NULL, name TEXT NOT NULL,
		applied_at INTEGER NOT NULL, PRIMARY KEY (owner, version))`); err != nil {
		return nil, err
	}
	var out []Migration
	for _, m := range ms {
		var n int
		if err := db.QueryRow(`SELECT count(*) FROM schema_migrations WHERE owner=? AND version=?`, m.Owner, m.Version).Scan(&n); err != nil {
			return nil, err
		}
		if n == 0 {
			out = append(out, m)
		}
	}
	return out, nil
}

// Migrate applies pending migrations, each in its own transaction. When
// backupDir is set and the database already holds data, it first writes a
// VACUUM INTO copy so a bad migration can be rolled back by hand.
func Migrate(db *sql.DB, ms []Migration, backupDir string) (int, error) {
	pending, err := Pending(db, ms)
	if err != nil || len(pending) == 0 {
		return 0, err
	}
	if backupDir != "" && hasTable(db, "event") {
		if err := os.MkdirAll(backupDir, 0o750); err != nil {
			return 0, err
		}
		name := filepath.Join(backupDir, fmt.Sprintf("pre-migrate-%s.db", time.Now().UTC().Format("20060102-150405")))
		if _, err := db.Exec(`VACUUM INTO ?`, name); err != nil {
			return 0, fmt.Errorf("backup before migrate: %w", err)
		}
	}
	for _, m := range pending {
		tx, err := db.Begin()
		if err != nil {
			return 0, err
		}
		if _, err := tx.Exec(m.SQL); err != nil {
			tx.Rollback()
			return 0, fmt.Errorf("migration %s/%s: %w", m.Owner, m.Name, err)
		}
		if _, err := tx.Exec(`INSERT INTO schema_migrations(owner, version, name, applied_at) VALUES (?,?,?,?)`,
			m.Owner, m.Version, m.Name, time.Now().UnixMilli()); err != nil {
			tx.Rollback()
			return 0, err
		}
		if err := tx.Commit(); err != nil {
			return 0, err
		}
	}
	return len(pending), nil
}

func hasTable(db *sql.DB, name string) bool {
	var n int
	db.QueryRow(`SELECT count(*) FROM sqlite_master WHERE type='table' AND name=?`, name).Scan(&n)
	return n > 0
}
