// Package backup writes dated copies of the database and exports the ledger.
package backup

import (
	"bufio"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/kylegrover/boredroom/core/ledger"
	"github.com/kylegrover/boredroom/core/store"
)

// Prefix and Suffix frame daily backup file names: ledger-2026-01-31.db.
const (
	Prefix = "ledger-"
	Suffix = ".db"
)

// Snapshot keeps the first successful scheduled copy for the day.
func Snapshot(db *sql.DB, dir string, day time.Time) (string, error) {
	return snapshot(db, filepath.Join(dir, Prefix+day.Format("2006-01-02")+Suffix))
}

// Manual creates a separate recovery point outside scheduled retention.
func Manual(db *sql.DB, dir string, now time.Time) (string, error) {
	return snapshot(db, filepath.Join(dir, "manual-"+now.UTC().Format("20060102-150405.000000000")+Suffix))
}

func snapshot(db *sql.DB, path string) (string, error) {
	if err := store.WriteSnapshot(db, path); err != nil {
		return "", fmt.Errorf("backup: %w", err)
	}
	return path, nil
}

// Prune keeps the newest keepDaily daily backups plus the first backup of
// every month, and deletes the rest. It returns the removed names.
func Prune(dir string, keepDaily int) ([]string, error) {
	ents, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	type b struct {
		name string
		day  time.Time
	}
	var all []b
	for _, e := range ents {
		n := e.Name()
		if e.IsDir() || !strings.HasPrefix(n, Prefix) || !strings.HasSuffix(n, Suffix) {
			continue
		}
		d, err := time.Parse("2006-01-02", strings.TrimSuffix(strings.TrimPrefix(n, Prefix), Suffix))
		if err != nil {
			continue
		}
		all = append(all, b{n, d})
	}
	sort.Slice(all, func(i, j int) bool { return all[i].day.After(all[j].day) })
	keep := map[string]bool{}
	for i, x := range all {
		if i < keepDaily {
			keep[x.name] = true
		}
	}
	firstOfMonth := map[string]string{}
	for i := len(all) - 1; i >= 0; i-- { // oldest first
		m := all[i].day.Format("2006-01")
		if _, ok := firstOfMonth[m]; !ok {
			firstOfMonth[m] = all[i].name
			keep[all[i].name] = true
		}
	}
	var removed []string
	for _, x := range all {
		if keep[x.name] {
			continue
		}
		if err := os.Remove(filepath.Join(dir, x.name)); err != nil {
			return removed, err
		}
		removed = append(removed, x.name)
	}
	return removed, nil
}

// ExportJSONL writes every event, oldest first, one JSON object per line.
// Voided events are kept: the export is the ledger, not a projection.
func ExportJSONL(db ledger.Execer, w io.Writer) (int, error) {
	bw := bufio.NewWriter(w)
	n := 0
	after := ""
	for {
		evs, err := ledger.List(db, ledger.Filter{After: after, Limit: 1000})
		if err != nil {
			return n, err
		}
		if len(evs) == 0 {
			break
		}
		for _, ev := range evs {
			b, err := json.Marshal(ev)
			if err != nil {
				return n, err
			}
			bw.Write(b)
			bw.WriteByte('\n')
			n++
		}
		after = evs[len(evs)-1].ID
	}
	return n, bw.Flush()
}

// ExportFile writes the JSONL export to dir/ledger-<timestamp>.jsonl.
func ExportFile(db ledger.Execer, dir string, now time.Time) (string, int, error) {
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return "", 0, err
	}
	path := filepath.Join(dir, "ledger-"+now.Format("20060102-150405")+".jsonl")
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0o640)
	if err != nil {
		return "", 0, err
	}
	n, err := ExportJSONL(db, f)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	return path, n, err
}
