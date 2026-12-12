package model

import (
	"errors"
	"fmt"

	"github.com/kylegrover/boredroom/core/catalog"
	"github.com/kylegrover/boredroom/core/ledger"
)

// Assessment is the authored input to the learning models, not their estimates.
// Session outcomes copy it from the presentation; direct events capture it at
// ingestion. Both can replay without a catalog or a live presentation.
type Assessment struct {
	Concepts        []catalog.ConceptRef `json:"concepts"`
	DifficultyPrior *float64             `json:"difficulty_prior"` // zero is a valid prior
	Schedule        string               `json:"schedule"`
}

func AssessmentFor(c *catalog.Card) Assessment {
	return Assessment{Concepts: c.Concepts, DifficultyPrior: &c.DifficultyPrior, Schedule: c.Schedule}
}

// AssessedCard returns only the card inputs used by projections. Never fill
// gaps in a versioned snapshot with a later revision of the card.
func AssessedCard(ev *ledger.Event) (*catalog.Card, error) {
	if ev.V != 3 {
		return nil, fmt.Errorf("unsupported %s version %d", ev.Verb, ev.V)
	}
	var d struct {
		Assessment Assessment `json:"assessment"`
	}
	if err := ev.DataInto(&d); err != nil {
		return nil, err
	}
	a := d.Assessment
	if a.DifficultyPrior == nil || !catalog.Schedules[a.Schedule] || len(a.Concepts) == 0 {
		return nil, errors.New("incomplete card assessment")
	}
	for _, c := range a.Concepts {
		if c.ID == "" || c.Weight == 0 {
			return nil, errors.New("incomplete assessment concept")
		}
	}
	return &catalog.Card{ID: ev.CardID, Concepts: a.Concepts, DifficultyPrior: *a.DifficultyPrior, Schedule: a.Schedule}, nil
}
