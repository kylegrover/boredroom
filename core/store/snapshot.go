package store

import (
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
)

// WriteSnapshot publishes a standalone SQLite image, never replacing an
// earlier one. An interrupted VACUUM can leave only a private temp file.
func WriteSnapshot(db *sql.DB, path string) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".snapshot-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	defer os.Remove(tmp)
	if err := f.Close(); err != nil {
		return err
	}
	if _, err := db.Exec(`VACUUM INTO ?`, tmp); err != nil {
		return err
	}
	if err := CheckSnapshot(tmp); err != nil {
		return err
	}
	// Link, unlike Rename, cannot clobber a concurrent writer's snapshot.
	return os.Link(tmp, path)
}

// CheckSnapshot checks a standalone copy without creating or migrating it.
// Never use immutable mode on an active database: it ignores journal files.
func CheckSnapshot(path string) error {
	db, err := sql.Open("sqlite", fileURI(path)+"?mode=ro&immutable=1")
	if err != nil {
		return err
	}
	defer db.Close()
	var id int
	if err := db.QueryRow("PRAGMA application_id").Scan(&id); err != nil {
		return err
	}
	if id != appID {
		return fmt.Errorf("not a supported database snapshot")
	}
	var result string
	if err := db.QueryRow("PRAGMA integrity_check").Scan(&result); err != nil {
		return err
	}
	if result != "ok" {
		return fmt.Errorf("snapshot integrity check: %s", result)
	}
	var invalid bool
	if err := db.QueryRow(`SELECT EXISTS (SELECT 1 FROM pragma_foreign_key_check)`).Scan(&invalid); err != nil {
		return err
	}
	if invalid {
		return fmt.Errorf("snapshot contains broken foreign keys")
	}
	var complete bool
	if err := db.QueryRow(`SELECT count(*)=2 FROM sqlite_schema WHERE type='table' AND name IN ('event','schema_migrations')`).Scan(&complete); err != nil {
		return err
	}
	if !complete {
		return fmt.Errorf("snapshot missing ledger or schema history")
	}
	return nil
}
