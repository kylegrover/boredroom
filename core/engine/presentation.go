package engine

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/kylegrover/boredroom/core/exercise"
	"github.com/kylegrover/boredroom/core/ledger"
	"github.com/kylegrover/boredroom/core/model"
	"github.com/kylegrover/boredroom/core/session"
)

type questionContext struct {
	Format string `json:"format"`
	Title  string `json:"title,omitempty"`
	Prompt string `json:"prompt,omitempty"`
}

type presentedData struct {
	Question *questionContext `json:"question,omitempty"`
	exercise.Presented
	Pool       string           `json:"pool,omitempty"`
	Predicted  float64          `json:"predicted,omitempty"`
	Assessment model.Assessment `json:"assessment"`
	Revision   string           `json:"revision"`
	ViewHash   string           `json:"view_hash"`
}

// Check the grading inputs before rendering: an edited template might no
// longer support the original format. The view also depends on other notes
// (choice labels, map shapes). Keep digests, not a copy of every map.
func fingerprint(v any) (string, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return "", err
	}
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:]), nil
}

type presentation struct {
	event       *ledger.Event
	data        presentedData
	loaded      *exercise.Loaded
	view        *exercise.View
	staleReason string
}

// loadPresentation checks the same revision on resume, before asking a
// judge, and again inside the write that commits the learner's response.
func (e *Engine) loadPresentation(x ledger.Execer, s *session.State) (*presentation, error) {
	ev, err := ledger.Get(x, s.AttemptID)
	if err != nil {
		return nil, err
	}
	if ev.Verb != ledger.Presented || ev.SessionID != s.ID || ev.CardID != s.CurrentCard {
		return nil, errors.New("inconsistent presentation")
	}
	cardID := s.CurrentCard
	p := &presentation{event: ev, staleReason: "content_changed"}
	// A different session can show this same target before either answer
	// arrives. Once feedback was available, the other check is not fresh.
	// Even a later void cannot unshow an answer.
	var intervening bool
	if err := x.QueryRow(`SELECT EXISTS(SELECT 1 FROM event WHERE card_id=? AND id>?
  AND verb IN ('answered','revealed','finished'))`, cardID, ev.ID).Scan(&intervening); err != nil {
		return nil, err
	}
	if intervening {
		p.staleReason = "target_resolved"
		return p, ErrStaleCard
	}
	if p.event.V != 2 {
		return nil, fmt.Errorf("unsupported presentation version %d", p.event.V)
	}
	if err := p.event.DataInto(&p.data); err != nil {
		return nil, err
	}
	p.loaded, err = exercise.Load(x, e.Cat, cardID)
	if errors.Is(err, sql.ErrNoRows) || errors.Is(err, exercise.ErrMissingTemplate) {
		return p, ErrStaleCard
	}
	if err != nil {
		return nil, err
	}
	revision, err := fingerprint(p.loaded)
	if err != nil {
		return nil, err
	}
	if revision != p.data.Revision {
		return p, ErrStaleCard
	}
	p.view, err = exercise.Render(x, e.Cat, p.loaded, &p.data.Presented)
	if errors.Is(err, sql.ErrNoRows) {
		return p, ErrStaleCard
	}
	if err != nil {
		return nil, err
	}
	hash, err := fingerprint(p.view)
	if err != nil {
		return nil, err
	}
	if hash != p.data.ViewHash {
		return p, ErrStaleCard
	}
	return p, nil
}

func (p *presentation) evidence(verb string, j judgeResult) model.Evidence {
	d := model.Evidence{Version: 1, Format: p.view.Exercise, Options: p.view.OptionCount(), Purpose: p.data.Pool, Assistance: "none", Method: "completion/v1"}
	switch {
	case verb == ledger.Asserted || d.Format == "reveal":
		d.Kind = "self_report"
		d.Method = "self/v1"
	case verb == ledger.Revealed:
		d.Kind = "exposure"
		d.Assistance = "answer"
		d.Method = "reveal/v1"
	case d.Format == "fact":
		d.Kind = "exposure"
	case d.Format == "read" || p.loaded.T.GradingFor(d.Format) == "none":
		d.Kind = "engagement"
	default:
		d.Kind = "independent"
		if d.Purpose == "practice" || d.Purpose == "early" || d.Purpose == "detour" || d.Purpose == "recall" || (d.Format == "map" || d.Format == "choice") && d.Options < 2 {
			d.Kind = "practice"
		}
		// A gap's own cue ([[fui::ir]]) is part of the question, not help.
		if d.Format == "typed" && p.view.Hint != "" {
			d.Kind = "practice"
			d.Assistance = "hint"
		}
		d.Method = d.Format + "/v1"
		if d.Format == "typed" || d.Format == "cloze" {
			d.Method = p.loaded.T.GradingFor(d.Format) + "/v1"
		}
		d.JudgeModel = j.model
		d.JudgeVerdict = j.verdict
	}
	return d
}

// Validate against what was actually rendered, not the template default.
func (p *presentation) validate(a Action) error {
	ex := p.view.Exercise
	if d := a.RemindDays; d != 0 && (a.Kind != "answer" || !p.view.CanRemind || (d != 1 && d != 3 && d != 7)) {
		return errors.New("reminders are only available for self-assessment in 1, 3 or 7 days")
	}
	switch a.Kind {
	case "answer":
		r := a.Response
		if ex != "order" && len(r.Values) > 0 || ex != "reveal" && r.Self != 0 || (ex == "order" || ex == "reveal") && r.Value != "" {
			break
		}
		switch ex {
		case "order":
			if len(r.Values) != len(p.view.Items) {
				break
			}
			counts := map[string]int{}
			for _, o := range p.view.Items {
				counts[o.Value]++
			}
			for _, v := range r.Values {
				counts[v]--
				if counts[v] < 0 {
					return errors.New("invalid order item")
				}
			}
			return nil
		case "map", "choice", "reveal", "typed", "cloze":
			return nil

		}
	case "reveal":
		if ex == "typed" || ex == "cloze" || ex == "map" {
			return nil
		}
	case "ack":
		if ex == "fact" {
			return nil
		}
	case "open", "finish":
		if ex == "read" {
			return nil
		}
	case "know":
		if p.data.Pool == "learn" || p.data.Pool == "new" && ex != "fact" && ex != "read" {
			return nil
		}
	case "skip", "save", "end", "rate", "steer":
		return nil
	}
	return fmt.Errorf("invalid %q action for %s", a.Kind, ex)
}

// An invalidation is neither an answer nor a learner's decision to skip.
func (e *Engine) invalidate(tx *model.Tx, p *presentation) error {
	ev := &ledger.Event{Actor: "system", Verb: ledger.Invalidated, TS: e.Now().UnixMilli(), RefID: p.event.ID,
		SessionID: p.event.SessionID, CardID: p.event.CardID, NoteID: p.event.NoteID}
	ev.SetData(map[string]string{"reason": p.staleReason})
	return tx.Emit(ev)
}
