package engine

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/kylegrover/boredroom/core/ledger"
	"github.com/kylegrover/boredroom/core/model"
)

// Each save includes the exact prompts. Self-reports never create assessments.
type Questionnaire struct {
	ID       string          `json:"id"`
	Subject  string          `json:"subject"`
	Sections []IntakeSection `json:"sections"`
}

type IntakeSection struct {
	Title     string           `json:"title"`
	Intro     string           `json:"intro"`
	Questions []IntakeQuestion `json:"questions"`
}

type IntakeQuestion struct {
	ID       string   `json:"id"`
	Prompt   string   `json:"prompt"`
	Choices  []string `json:"choices,omitempty"`
	Multiple bool     `json:"multiple,omitempty"`
}

type Intake struct {
	Questionnaire
	Revision string              `json:"-"`
	Answers  map[string][]string `json:"answers"`
	Step     int                 `json:"step"` // len(Sections) is the review page
	Finished bool                `json:"finished"`
}

func (i Intake) Selected(id, choice string) bool { return slices.Contains(i.Answers[id], choice) }
func (i Intake) Answer(id string) string         { return strings.Join(i.Answers[id], " · ") }

var intakeKey = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,63}$`)

func (e *Engine) InstallIntake(data []byte) error {
	var q Questionnaire
	if err := json.Unmarshal(data, &q); err != nil {
		return err
	}
	if !intakeKey.MatchString(q.ID) || strings.TrimSpace(q.Subject) == "" || len(q.Sections) == 0 {
		return errors.New("expected intake id, subject and sections")
	}
	seen := map[string]bool{}
	for _, s := range q.Sections {
		if s.Title == "" || len(s.Questions) == 0 {
			return errors.New("empty intake section")
		}
		for _, f := range s.Questions {
			if !intakeKey.MatchString(f.ID) || seen[f.ID] || strings.TrimSpace(f.Prompt) == "" || f.Multiple && len(f.Choices) == 0 {
				return fmt.Errorf("invalid or duplicate question %q", f.ID)
			}
			seen[f.ID] = true
			for j, c := range f.Choices {
				if strings.TrimSpace(c) == "" || slices.Contains(f.Choices[:j], c) {
					return fmt.Errorf("invalid choice for %s", f.ID)
				}
			}
		}
	}
	return e.Runner.Write(func(tx *model.Tx) error {
		current, err := intakes(tx)
		if err != nil {
			return err
		}
		if _, ok := current[q.ID]; ok {
			return errors.New("intake already installed; use a new id for a new edition")
		}
		return emitIntake(tx, Intake{Questionnaire: q, Answers: map[string][]string{}})
	})
}

func emitIntake(tx *model.Tx, i Intake) error {
	ev := &ledger.Event{Actor: "me", Verb: ledger.IntakeSaved}
	ev.SetData(i)
	return tx.Emit(ev)
}

// Project the latest snapshot for each questionnaire in ledger order.
func intakes(db ledger.Execer) (map[string]Intake, error) {
	rows, err := db.Query(`SELECT id,data FROM event WHERE verb=? ORDER BY rowid`, ledger.IntakeSaved)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]Intake{}
	for rows.Next() {
		var i Intake
		var data []byte
		if err := rows.Scan(&i.Revision, &data); err != nil {
			return nil, err
		}
		if err := json.Unmarshal(data, &i); err != nil {
			return nil, err
		}
		out[i.ID] = i
	}
	return out, rows.Err()
}

func (e *Engine) Intakes() (map[string]Intake, error) { return intakes(e.DB) }

var ErrIntakeChanged = errors.New("This questionnaire changed in another tab. Reload to see the latest answers.")
var ErrIntakeInvalid = errors.New("Invalid questionnaire action or answer.")

func (e *Engine) SaveIntake(id, revision, action string, answers map[string][]string) error {
	return e.Runner.Write(func(tx *model.Tx) error {
		all, err := intakes(tx)
		if err != nil {
			return err
		}
		i, ok := all[id]
		if !ok || i.Revision != revision {
			return ErrIntakeChanged
		}
		n := len(i.Sections)
		if i.Step < n {
			for _, q := range i.Sections[i.Step].Questions {
				vals := answers[q.ID]
				delete(i.Answers, q.ID)
				if !q.Multiple && len(vals) > 1 {
					return ErrIntakeInvalid
				}
				for _, v := range vals {
					if strings.TrimSpace(v) == "" {
						continue
					}
					if len(v) > 12000 || len(q.Choices) > 0 && !slices.Contains(q.Choices, v) || i.Selected(q.ID, v) {
						return ErrIntakeInvalid
					}
					i.Answers[q.ID] = append(i.Answers[q.ID], v)
				}
			}
		}
		switch {
		case action == "next" && i.Step < n:
			i.Step++
		case action == "back" && i.Step > 0 && !i.Finished:
			i.Step--
		case action == "save" && i.Step < n:
		case action == "finish" && i.Step == n && !i.Finished:
			i.Finished = true
		case action == "edit" && i.Step == n:
			i.Step = 0
			i.Finished = false
		default:
			return ErrIntakeInvalid
		}
		return emitIntake(tx, i)
	})
}
