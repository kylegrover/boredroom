// Package engine ties the ledger, catalog, models and session composer into
// the operations the page, the API and the CLI share.
package engine

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math/rand/v2"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/kylegrover/boredroom/core/app"
	"github.com/kylegrover/boredroom/core/catalog"
	"github.com/kylegrover/boredroom/core/config"
	"github.com/kylegrover/boredroom/core/judge"
	"github.com/kylegrover/boredroom/core/ledger"
	"github.com/kylegrover/boredroom/core/model"
	"github.com/kylegrover/boredroom/core/session"
	"github.com/kylegrover/boredroom/core/store"
	"github.com/kylegrover/boredroom/plugins/elo"
	"github.com/kylegrover/boredroom/plugins/fsrs"
	"github.com/kylegrover/boredroom/plugins/interest"
)

// Engine is one learner's instance.
type Engine struct {
	DB      *sql.DB
	DataDir string
	Cat     *catalog.Catalog
	Runner  *model.Runner
	Now     func() time.Time
	Rand    *rand.Rand
	// Judge, when set, may accept typed answers fuzzy matching rejected.
	// It is only consulted when the card allows it and judge.enabled is on.
	Judge judge.Judge
}

// Models returns the built-in models in the order they apply. Config comes
// first so the others read config as it stood at each event.
func Models() []model.Model {
	return []model.Model{config.Model{}, session.Model{}, fsrs.Model{}, elo.Model{}, interest.Model{}}
}

// Open opens (creating if needed) the instance in dataDir. builtin is an
// optional folder of packs compiled into a binary; it may be nil, and the
// engine works with no packs at all.
func Open(dataDir string, builtin fs.FS) (*Engine, error) {
	path := ":memory:"
	if dataDir != "" {
		path = filepath.Join(dataDir, app.DBFile)
	}
	db, err := store.Open(path)
	if err != nil {
		return nil, err
	}
	e, err := openDB(db, dataDir, builtin)
	if err != nil {
		db.Close()
		return nil, err
	}
	return e, nil
}

func openDB(db *sql.DB, dataDir string, builtin fs.FS) (*Engine, error) {
	ms, err := store.CoreMigrations()
	if err != nil {
		return nil, err
	}
	backups := ""
	if dataDir != "" {
		backups = filepath.Join(dataDir, "backups")
	}
	if _, err := store.Migrate(db, ms, backups); err != nil {
		return nil, err
	}
	packs := catalog.NewPacks(builtin, dataDir)
	cat := catalog.New(packs)
	e := &Engine{
		DB: db, DataDir: dataDir, Cat: cat, Now: time.Now,
		Rand: rand.New(rand.NewPCG(uint64(time.Now().UnixNano()), 0x626f726564)),
	}
	if err := cat.EnsureCore(db); err != nil {
		return nil, fmt.Errorf("core kinds: %w", err)
	}
	e.Runner = model.NewRunner(db, &model.Env{Cat: cat}, Models()...)
	if _, err := e.Runner.Ensure(); err != nil {
		return nil, fmt.Errorf("bring projections up to date: %w", err)
	}
	return e, nil
}

// Close closes the database.
func (e *Engine) Close() error { return e.DB.Close() }

// HasContent reports whether any card can be shown yet.
func (e *Engine) HasContent() bool {
	var n int
	e.DB.QueryRow(`SELECT count(*) FROM card WHERE status='active'`).Scan(&n)
	return n > 0
}

// ---- packs ----

// ProposedData is the payload of a proposed event.
type ProposedData struct {
	Kind    string             `json:"kind"` // pack | batch
	Pack    string             `json:"pack,omitempty"`
	Version string             `json:"version,omitempty"`
	Origin  string             `json:"origin,omitempty"`
	Hash    string             `json:"hash,omitempty"`
	Source  string             `json:"source,omitempty"`
	Batch   *catalog.NoteBatch `json:"batch,omitempty"`
	Stats   *catalog.Stats     `json:"stats,omitempty"`
}

// packHash fingerprints a pack's data files, so a changed built-in pack is
// re-synced even when its author forgot to bump the version.
func packHash(f fs.FS) (string, error) {
	h := sha256.New()
	var names []string
	err := fs.WalkDir(f, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() && (strings.HasSuffix(p, ".yaml") || strings.HasSuffix(p, ".jsonl")) {
			names = append(names, p)
		}
		return nil
	})
	if err != nil {
		return "", err
	}
	sort.Strings(names)
	for _, n := range names {
		b, err := fs.ReadFile(f, n)
		if err != nil {
			return "", err
		}
		h.Write([]byte(n))
		h.Write(b)
	}
	return hex.EncodeToString(h.Sum(nil))[:16], nil
}

// InstallPack installs or upgrades a pack by built-in id or folder path.
// Notes are compared by stable key: new keys are added, changed ones
// updated, missing ones retired. Card ids and history survive.
func (e *Engine) InstallPack(ref, actor string) (*catalog.Pack, catalog.Stats, error) {
	var st catalog.Stats
	origin := "builtin"
	var f fs.FS
	if info, err := os.Stat(ref); err == nil && info.IsDir() {
		origin = "path"
		f = os.DirFS(ref)
	} else {
		var err error
		if f, err = e.Cat.Packs.FS(ref, "builtin"); err != nil {
			return nil, st, err
		}
	}
	p, err := catalog.LoadPack(f, app.Version)
	if err != nil {
		return nil, st, err
	}
	if origin == "path" {
		if e.DataDir == "" {
			e.Cat.Packs.Register(p.Manifest.ID, f)
		} else {
			dst := filepath.Join(e.DataDir, "packs", p.Manifest.ID)
			if err := copyDir(ref, dst); err != nil {
				return nil, st, fmt.Errorf("copy pack into data folder: %w", err)
			}
		}
	}
	st, err = e.syncPack(p, origin, actor)
	return p, st, err
}

func (e *Engine) applyPack(x ledger.Execer, p *catalog.Pack, origin, hash string) (catalog.Stats, error) {
	src := "pack:" + p.Manifest.ID
	if err := e.Cat.EnsureSource(x, src, "pack", p.Manifest.Version, origin); err != nil {
		return catalog.Stats{}, err
	}
	if _, err := x.Exec(`UPDATE source SET cursor=? WHERE id=?`, hash, src); err != nil {
		return catalog.Stats{}, err
	}
	return e.Cat.Apply(x, src, src, p.Batch, true)
}

func (e *Engine) syncPack(p *catalog.Pack, origin, actor string) (catalog.Stats, error) {
	var st catalog.Stats
	hash, err := packHash(p.FS)
	if err != nil {
		return st, err
	}
	err = e.Runner.Write(func(tx *model.Tx) error {
		var err error
		st, err = e.applyPack(tx, p, origin, hash)
		if err != nil {
			return err
		}
		ev := &ledger.Event{Actor: actor, Verb: ledger.Proposed}
		ev.SetData(ProposedData{Kind: "pack", Pack: p.Manifest.ID, Version: p.Manifest.Version, Origin: origin, Hash: hash, Stats: &st})
		return tx.Emit(ev)
	})
	e.Cat.Invalidate()
	return st, err
}

// UpgradePacks re-syncs every installed pack whose files changed (for
// example after installing a new binary with newer built-in packs).
func (e *Engine) UpgradePacks() ([]string, error) {
	rows, err := e.DB.Query(`SELECT id, coalesce(origin,'builtin'), coalesce(cursor,'') FROM source WHERE type='pack'`)
	if err != nil {
		return nil, err
	}
	type row struct{ id, origin, hash string }
	var rs []row
	for rows.Next() {
		var r row
		rows.Scan(&r.id, &r.origin, &r.hash)
		rs = append(rs, r)
	}
	rows.Close()
	var out []string
	for _, r := range rs {
		id := strings.TrimPrefix(r.id, "pack:")
		f, err := e.Cat.Packs.FS(id, r.origin)
		if err != nil {
			continue // pack folder gone; keep what the catalog has
		}
		hash, err := packHash(f)
		if err != nil {
			return out, err
		}
		if hash == r.hash {
			continue
		}
		p, err := catalog.LoadPack(f, app.Version)
		if err != nil {
			return out, err
		}
		st, err := e.syncPack(p, r.origin, "system")
		if err != nil {
			return out, err
		}
		out = append(out, fmt.Sprintf("%s %s: %s", id, p.Manifest.Version, st))
	}
	return out, nil
}

// RemovePack retires all of a pack's notes. History stays.
func (e *Engine) RemovePack(id, actor string) (int, error) {
	src := "pack:" + id
	n := 0
	err := e.Runner.Write(func(tx *model.Tx) error {
		rows, err := tx.Query(`SELECT id FROM note WHERE source_id=? AND status='active'`, src)
		if err != nil {
			return err
		}
		var ids []string
		for rows.Next() {
			var nid string
			rows.Scan(&nid)
			ids = append(ids, nid)
		}
		rows.Close()
		if len(ids) == 0 {
			return fmt.Errorf("pack %q has no active notes", id)
		}
		for _, nid := range ids {
			if _, err := e.Cat.RetireNote(tx, nid, src); err != nil {
				return err
			}
		}
		n = len(ids)
		ev := &ledger.Event{Actor: actor, Verb: ledger.Retired}
		ev.SetData(map[string]any{"kind": "pack", "pack": id, "notes": n})
		return tx.Emit(ev)
	})
	return n, err
}

func batchSourceType(sourceID string) string {
	switch {
	case strings.HasPrefix(sourceID, "agent:"):
		return "agent"
	case strings.HasPrefix(sourceID, "connector:"):
		return "connector"
	case strings.HasPrefix(sourceID, "script:"):
		return "generator"
	default:
		return "me"
	}
}

// ApplyBatch upserts notes from a non-pack source (you, an agent, a script)
// and logs the full batch, so the catalog can be rebuilt from the ledger.
func (e *Engine) ApplyBatch(actor, sourceID string, b catalog.NoteBatch) (catalog.Stats, error) {
	var st catalog.Stats
	if sourceID == "" {
		sourceID = actor
	}
	if strings.HasPrefix(sourceID, "pack:") {
		return st, errors.New("pack sources change only by installing the pack")
	}
	err := e.Runner.Write(func(tx *model.Tx) error {
		if err := e.Cat.EnsureSource(tx, sourceID, batchSourceType(sourceID), "", ""); err != nil {
			return err
		}
		var err error
		st, err = e.Cat.Apply(tx, sourceID, actor, b, false)
		if err != nil {
			return err
		}
		ev := &ledger.Event{Actor: actor, Verb: ledger.Proposed}
		ev.SetData(ProposedData{Kind: "batch", Source: sourceID, Batch: &b, Stats: &st})
		return tx.Emit(ev)
	})
	e.Cat.Invalidate()
	return st, err
}

// RebuildCatalog replaces the catalog and projections only if both replays
// succeed. A missing historical pack revision is not an empty pack.
func (e *Engine) RebuildCatalog() error {
	defer e.Cat.Invalidate()
	return e.Runner.RebuildWith(e.replayCatalog)
}

func (e *Engine) replayCatalog(tx *sql.Tx) error {
	if err := e.Cat.Reset(tx); err != nil {
		return err
	}
	if err := e.Cat.EnsureCore(tx); err != nil {
		return err
	}
	return ledger.Replay(tx, func(ev *ledger.Event) error {
		switch ev.Verb {
		case ledger.Proposed:
			var d ProposedData
			if err := ev.DataInto(&d); err != nil {
				return err
			}
			switch d.Kind {
			case "pack":
				return e.replayPack(tx, d)
			case "batch":
				if d.Batch == nil || d.Source == "" {
					return errors.New("incomplete catalog batch")
				}
				if err := e.Cat.EnsureSource(tx, d.Source, batchSourceType(d.Source), "", ""); err != nil {
					return err
				}
				_, err := e.Cat.Apply(tx, d.Source, ev.Actor, *d.Batch, false)
				return err
			default:
				return fmt.Errorf("unknown catalog proposal %q", d.Kind)
			}
		case ledger.Retired:
			if ev.NoteID != "" {
				_, err := e.Cat.RetireNote(tx, ev.NoteID, "")
				return err
			}
			var d struct {
				Kind string `json:"kind"`
				Pack string `json:"pack"`
			}
			if err := ev.DataInto(&d); err != nil {
				return err
			}
			if d.Kind != "pack" || d.Pack == "" {
				return errors.New("invalid catalog retirement")
			}
			src := "pack:" + d.Pack
			if _, err := tx.Exec(`UPDATE note SET status='retired' WHERE source_id=?`, src); err != nil {
				return err
			}
			_, err := tx.Exec(`UPDATE card SET status='retired' WHERE note_id IN (SELECT id FROM note WHERE source_id=?)`, src)
			return err
		}
		return nil
	})
}

// Metadata-only pack events need the exact imported data files. The folder
// for this ID may now contain a later release, even under the same version.
func (e *Engine) replayPack(tx *sql.Tx, d ProposedData) error {
	if d.Hash == "" {
		return fmt.Errorf("pack %q %s: no recorded checksum to verify the original files", d.Pack, d.Version)
	}
	f, err := e.Cat.Packs.FS(d.Pack, d.Origin)
	if err != nil {
		return fmt.Errorf("need pack %q %s (%s): %w", d.Pack, d.Version, d.Hash, err)
	}
	p, err := catalog.LoadPack(f, app.Version)
	if err != nil {
		return fmt.Errorf("pack %q %s: %w", d.Pack, d.Version, err)
	}
	hash, err := packHash(f)
	if err != nil {
		return fmt.Errorf("pack %q %s: %w", d.Pack, d.Version, err)
	}
	if p.Manifest.ID != d.Pack || p.Manifest.Version != d.Version || hash != d.Hash {
		return fmt.Errorf("need pack %q %s (%s), found %q %s (%s)", d.Pack, d.Version, d.Hash, p.Manifest.ID, p.Manifest.Version, hash)
	}
	_, err = e.applyPack(tx, p, d.Origin, hash)
	return err
}

// RetireNote retires one note (and its cards) and logs it.
func (e *Engine) RetireNote(actor, noteID string) error {
	return e.Runner.Write(func(tx *model.Tx) error {
		ok, err := e.Cat.RetireNote(tx, noteID, "")
		if err != nil {
			return err
		}
		if !ok {
			return fmt.Errorf("no active note %s", noteID)
		}
		return tx.Emit(&ledger.Event{Actor: actor, Verb: ledger.Retired, NoteID: noteID})
	})
}

func copyDir(src, dst string) error {
	if err := os.RemoveAll(dst); err != nil {
		return err
	}
	return filepath.WalkDir(src, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(src, p)
		target := filepath.Join(dst, rel)
		if d.IsDir() {
			return os.MkdirAll(target, 0o750)
		}
		in, err := os.Open(p)
		if err != nil {
			return err
		}
		defer in.Close()
		out, err := os.Create(target)
		if err != nil {
			return err
		}
		if _, err := io.Copy(out, in); err != nil {
			out.Close()
			return err
		}
		return out.Close()
	})
}
