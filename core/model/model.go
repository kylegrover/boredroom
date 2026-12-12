// Package model runs projections: tables derived from the ledger that can be
// dropped and rebuilt at any time by replaying events.
package model

import (
	"database/sql"
	"fmt"
	"sync"

	"github.com/kylegrover/boredroom/core/catalog"
	"github.com/kylegrover/boredroom/core/ledger"
)

// Model turns events into state. Apply must be deterministic: the same
// events and parameters give the same tables, so a rebuild reproduces
// history exactly. Use ev.TS as "now", never the wall clock.
type Model interface {
	ID() string
	Version() int
	// Reset drops and recreates the model's own tables (prefix d_ or p_).
	Reset(tx *sql.Tx) error
	Apply(tx *sql.Tx, ev *ledger.Event, env *Env) error
}

// Env is what a model may read while applying an event.
type Env struct {
	Cat          *catalog.Catalog
	warnedLegacy bool
}

// Runner appends events and keeps every model's tables in step with them,
// in the same transaction.
type Runner struct {
	DB     *sql.DB
	Env    *Env
	mu     sync.Mutex
	models []Model
	// OnCommit, if set, is called with the events of each committed write.
	OnCommit func([]*ledger.Event)
}

// NewRunner makes a runner over models, applied in the given order. Put the
// config model first: others read config from its table.
func NewRunner(db *sql.DB, env *Env, models ...Model) *Runner {
	return &Runner{DB: db, Env: env, models: models}
}

// Models returns the registered models.
func (r *Runner) Models() []Model { return r.models }

// Tx is the handle a write function gets: it can read through Tx and append
// events with Emit.
type Tx struct {
	*sql.Tx
	r      *Runner
	events []*ledger.Event
	voided bool
}

// Emit appends an event and applies it to every model.
func (t *Tx) Emit(e *ledger.Event) error {
	if err := ledger.Append(t.Tx, e); err != nil {
		return err
	}
	t.events = append(t.events, e)
	if e.Verb == ledger.Voided {
		t.voided = true
		return nil // models are rebuilt after commit
	}
	for _, m := range t.r.models {
		if err := m.Apply(t.Tx, e, t.r.Env); err != nil {
			return fmt.Errorf("model %s: %w", m.ID(), err)
		}
	}
	return nil
}

// Events returns the events emitted so far.
func (t *Tx) Events() []*ledger.Event { return t.events }

// Write runs fn in one transaction. Events fn emits and the model updates
// they cause commit together or not at all.
func (r *Runner) Write(fn func(tx *Tx) error) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	sqlTx, err := r.DB.Begin()
	if err != nil {
		return err
	}
	tx := &Tx{Tx: sqlTx, r: r}
	if err := fn(tx); err != nil {
		sqlTx.Rollback()
		return err
	}
	if n := len(tx.events); n > 0 && !tx.voided {
		last := tx.events[n-1].ID
		for _, m := range r.models {
			if _, err := sqlTx.Exec(`UPDATE model_state SET last_event_id=? WHERE model_id=?`, last, m.ID()); err != nil {
				sqlTx.Rollback()
				return err
			}
		}
	}
	if err := sqlTx.Commit(); err != nil {
		return err
	}
	if tx.voided {
		if err := r.rebuildLocked(nil, nil); err != nil {
			return fmt.Errorf("rebuild after void: %w", err)
		}
	}
	if r.OnCommit != nil && len(tx.events) > 0 {
		r.OnCommit(tx.events)
	}
	return nil
}

// Ensure rebuilds any model whose version changed or whose tables are behind
// the ledger (for example after a crash or a restore).
func (r *Runner) Ensure() ([]string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	last, err := ledger.LastID(r.DB)
	if err != nil {
		return nil, err
	}
	var stale []string
	for _, m := range r.models {
		var v int
		var lastID sql.NullString
		err := r.DB.QueryRow(`SELECT version, last_event_id FROM model_state WHERE model_id=?`, m.ID()).Scan(&v, &lastID)
		if err == sql.ErrNoRows || v != m.Version() || lastID.String != last {
			stale = append(stale, m.ID())
		} else if err != nil {
			return nil, err
		}
	}
	if len(stale) == 0 {
		return nil, nil
	}
	return stale, r.rebuildLocked(stale, nil)
}

// Rebuild drops the named models' tables (all models if ids is empty) and
// replays the whole ledger into them.
func (r *Runner) Rebuild(ids ...string) error {
	return r.RebuildWith(nil, ids...)
}

// RebuildWith runs prepare (for example, catalog replay) and the model
// rebuild in one transaction, serialized with all other ledger writes.
func (r *Runner) RebuildWith(prepare func(*sql.Tx) error, ids ...string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.rebuildLocked(ids, prepare)
}

func (r *Runner) rebuildLocked(ids []string, prepare func(*sql.Tx) error) error {
	want := map[string]bool{}
	for _, id := range ids {
		want[id] = true
	}
	var targets []Model
	for i, m := range r.models {
		// The first model (config) is always replayed alongside, so the
		// others read config as it stood at each event.
		if len(ids) == 0 || want[m.ID()] || i == 0 {
			targets = append(targets, m)
		}
		delete(want, m.ID())
	}
	for id := range want {
		return fmt.Errorf("unknown model %q", id)
	}
	tx, err := r.DB.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if prepare != nil {
		if err := prepare(tx); err != nil {
			return err
		}
	}
	for _, m := range targets {
		if err := m.Reset(tx); err != nil {
			return fmt.Errorf("reset %s: %w", m.ID(), err)
		}
	}
	env := *r.Env
	env.warnedLegacy = false
	err = ledger.Replay(tx, func(e *ledger.Event) error {
		for _, m := range targets {
			if err := m.Apply(tx, e, &env); err != nil {
				return fmt.Errorf("model %s: %w", m.ID(), err)
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	last, err := ledger.LastID(tx)
	if err != nil {
		return err
	}
	for _, m := range targets {
		if _, err := tx.Exec(`INSERT INTO model_state(model_id, version, last_event_id) VALUES (?,?,?)
			ON CONFLICT(model_id) DO UPDATE SET version=excluded.version, last_event_id=excluded.last_event_id`,
			m.ID(), m.Version(), last); err != nil {
			return err
		}
	}
	return tx.Commit()
}
