// Package engine ties the ledger, catalog, models and session composer into
// the operations the page, the API and the CLI share.
package engine

import (
	"database/sql"
	"errors"
	"fmt"
	"math/rand/v2"
	"path/filepath"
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

// Open opens or creates an instance in dataDir, or in memory if empty.
func Open(dataDir string) (*Engine, error) {
	path := ":memory:"
	if dataDir != "" {
		path = filepath.Join(dataDir, app.DBFile)
	}
	db, err := store.Open(path)
	if err != nil {
		return nil, err
	}
	e, err := openDB(db, dataDir)
	if err != nil {
		db.Close()
		return nil, err
	}
	return e, nil
}

func openDB(db *sql.DB, dataDir string) (*Engine, error) {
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
	cat := catalog.New()
	e := &Engine{
		DB: db, DataDir: dataDir, Cat: cat, Now: time.Now,
		Rand: rand.New(rand.NewPCG(uint64(time.Now().UnixNano()), 0x626f726564)),
	}
	if err := cat.EnsureCore(db); err != nil {
		return nil, fmt.Errorf("core kinds: %w", err)
	}
	e.Runner = model.NewRunner(db, Models()...)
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
	Kind     string             `json:"kind"` // pack | batch
	Hash     string             `json:"hash,omitempty"`
	Source   string             `json:"source,omitempty"`
	Batch    *catalog.NoteBatch `json:"batch,omitempty"`
	Stats    *catalog.Stats     `json:"stats,omitempty"`
	Manifest *catalog.Manifest  `json:"manifest,omitempty"`
	Assets   map[string]string  `json:"assets,omitempty"` // relative asset path -> SHA-256
}

// RemovePack retires all of a pack's notes. History stays.
func (e *Engine) RemovePack(id, actor string) (int, error) {
	src := "pack:" + id
	n := 0
	err := e.Runner.Write(func(tx *model.Tx) error {
		ev := &ledger.Event{Actor: actor, Verb: ledger.Retired, TS: e.Now().UnixMilli()}
		var err error
		n, err = e.Cat.RetireSource(tx, src, ev.TS)
		if err != nil {
			return err
		}
		if n == 0 {
			return fmt.Errorf("pack %q has no active notes", id)
		}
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
	if sourceID == catalog.CoreSource || actor != "me" && actor != sourceID {
		return st, errors.New("cannot edit another source")
	}
	if strings.HasPrefix(sourceID, "pack:") {
		return st, errors.New("pack sources change only by installing the pack")
	}
	err := e.Runner.Write(func(tx *model.Tx) error {
		var err error
		st, err = e.publish(tx, actor, sourceID, b, "")
		return err
	})
	e.Cat.Invalidate()
	return st, err
}

func (e *Engine) publish(tx *model.Tx, actor, source string, b catalog.NoteBatch, draftID string) (catalog.Stats, error) {
	if err := b.Validate(); err != nil {
		return catalog.Stats{}, err
	}
	ev := &ledger.Event{Actor: actor, Verb: ledger.Proposed, TS: e.Now().UnixMilli(), RefID: draftID}
	if err := e.Cat.EnsureSource(tx, source, batchSourceType(source), "", "", ev.TS); err != nil {
		return catalog.Stats{}, err
	}
	st, err := e.Cat.Apply(tx, source, b, false, ev.TS)
	if err != nil {
		return st, err
	}
	if draftID != "" && st.Added != len(b.Notes) {
		return st, ErrProposalConflict
	}
	ev.SetData(ProposedData{Kind: "batch", Source: source, Batch: &b, Stats: &st})
	return st, tx.Emit(ev)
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
				if ev.V != 2 {
					return fmt.Errorf("unsupported pack event version %d", ev.V)
				}
				hash, err := recordedRevision(ev.Data)
				if err != nil {
					return err
				}
				_, err = e.applyRevision(tx, d, hash, ev.TS)
				return err
			case "batch":
				if d.Batch == nil || d.Source == "" {
					return errors.New("incomplete catalog batch")
				}
				if err := e.Cat.EnsureSource(tx, d.Source, batchSourceType(d.Source), "", "", ev.TS); err != nil {
					return err
				}
				_, err := e.Cat.Apply(tx, d.Source, *d.Batch, false, ev.TS)
				return err
			default:
				return fmt.Errorf("unknown catalog proposal %q", d.Kind)
			}
		case ledger.Retired:
			if ev.NoteID != "" {
				_, err := e.Cat.RetireNote(tx, ev.NoteID, "", ev.TS)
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
			_, err := e.Cat.RetireSource(tx, "pack:"+d.Pack, ev.TS)
			return err
		}
		return nil
	})
}

// RetireNote retires one note (and its cards) and logs it.
func (e *Engine) RetireNote(actor, noteID string) error {
	return e.Runner.Write(func(tx *model.Tx) error {
		ev := &ledger.Event{Actor: actor, Verb: ledger.Retired, NoteID: noteID, TS: e.Now().UnixMilli()}
		src := actor
		if actor == "me" {
			src = ""
		}
		ok, err := e.Cat.RetireNote(tx, noteID, src, ev.TS)
		if err != nil {
			return err
		}
		if !ok {
			return fmt.Errorf("no active note %s", noteID)
		}
		return tx.Emit(ev)
	})
}
