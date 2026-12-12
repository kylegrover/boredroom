// Package elo is the skill model: an Elo rating per concept and a difficulty
// per card, updated from graded answers (Pelánek's Elo for learning
// systems, with an uncertainty function so early answers move estimates
// more than later ones).
package elo

import (
	"database/sql"
	"math"

	"github.com/kylegrover/boredroom/core/catalog"
	"github.com/kylegrover/boredroom/core/ledger"
	"github.com/kylegrover/boredroom/core/model"
)

// Model implements model.Model.
type Model struct{}

func (Model) ID() string   { return "elo" }
func (Model) Version() int { return 1 }

func (Model) Reset(tx *sql.Tx) error {
	_, err := tx.Exec(`DROP TABLE IF EXISTS d_concept_skill;
	CREATE TABLE d_concept_skill (
		concept_id TEXT PRIMARY KEY,
		ability REAL NOT NULL,      -- logit
		uncertainty_n INTEGER NOT NULL,
		attempts INTEGER NOT NULL, correct INTEGER NOT NULL,
		last_seen INTEGER
	);
	DROP TABLE IF EXISTS d_card_skill;
	CREATE TABLE d_card_skill (
		card_id TEXT PRIMARY KEY,
		difficulty REAL NOT NULL,   -- logit
		attempts INTEGER NOT NULL
	);`)
	return err
}

// Uncertainty function K(n) = Alpha / (1 + Beta*n).
const (
	Alpha = 0.8
	Beta  = 0.05
)

func k(n int) float64 { return Alpha / (1 + Beta*float64(n)) }

func sigmoid(z float64) float64 { return 1 / (1 + math.Exp(-z)) }

// Levels an assertion seeds a concept with, in logits.
var assertLevels = map[string]float64{"know": 2.0, "some": 0.0, "new": -2.0}

func (Model) Apply(tx *sql.Tx, ev *ledger.Event, env *model.Env) error {
	switch ev.Verb {
	case ledger.Asserted:
		var d struct {
			Level string `json:"level"`
		}
		ev.DataInto(&d)
		if ev.ConceptID != "" {
			lvl, ok := assertLevels[d.Level]
			if !ok {
				return nil
			}
			// An assertion seeds a concept with wide uncertainty; real answers
			// quickly take over because uncertainty_n stays low.
			_, err := tx.Exec(`INSERT INTO d_concept_skill(concept_id, ability, uncertainty_n, attempts, correct, last_seen)
				VALUES (?,?,0,0,0,?) ON CONFLICT(concept_id) DO UPDATE SET ability=excluded.ability, last_seen=excluded.last_seen`,
				ev.ConceptID, lvl, ev.TS)
			return err
		}
		if ev.CardID != "" && d.Level == "know" {
			return update(tx, env, ev, true, 0)
		}
		return nil
	case ledger.Answered:
		if ev.Correct == nil || ev.CardID == "" {
			return nil
		}
		var d struct {
			Options int `json:"options"`
		}
		ev.DataInto(&d)
		guess := 0.0
		if d.Options > 1 {
			guess = 1 / float64(d.Options)
		}
		return update(tx, env, ev, *ev.Correct, guess)
	case ledger.Revealed:
		if ev.CardID == "" {
			return nil
		}
		return update(tx, env, ev, false, 0)
	}
	return nil
}

func update(tx *sql.Tx, env *model.Env, ev *ledger.Event, correct bool, guess float64) error {
	card, err := env.AssessedCard(tx, ev)
	if err != nil || card == nil || len(card.Concepts) == 0 {
		return err
	}
	theta, total := 0.0, 0.0
	abil := make([]float64, len(card.Concepts))
	ns := make([]int, len(card.Concepts))
	for i, c := range card.Concepts {
		abil[i], ns[i] = Ability(tx, c.ID)
		theta += c.Weight * abil[i]
		total += c.Weight
	}
	if total == 0 {
		return nil
	}
	theta /= total
	diff, dn := cardDifficulty(tx, card)
	p := guess + (1-guess)*sigmoid(theta-diff)
	y := 0.0
	if correct {
		y = 1
	}
	delta := y - p
	for i, c := range card.Concepts {
		a := abil[i] + k(ns[i])*(c.Weight/total)*delta
		hit := 0
		if correct {
			hit = 1
		}
		if _, err := tx.Exec(`INSERT INTO d_concept_skill(concept_id, ability, uncertainty_n, attempts, correct, last_seen)
			VALUES (?,?,1,1,?,?) ON CONFLICT(concept_id) DO UPDATE SET ability=excluded.ability,
			uncertainty_n=uncertainty_n+1, attempts=attempts+1, correct=correct+excluded.correct, last_seen=excluded.last_seen`,
			c.ID, a, hit, ev.TS); err != nil {
			return err
		}
	}
	_, err = tx.Exec(`INSERT INTO d_card_skill(card_id, difficulty, attempts) VALUES (?,?,1)
		ON CONFLICT(card_id) DO UPDATE SET difficulty=excluded.difficulty, attempts=attempts+1`,
		card.ID, diff-k(dn)*delta)
	return err
}

// Ability returns a concept's ability and how many answers back it. A
// concept with no row of its own inherits its nearest ancestor's ability
// (with n = 0), so assertions on a subject seed everything under it.
func Ability(x ledger.Execer, conceptID string) (float64, int) {
	for id := conceptID; id != ""; id = catalog.ParentID(id) {
		var a float64
		var n int
		if x.QueryRow(`SELECT ability, uncertainty_n FROM d_concept_skill WHERE concept_id=?`, id).Scan(&a, &n) == nil {
			if id == conceptID {
				return a, n
			}
			return a, 0
		}
	}
	return 0, 0
}

func cardDifficulty(x ledger.Execer, card *catalog.Card) (float64, int) {
	var d float64
	var n int
	if x.QueryRow(`SELECT difficulty, attempts FROM d_card_skill WHERE card_id=?`, card.ID).Scan(&d, &n) == nil {
		return d, n
	}
	return card.DifficultyPrior, 0
}

// Predict returns the probability of answering a card correctly, given the
// number of options shown (0 for open answers).
func Predict(x ledger.Execer, card *catalog.Card, options int) float64 {
	theta, total := 0.0, 0.0
	for _, c := range card.Concepts {
		a, _ := Ability(x, c.ID)
		theta += c.Weight * a
		total += c.Weight
	}
	if total > 0 {
		theta /= total
	}
	diff, _ := cardDifficulty(x, card)
	guess := 0.0
	if options > 1 {
		guess = 1 / float64(options)
	}
	return guess + (1-guess)*sigmoid(theta-diff)
}

// Snapshot holds the skill tables in memory so the session composer can
// score hundreds of cards without a query each.
type Snapshot struct {
	concepts map[string]skillRow
	cards    map[string]float64
}

type skillRow struct {
	ability float64
	n       int
}

// Load reads the skill tables.
func Load(x ledger.Execer) (*Snapshot, error) {
	s := &Snapshot{concepts: map[string]skillRow{}, cards: map[string]float64{}}
	rows, err := x.Query(`SELECT concept_id, ability, uncertainty_n FROM d_concept_skill`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var id string
		var r skillRow
		rows.Scan(&id, &r.ability, &r.n)
		s.concepts[id] = r
	}
	rows.Close()
	rows, err = x.Query(`SELECT card_id, difficulty FROM d_card_skill`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var id string
		var d float64
		rows.Scan(&id, &d)
		s.cards[id] = d
	}
	rows.Close()
	return s, nil
}

// Ability is the in-memory version of the package-level Ability.
func (s *Snapshot) Ability(conceptID string) (float64, int) {
	for id := conceptID; id != ""; id = catalog.ParentID(id) {
		if r, ok := s.concepts[id]; ok {
			if id == conceptID {
				return r.ability, r.n
			}
			return r.ability, 0
		}
	}
	return 0, 0
}

// Predict is the in-memory version of the package-level Predict.
func (s *Snapshot) Predict(cardID string, prior float64, concepts []catalog.ConceptRef, options int) float64 {
	theta, total := 0.0, 0.0
	for _, c := range concepts {
		a, _ := s.Ability(c.ID)
		theta += c.Weight * a
		total += c.Weight
	}
	if total > 0 {
		theta /= total
	}
	diff, ok := s.cards[cardID]
	if !ok {
		diff = prior
	}
	guess := 0.0
	if options > 1 {
		guess = 1 / float64(options)
	}
	return guess + (1-guess)*sigmoid(theta-diff)
}

// ConceptSkill is one row of the concept skill table.
type ConceptSkill struct {
	Ability  float64 // logit
	Attempts int
}

// Concepts returns every concept's skill, keyed by concept id.
func (s *Snapshot) Concepts() map[string]ConceptSkill {
	out := make(map[string]ConceptSkill, len(s.concepts))
	for id, r := range s.concepts {
		out[id] = ConceptSkill{Ability: r.ability, Attempts: r.n}
	}
	return out
}
