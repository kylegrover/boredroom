package engine

import (
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/kylegrover/boredroom/core/ledger"
	"github.com/kylegrover/boredroom/core/store"
)

// EventVersions lists every event this engine writes or has written, with
// the payload versions it can still read. Entries are never removed. Each
// needs an example in testdata/history, which a test checks.
var EventVersions = map[string][]int{
	ledger.Presented: {2}, ledger.Answered: {3}, ledger.Revealed: {3}, ledger.Finished: {3}, ledger.Asserted: {1, 3},
	ledger.Skipped: {1}, ledger.Opened: {1}, ledger.Commented: {1}, ledger.Rated: {1}, ledger.Steered: {1}, ledger.Saved: {1},
	ledger.Drafted: {1}, ledger.Rejected: {1}, ledger.Withdrawn: {1}, ledger.Proposed: {1, 2}, ledger.Retired: {1},
	ledger.ConfigSet: {1}, ledger.DailyStarted: {1}, ledger.DailyTurn: {1},
	ledger.GameStarted: {1}, ledger.GameShown: {1}, ledger.GameTurn: {1}, ledger.GameEnded: {1},
	ledger.IntakeSaved: {1}, ledger.ThreadStarted: {1}, ledger.ThreadStep: {1}, ledger.Invalidated: {1},
	ledger.SessionStart: {1}, ledger.SessionEnd: {1}, ledger.ParamsSet: {1}, ledger.Voided: {1},
	BoardFinished: {1, 2}, ChainStarted: {1}, ChainTurn: {1}, HigherStarted: {1}, HigherTurn: {1},
}

// DoctorReport says whether this build still reads a history the way the
// build that last wrote it did. Notes are worth knowing but lose nothing.
type DoctorReport struct {
	Events, Rows    int
	Problems, Notes []string
}

// Doctor inspects a standalone snapshot as it is, then rebuilds a private
// copy from its ledger alone and compares every derived table.
func Doctor(snapshot string) (*DoctorReport, error) {
	dir, err := os.MkdirTemp("", "doctor-*")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	path := filepath.Join(dir, "before.db")
	if err := copySnapshot(snapshot, path); err != nil {
		return nil, err
	}
	if err := store.CheckSnapshot(path); err != nil {
		return nil, err
	}
	db, err := store.Open(path)
	if err != nil {
		return nil, err
	}
	defer db.Close()
	r := &DoctorReport{}
	if err := db.QueryRow(`SELECT count(*) FROM event`).Scan(&r.Events); err != nil {
		return nil, err
	}
	if err := r.events(db); err != nil {
		return nil, err
	}
	if err := r.references(db); err != nil {
		return nil, err
	}
	// Restore refuses a snapshot with a WAL beside it, so give it the original.
	after := filepath.Join(dir, "after")
	if err := Restore(snapshot, after); err != nil {
		r.Problems = append(r.Problems, "history can't be rebuilt: "+err.Error())
		return r, nil
	}
	e, err := Open(after)
	if err != nil {
		return nil, err
	}
	defer e.Close()
	return r, r.compare(db, e.DB)
}

func (r *DoctorReport) events(db *sql.DB) error {
	rows, err := db.Query(`SELECT verb, v, count(*) FROM event GROUP BY verb, v ORDER BY verb, v`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var verb string
		var v, n int
		if err := rows.Scan(&verb, &v, &n); err != nil {
			return err
		}
		known, ours := EventVersions[verb]
		switch {
		case slices.Contains(known, v):
		case !ours && strings.HasPrefix(verb, "x."):
			r.Notes = append(r.Notes, fmt.Sprintf("%d %s events are kept but this build doesn't use them", n, verb))
		default:
			r.Problems = append(r.Problems, fmt.Sprintf("this build can't read %d %s events (version %d)", n, verb, v))
		}
	}
	return rows.Err()
}

// references follows every link an event holds to something else.
func (r *DoctorReport) references(db *sql.DB) error {
	for _, c := range []struct {
		what, query string
		note        bool
	}{
		{"card", `SELECT card_id, verb FROM event WHERE card_id IS NOT NULL AND card_id NOT IN (SELECT id FROM card)`, false},
		{"note", `SELECT note_id, verb FROM event WHERE note_id IS NOT NULL AND note_id NOT IN (SELECT id FROM note)`, false},
		{"event", `SELECT ref_id, verb FROM event WHERE ref_id IS NOT NULL AND ref_id NOT IN (SELECT id FROM event)`, false},
		{"session", `SELECT session_id, verb FROM event WHERE session_id IS NOT NULL AND session_id NOT IN (SELECT id FROM event)
			AND session_id NOT IN (SELECT session_id FROM event WHERE verb='session_started' AND session_id IS NOT NULL)`, false},
		{"card", `SELECT json_extract(j.value,'$.card'), verb FROM event, json_each(data,'$.items') j WHERE verb='game.started'
			AND json_extract(j.value,'$.card') NOT IN (SELECT id FROM card)`, false},
		{"place", `SELECT j.value, verb FROM event, json_tree(data) j WHERE verb='x.board.finished' AND j.type='text'
			AND (j.path IN ('$.got','$.missed','$.hinted','$.left','$.places') OR j.path LIKE '$.turns%' AND j.key IN ('place','got'))
			AND j.value NOT IN (SELECT id FROM note)`, false},
		{"topic", `SELECT json_extract(j.value,'$.id'), verb FROM event, json_each(data,'$.assessment.concepts') j
			WHERE verb IN ('answered','revealed','finished','asserted','presented') AND json_extract(j.value,'$.id') NOT IN (SELECT id FROM concept)`, true},
		// A topic can be named before any content uses it, so this isn't damage.
		{"topic", `SELECT concept_id, verb FROM event WHERE concept_id IS NOT NULL AND concept_id NOT IN (SELECT id FROM concept)`, true},
	} {
		rows, err := db.Query(`WITH broken(id, verb) AS (` + c.query + `) SELECT id, verb, count(*) FROM broken GROUP BY id, verb ORDER BY id, verb`)
		if err != nil {
			return fmt.Errorf("%s links: %w", c.what, err)
		}
		for rows.Next() {
			var id, verb string
			var n int
			if err := rows.Scan(&id, &verb, &n); err != nil {
				rows.Close()
				return err
			}
			msg := fmt.Sprintf("%d %s events point to %s %s, which isn't in the catalog", n, verb, c.what, id)
			if c.note {
				r.Notes = append(r.Notes, msg)
			} else {
				r.Problems = append(r.Problems, msg)
			}
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
	}
	return nil
}

func (r *DoctorReport) compare(before, after *sql.DB) error {
	tables := []string{"source", "kind", "note", "card", "card_concept", "concept", "concept_edge", "pack_asset"}
	same := true
	for _, m := range Models() {
		var v int
		if err := before.QueryRow(`SELECT version FROM model_state WHERE model_id=?`, m.ID()).Scan(&v); err != nil && err != sql.ErrNoRows {
			return err
		}
		if v != m.Version() {
			same = false
			r.Notes = append(r.Notes, fmt.Sprintf("model %s moves from version %d to %d, so its estimates may change; the recorded answers don't", m.ID(), v, m.Version()))
		}
	}
	if same {
		more, err := outlineIDs(after, `SELECT name FROM sqlite_schema WHERE type='table' AND name LIKE 'd\_%' ESCAPE '\' ORDER BY name`)
		if err != nil {
			return err
		}
		tables = append(tables, more...)
	}
	for _, t := range tables {
		a, err := tableRows(before, t)
		if err != nil {
			return err
		}
		b, err := tableRows(after, t)
		if err != nil {
			return err
		}
		r.Rows += len(b)
		gone, extra := missing(a, b), missing(b, a)
		if len(gone)+len(extra) > 0 {
			example := append(gone, extra...)[0]
			if len(example) > 160 {
				example = example[:160] + "…"
			}
			r.Problems = append(r.Problems, fmt.Sprintf("%s rebuilds differently: %d rows lost or changed, %d new, e.g. %s", t, len(gone), len(extra), example))
		}
	}
	return nil
}

// tableRows reads a table as sorted name=value rows, so neither row nor
// column order matters.
func tableRows(db *sql.DB, table string) ([]string, error) {
	rows, err := db.Query(`SELECT * FROM ` + table)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	cols, err := rows.Columns()
	if err != nil {
		return nil, err
	}
	var out []string
	for rows.Next() {
		vals, ptrs := make([]any, len(cols)), make([]any, len(cols))
		for i := range vals {
			ptrs[i] = &vals[i]
		}
		if err := rows.Scan(ptrs...); err != nil {
			return nil, err
		}
		parts := make([]string, len(cols))
		for i, c := range cols {
			if b, ok := vals[i].([]byte); ok {
				vals[i] = string(b)
			}
			parts[i] = fmt.Sprintf("%s=%v", c, vals[i])
		}
		slices.Sort(parts)
		out = append(out, strings.Join(parts, " "))
	}
	slices.Sort(out)
	return out, rows.Err()
}

// missing lists what sorted a has that sorted b doesn't.
func missing(a, b []string) (out []string) {
	for _, x := range a {
		if _, ok := slices.BinarySearch(b, x); !ok {
			out = append(out, x)
		}
	}
	return out
}
