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
)

type presentedData struct {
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
	event  *ledger.Event
	data   presentedData
	loaded *exercise.Loaded
	view   *exercise.View
}

// loadPresentation checks the same revision on resume, before asking a
// judge, and again inside the write that commits the learner's response.
func (e *Engine) loadPresentation(x ledger.Execer, sessionID, cardID string) (*presentation, error) {
	evs, err := ledger.List(x, ledger.Filter{SessionID: sessionID, CardID: cardID, Verb: ledger.Presented, Desc: true, Limit: 1})
	if err != nil {
		return nil, err
	}
	if len(evs) == 0 {
		return nil, sql.ErrNoRows
	}
	p := &presentation{event: evs[0]}
	switch p.event.V {
	case 1:
		return p, ErrStaleCard // no way to verify the original grading inputs
	case 2:
		if err := p.event.DataInto(&p.data); err != nil {
			return nil, err
		}
	default:
		return nil, fmt.Errorf("unsupported presentation version %d", p.event.V)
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

// An invalidation is neither an answer nor a learner's decision to skip.
func (e *Engine) invalidate(tx *model.Tx, p *presentation) error {
	ev := &ledger.Event{Actor: "system", Verb: ledger.Invalidated, TS: e.Now().UnixMilli(), RefID: p.event.ID,
		SessionID: p.event.SessionID, CardID: p.event.CardID, NoteID: p.event.NoteID}
	reason := "content_changed"
	if p.event.V == 1 {
		reason = "unverifiable_revision"
	}
	ev.SetData(map[string]string{"reason": reason})
	return tx.Emit(ev)
}
