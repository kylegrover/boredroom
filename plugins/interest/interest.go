// Package interest projects what the learner wants more or less of: base
// weights from the interests config, plus steering taps, plus per-card
// flags (rated boring or bad) that keep a card out of sessions.
package interest

import (
	"database/sql"
	"math"

	"github.com/kylegrover/boredroom/core/catalog"
	"github.com/kylegrover/boredroom/core/config"
	"github.com/kylegrover/boredroom/core/ledger"
	"github.com/kylegrover/boredroom/core/model"
)

// Model implements model.Model.
type Model struct{}

func (Model) ID() string   { return "interest" }
func (Model) Version() int { return 1 }

func (Model) Reset(tx *sql.Tx) error {
	_, err := tx.Exec(`DROP TABLE IF EXISTS d_interest;
	CREATE TABLE d_interest (
		concept_id TEXT PRIMARY KEY,  -- a concept or concept prefix
		base REAL,                    -- from config interests; NULL inherits
		delta REAL NOT NULL DEFAULT 0, -- sum of steering
		off INTEGER NOT NULL DEFAULT 0
	);
	DROP TABLE IF EXISTS d_card_flag;
	CREATE TABLE d_card_flag (
		card_id TEXT NOT NULL, flag TEXT NOT NULL, at INTEGER NOT NULL,
		PRIMARY KEY (card_id, flag)
	);`)
	return err
}

// Step is how far one "more" or "less" tap moves a weight.
const Step = 0.15

// Steer is the payload of a steered event.
type Steer struct {
	Direction string `json:"direction"` // more | less | off | on
}

// Rating is the payload of a rated event.
type Rating struct {
	Rating string `json:"rating"` // too_easy | too_hard | boring | bad
}

func (Model) Apply(tx *sql.Tx, ev *ledger.Event, _ *model.Env) error {
	switch ev.Verb {
	case ledger.ConfigSet:
		var c config.Change
		if err := ev.DataInto(&c); err != nil || c.Key != "interests" {
			return nil
		}
		if _, err := tx.Exec(`UPDATE d_interest SET base=NULL`); err != nil {
			return err
		}
		m, _ := c.New.(map[string]any)
		for k, v := range m {
			f, ok := v.(float64)
			if !ok {
				continue
			}
			if _, err := tx.Exec(`INSERT INTO d_interest(concept_id, base) VALUES (?,?)
				ON CONFLICT(concept_id) DO UPDATE SET base=excluded.base`, k, f); err != nil {
				return err
			}
		}
	case ledger.Steered:
		if ev.ConceptID == "" {
			return nil
		}
		var s Steer
		ev.DataInto(&s)
		var q string
		switch s.Direction {
		case "more":
			q = `INSERT INTO d_interest(concept_id, delta) VALUES (?, ?) ON CONFLICT(concept_id) DO UPDATE SET delta=delta+?, off=0`
			_, err := tx.Exec(q, ev.ConceptID, Step, Step)
			return err
		case "less":
			q = `INSERT INTO d_interest(concept_id, delta) VALUES (?, ?) ON CONFLICT(concept_id) DO UPDATE SET delta=delta+?`
			_, err := tx.Exec(q, ev.ConceptID, -Step, -Step)
			return err
		case "off":
			_, err := tx.Exec(`INSERT INTO d_interest(concept_id, off) VALUES (?, 1) ON CONFLICT(concept_id) DO UPDATE SET off=1`, ev.ConceptID)
			return err
		case "on":
			_, err := tx.Exec(`INSERT INTO d_interest(concept_id, off) VALUES (?, 0) ON CONFLICT(concept_id) DO UPDATE SET off=0`, ev.ConceptID)
			return err
		}
	case ledger.Rated:
		var r Rating
		ev.DataInto(&r)
		if ev.CardID != "" && (r.Rating == "boring" || r.Rating == "bad") {
			_, err := tx.Exec(`INSERT INTO d_card_flag(card_id, flag, at) VALUES (?,?,?) ON CONFLICT DO NOTHING`, ev.CardID, r.Rating, ev.TS)
			return err
		}
	}
	return nil
}

// Weight returns the effective interest in a concept: the nearest base
// weight up the tree (or the default), plus every steering delta along the
// path, clamped to 0..1. Any "off" along the path gives 0.
func Weight(x ledger.Execer, conceptID string) float64 {
	base := math.NaN()
	delta := 0.0
	for id := conceptID; id != ""; id = catalog.ParentID(id) {
		var b sql.NullFloat64
		var d float64
		var off int
		if x.QueryRow(`SELECT base, delta, off FROM d_interest WHERE concept_id=?`, id).Scan(&b, &d, &off) != nil {
			continue
		}
		if off == 1 {
			return 0
		}
		delta += d
		if math.IsNaN(base) && b.Valid {
			base = b.Float64
		}
	}
	if math.IsNaN(base) {
		base = config.Float(x, "session.default_interest")
	}
	return math.Max(0, math.Min(1, base+delta))
}

// CardWeight is the highest interest among a card's concepts; 0 if any of
// them is switched off.
func CardWeight(x ledger.Execer, card *catalog.Card) float64 {
	best := 0.0
	for _, c := range card.Concepts {
		w := Weight(x, c.ID)
		if w == 0 {
			return 0
		}
		best = math.Max(best, w)
	}
	return best
}

// Flagged reports whether a card was rated boring or bad.
func Flagged(x ledger.Execer, cardID string) bool {
	var n int
	x.QueryRow(`SELECT count(*) FROM d_card_flag WHERE card_id=?`, cardID).Scan(&n)
	return n > 0
}

// Snapshot holds the interest tables in memory for the composer.
type Snapshot struct {
	rows    map[string]irow
	def     float64
	flagged map[string]bool
}

type irow struct {
	base  sql.NullFloat64
	delta float64
	off   bool
}

// Load reads the interest tables.
func Load(x ledger.Execer) (*Snapshot, error) {
	s := &Snapshot{rows: map[string]irow{}, flagged: map[string]bool{}, def: config.Float(x, "session.default_interest")}
	rows, err := x.Query(`SELECT concept_id, base, delta, off FROM d_interest`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var id string
		var r irow
		var off int
		rows.Scan(&id, &r.base, &r.delta, &off)
		r.off = off == 1
		s.rows[id] = r
	}
	rows.Close()
	rows, err = x.Query(`SELECT DISTINCT card_id FROM d_card_flag`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var id string
		rows.Scan(&id)
		s.flagged[id] = true
	}
	rows.Close()
	return s, nil
}

// Weight is the in-memory version of the package-level Weight.
func (s *Snapshot) Weight(conceptID string) float64 {
	base := math.NaN()
	delta := 0.0
	for id := conceptID; id != ""; id = catalog.ParentID(id) {
		r, ok := s.rows[id]
		if !ok {
			continue
		}
		if r.off {
			return 0
		}
		delta += r.delta
		if math.IsNaN(base) && r.base.Valid {
			base = r.base.Float64
		}
	}
	if math.IsNaN(base) {
		base = s.def
	}
	return math.Max(0, math.Min(1, base+delta))
}

// CardWeight is the in-memory version of the package-level CardWeight.
func (s *Snapshot) CardWeight(concepts []catalog.ConceptRef) float64 {
	best := 0.0
	for _, c := range concepts {
		w := s.Weight(c.ID)
		if w == 0 {
			return 0
		}
		best = math.Max(best, w)
	}
	return best
}

// Flagged reports whether a card was rated boring or bad.
func (s *Snapshot) Flagged(cardID string) bool { return s.flagged[cardID] }
