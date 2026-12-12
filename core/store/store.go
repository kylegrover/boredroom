// Package store opens the SQLite database and runs schema migrations.
package store

import (
	"database/sql"
	"embed"
	"fmt"
	"io/fs"
	"net/url"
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
	dsn := fileURI(path) + "?_pragma=foreign_keys(1)&_pragma=busy_timeout(10000)&_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)"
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

func fileURI(path string) string {
	u := url.URL{Path: filepath.ToSlash(path)}
	return "file:" + u.EscapedPath()
}

// SQLite's application ID identifies this file format; schema migrations
// version it. Only stamp an empty database, never adopt an unknown ledger.
const appID = 0x42524f4d // BROM

func checkFormat(db *sql.DB) error {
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

// Pending accepts only a known prefix of each owner's migration plan. It
// doesn't create any tables: an older binary must refuse a newer database.
func Pending(db *sql.DB, ms []Migration) ([]Migration, error) {
	var empty, history bool
	if err := db.QueryRow(`SELECT NOT EXISTS(SELECT 1 FROM sqlite_schema),
		EXISTS(SELECT 1 FROM sqlite_schema WHERE type='table' AND name='schema_migrations')`).Scan(&empty, &history); err != nil {
		return nil, err
	}
	if empty {
		return ms, nil
	}
	if !history {
		return nil, fmt.Errorf("missing schema migration history")
	}
	plan := make(map[string][]Migration)
	for _, m := range ms {
		plan[m.Owner] = append(plan[m.Owner], m)
	}
	rows, err := db.Query(`SELECT owner, version, name FROM schema_migrations ORDER BY owner, version`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	applied := make(map[string]int)
	for rows.Next() {
		var owner, name string
		var version int
		if err := rows.Scan(&owner, &version, &name); err != nil {
			return nil, err
		}
		steps, i := plan[owner], applied[owner]
		if i >= len(steps) || steps[i].Version != version || steps[i].Name != name {
			return nil, fmt.Errorf("unsupported schema %s/%d (%s): newer or inconsistent migration history", owner, version, name)
		}
		applied[owner]++
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(applied) == 0 || (len(plan["core"]) > 0 && applied["core"] == 0) {
		return nil, fmt.Errorf("incomplete schema migration history")
	}
	var pending []Migration
	for _, m := range ms {
		if applied[m.Owner] > 0 {
			applied[m.Owner]--
			continue
		}
		pending = append(pending, m)
	}
	return pending, nil
}

// Migrate snapshots an existing instance before changing it. All pending
// steps and markers commit together. Stop other writers during upgrades.
func Migrate(db *sql.DB, ms []Migration, backupDir string) (int, error) {
	pending, err := Pending(db, ms)
	if err != nil || len(pending) == 0 {
		return 0, err
	}
	if backupDir != "" && len(pending) < len(ms) {
		path := filepath.Join(backupDir, "pre-migrate-"+time.Now().UTC().Format("20060102-150405.000000000")+".db")
		if err := WriteSnapshot(db, path); err != nil {
			return 0, fmt.Errorf("backup before migrate: %w", err)
		}
	}
	tx, err := db.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`CREATE TABLE IF NOT EXISTS schema_migrations (
		owner TEXT NOT NULL, version INTEGER NOT NULL, name TEXT NOT NULL,
		applied_at INTEGER NOT NULL, PRIMARY KEY (owner, version))`); err != nil {
		return 0, err
	}
	for _, m := range pending {
		if _, err := tx.Exec(m.SQL); err != nil {
			return 0, fmt.Errorf("migration %s/%s: %w", m.Owner, m.Name, err)
		}
		if _, err := tx.Exec(`INSERT INTO schema_migrations(owner, version, name, applied_at) VALUES (?,?,?,?)`,
			m.Owner, m.Version, m.Name, time.Now().UnixMilli()); err != nil {
			return 0, err
		}
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return len(pending), nil
}
