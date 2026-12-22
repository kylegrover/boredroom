package server

import (
	"net/http"
	"os"
	"path/filepath"

	"github.com/kylegrover/boredroom/core/app"
	"github.com/kylegrover/boredroom/core/backup"
	"github.com/kylegrover/boredroom/core/store"
)

// downloadCopy sends a complete snapshot: history, content, pictures and
// settings. The restore command turns it back into a working instance.
func (s *Server) downloadCopy(w http.ResponseWriter, r *http.Request) error {
	dir, err := os.MkdirTemp("", "copy-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	path := filepath.Join(dir, "copy.db")
	if err := store.WriteSnapshot(s.E.DB, path); err != nil {
		return err
	}
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	name := app.Name + "-" + s.E.Now().Format("2006-01-02") + ".db"
	w.Header().Set("Content-Type", "application/vnd.sqlite3")
	w.Header().Set("Content-Disposition", `attachment; filename="`+name+`"`)
	http.ServeContent(w, r, name, s.E.Now(), f)
	return nil
}

// downloadHistory sends every event as JSON lines, voided ones included. It
// is for reading elsewhere; it has no pictures and can't be restored.
func (s *Server) downloadHistory(w http.ResponseWriter, r *http.Request) error {
	w.Header().Set("Content-Type", "application/x-ndjson")
	w.Header().Set("Content-Disposition", `attachment; filename="`+app.Name+`-history.jsonl"`)
	_, err := backup.ExportJSONL(s.E.DB, w)
	return err
}
