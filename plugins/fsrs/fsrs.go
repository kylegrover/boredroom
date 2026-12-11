// Package fsrs is the memory model: it schedules each card with FSRS
// (go-fsrs) from the answers in the ledger, into d_card_memory.
package fsrs

import (
	"database/sql"
	"encoding/json"
	"time"

	gofsrs "github.com/open-spaced-repetition/go-fsrs/v3"

	"github.com/kylegrover/boredroom/core/config"
	"github.com/kylegrover/boredroom/core/ledger"
	"github.com/kylegrover/boredroom/core/model"
)

// Model implements model.Model.
type Model struct{}

func (Model) ID() string   { return "fsrs" }
func (Model) Version() int { return 1 }

func (Model) Reset(tx *sql.Tx) error {
	_, err := tx.Exec(`DROP TABLE IF EXISTS d_card_memory;
	CREATE TABLE d_card_memory (
		card_id TEXT PRIMARY KEY,
		due INTEGER,               -- unix ms; NULL when done (once cards)
		stability REAL NOT NULL, difficulty REAL NOT NULL,
		elapsed_days INTEGER NOT NULL, scheduled_days INTEGER NOT NULL,
		reps INTEGER NOT NULL, lapses INTEGER NOT NULL,
		state INTEGER NOT NULL,    -- 0 new, 1 learning, 2 review, 3 relearning, 9 done
		last_review INTEGER, last_rating INTEGER
	);
	CREATE INDEX d_card_memory_due ON d_card_memory(due);
	DROP TABLE IF EXISTS d_fsrs_params;
	CREATE TABLE d_fsrs_params (id INTEGER PRIMARY KEY CHECK (id = 1), weights TEXT NOT NULL);`)
	return err
}

// StateDone marks a once card that needs no further showing.
const StateDone = 9

// Params is the payload of a params_set event for this model.
type Params struct {
	Model   string    `json:"model"`
	Weights []float64 `json:"weights"`
}

func (m Model) Apply(tx *sql.Tx, ev *ledger.Event, env *model.Env) error {
	switch ev.Verb {
	case ledger.ParamsSet:
		var p Params
		if err := ev.DataInto(&p); err != nil || p.Model != "fsrs" || len(p.Weights) == 0 {
			return nil
		}
		b, _ := json.Marshal(p.Weights)
		_, err := tx.Exec(`INSERT INTO d_fsrs_params(id, weights) VALUES (1, ?) ON CONFLICT(id) DO UPDATE SET weights=excluded.weights`, string(b))
		return err
	case ledger.Answered, ledger.Revealed, ledger.Asserted, ledger.Finished:
	default:
		return nil
	}
	if ev.CardID == "" {
		return nil
	}
	card, err := env.Cat.Card(tx, ev.CardID)
	if err != nil {
		return nil // the card left the catalog; history stays in the ledger
	}
	now := ev.Time()
	switch card.Schedule {
	case "never":
		return nil
	case "once":
		if ev.Verb == ledger.Answered || ev.Verb == ledger.Finished || ev.Verb == ledger.Asserted {
			return markDone(tx, card.ID, now)
		}
		return nil
	case "daily":
		if ev.Verb != ledger.Answered {
			return nil
		}
		loc := config.Location(tx)
		t := now.In(loc)
		next := time.Date(t.Year(), t.Month(), t.Day()+1, 0, 0, 0, 0, loc)
		_, err := tx.Exec(`INSERT INTO d_card_memory(card_id, due, stability, difficulty, elapsed_days, scheduled_days, reps, lapses, state, last_review)
			VALUES (?,?,0,0,0,1,1,0,2,?) ON CONFLICT(card_id) DO UPDATE SET due=excluded.due, reps=reps+1, last_review=excluded.last_review`,
			card.ID, next.UnixMilli(), now.UnixMilli())
		return err
	}
	rating := ratingFor(ev)
	if rating == 0 {
		return nil
	}
	c, err := load(tx, card.ID)
	if err != nil {
		return err
	}
	f := gofsrs.NewFSRS(params(tx))
	info := f.Next(c, now, rating)
	return save(tx, card.ID, info.Card, int(rating))
}

// ratingFor maps an event to an FSRS rating, or 0 for none.
func ratingFor(ev *ledger.Event) gofsrs.Rating {
	switch ev.Verb {
	case ledger.Revealed:
		return gofsrs.Again
	case ledger.Asserted:
		var d struct {
			Level string `json:"level"`
		}
		ev.DataInto(&d)
		if d.Level == "know" {
			return gofsrs.Easy
		}
		return 0
	case ledger.Answered:
		if ev.Grade != nil && *ev.Grade >= 1 && *ev.Grade <= 4 {
			return gofsrs.Rating(*ev.Grade)
		}
		if ev.Correct != nil {
			if *ev.Correct {
				return gofsrs.Good
			}
			return gofsrs.Again
		}
	}
	return 0
}

func params(x ledger.Execer) gofsrs.Parameters {
	p := gofsrs.DefaultParam()
	p.RequestRetention = config.Float(x, "memory.desired_retention")
	if p.RequestRetention <= 0 || p.RequestRetention >= 1 {
		p.RequestRetention = 0.9
	}
	if mi := config.Float(x, "memory.maximum_interval"); mi >= 1 {
		p.MaximumInterval = mi
	}
	p.EnableShortTerm = true
	p.EnableFuzz = false // keep replays exactly reproducible
	var w string
	if x.QueryRow(`SELECT weights FROM d_fsrs_params WHERE id=1`).Scan(&w) == nil {
		var ws []float64
		if json.Unmarshal([]byte(w), &ws) == nil && len(ws) == len(p.W) {
			copy(p.W[:], ws)
		}
	}
	return p
}

func load(x ledger.Execer, cardID string) (gofsrs.Card, error) {
	c := gofsrs.NewCard()
	var due, last sql.NullInt64
	var state int
	err := x.QueryRow(`SELECT due, stability, difficulty, elapsed_days, scheduled_days, reps, lapses, state, last_review
		FROM d_card_memory WHERE card_id=?`, cardID).Scan(&due, &c.Stability, &c.Difficulty, &c.ElapsedDays,
		&c.ScheduledDays, &c.Reps, &c.Lapses, &state, &last)
	if err == sql.ErrNoRows {
		return gofsrs.NewCard(), nil
	}
	if err != nil {
		return c, err
	}
	if state == StateDone {
		return gofsrs.NewCard(), nil
	}
	c.State = gofsrs.State(state)
	if due.Valid {
		c.Due = time.UnixMilli(due.Int64)
	}
	if last.Valid {
		c.LastReview = time.UnixMilli(last.Int64)
	}
	return c, nil
}

func save(tx *sql.Tx, cardID string, c gofsrs.Card, rating int) error {
	_, err := tx.Exec(`INSERT INTO d_card_memory(card_id, due, stability, difficulty, elapsed_days, scheduled_days, reps, lapses, state, last_review, last_rating)
		VALUES (?,?,?,?,?,?,?,?,?,?,?)
		ON CONFLICT(card_id) DO UPDATE SET due=excluded.due, stability=excluded.stability, difficulty=excluded.difficulty,
		  elapsed_days=excluded.elapsed_days, scheduled_days=excluded.scheduled_days, reps=excluded.reps,
		  lapses=excluded.lapses, state=excluded.state, last_review=excluded.last_review, last_rating=excluded.last_rating`,
		cardID, c.Due.UnixMilli(), c.Stability, c.Difficulty, c.ElapsedDays, c.ScheduledDays, c.Reps, c.Lapses,
		int(c.State), c.LastReview.UnixMilli(), rating)
	return err
}

func markDone(tx *sql.Tx, cardID string, now time.Time) error {
	_, err := tx.Exec(`INSERT INTO d_card_memory(card_id, due, stability, difficulty, elapsed_days, scheduled_days, reps, lapses, state, last_review)
		VALUES (?, NULL, 0, 0, 0, 0, 1, 0, ?, ?)
		ON CONFLICT(card_id) DO UPDATE SET due=NULL, reps=reps+1, state=excluded.state, last_review=excluded.last_review`,
		cardID, StateDone, now.UnixMilli())
	return err
}

// Retrievability returns the predicted recall probability of a reviewed
// card at t, or -1 for a card with no memory yet.
func Retrievability(x ledger.Execer, cardID string, t time.Time) float64 {
	c, err := load(x, cardID)
	if err != nil || c.State == gofsrs.New {
		return -1
	}
	return gofsrs.NewFSRS(params(x)).GetRetrievability(c, t)
}
