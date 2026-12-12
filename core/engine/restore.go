package engine

import (
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/kylegrover/boredroom/core/app"
	"github.com/kylegrover/boredroom/core/store"
)

// Restore creates a new instance from a trusted standalone database snapshot.
// Only the staging copy is ever opened by SQLite. Migrations and both replays
// must finish before the directory becomes visible under the requested name.
func Restore(snapshot, dest string) error {
	dest = filepath.Clean(dest)
	if _, err := os.Lstat(dest); err == nil {
		return fmt.Errorf("restore destination %q already exists; choose a new folder", dest)
	} else if !os.IsNotExist(err) {
		return err
	}
	stage, err := os.MkdirTemp(filepath.Dir(dest), ".restore-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(stage)
	path := filepath.Join(stage, app.DBFile)
	if err := copySnapshot(snapshot, path); err != nil {
		return fmt.Errorf("copy snapshot: %w", err)
	}
	if err := store.CheckSnapshot(path); err != nil {
		return fmt.Errorf("check snapshot: %w", err)
	}
	e, err := Open(stage)
	if err != nil {
		return fmt.Errorf("open restored instance: %w", err)
	}
	if err := e.RebuildCatalog(); err != nil {
		e.Close()
		return fmt.Errorf("rebuild restored instance: %w", err)
	}
	if err := e.Close(); err != nil {
		return err
	}
	return os.Rename(stage, dest)
}

func copySnapshot(src, dst string) error {
	info, err := os.Stat(src)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || info.Size() == 0 {
		return fmt.Errorf("need a nonempty database snapshot")
	}
	for _, suffix := range []string{"-wal", "-shm", "-journal"} {
		if _, err := os.Lstat(src + suffix); err == nil {
			return fmt.Errorf("found SQLite sidecar %s; use a standalone backup, not a live database", suffix)
		} else if !os.IsNotExist(err) {
			return err
		}
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	n, err := io.Copy(out, in)
	if err == nil && n != info.Size() {
		err = fmt.Errorf("snapshot size changed during copy")
	}
	if err == nil {
		err = out.Sync()
	}
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	return err
}
