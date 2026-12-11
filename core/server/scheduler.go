package server

import (
	"context"
	"os"
	"path/filepath"
	"time"

	"github.com/kylegrover/boredroom/core/backup"
	"github.com/kylegrover/boredroom/core/config"
	"github.com/kylegrover/boredroom/core/session"
)

// RunBackups takes one database backup a day, at or after backup.hour in
// the configured time zone, and prunes old ones. It returns when ctx ends.
func (s *Server) RunBackups(ctx context.Context) {
	if s.E.DataDir == "" {
		return
	}
	dir := filepath.Join(s.E.DataDir, "backups")
	check := func() {
		now := s.E.Now()
		loc := config.Location(s.E.DB)
		local := now.In(loc)
		day := session.DayStart(s.E.DB, now)
		name := filepath.Join(dir, backup.Prefix+day.Format("2006-01-02")+backup.Suffix)
		if _, err := os.Stat(name); err == nil {
			return
		}
		if local.Hour() < int(config.Float(s.E.DB, "backup.hour")) {
			return
		}
		path, err := backup.Snapshot(s.E.DB, dir, day)
		if err != nil {
			s.Log.Printf("backup: %v", err)
			return
		}
		removed, err := backup.Prune(dir, int(config.Float(s.E.DB, "backup.keep_daily")))
		if err != nil {
			s.Log.Printf("backup prune: %v", err)
		}
		s.Log.Printf("backup: wrote %s, removed %d old", filepath.Base(path), len(removed))
	}
	check()
	t := time.NewTicker(10 * time.Minute)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			check()
		}
	}
}
