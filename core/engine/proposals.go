package engine

import (
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"github.com/kylegrover/boredroom/core/catalog"
	"github.com/kylegrover/boredroom/core/ledger"
	"github.com/kylegrover/boredroom/core/model"
)

var ErrProposalConflict = errors.New("proposal state or target has changed")

// Drafts are additive. New templates and changes to existing content belong
// in trusted imports, not in the content proposer's permission set.
type Draft struct {
	Notes      []catalog.NoteIn `json:"notes"`
	Provenance struct {
		Reference string `json:"reference"`
		Reason    string `json:"reason"`
		Method    string `json:"method"`
	} `json:"provenance"`
}

type Proposal struct {
	Draft
	ID         string            `json:"id"`
	Source     string            `json:"source"`
	Status     string            `json:"status"`
	KindHashes map[string]string `json:"kind_hashes"`
}

// Resolve IDs and pin the kind definitions the reviewer is being asked to
// approve. Never silently accept an edited template or reactivate old IDs.
func (e *Engine) checkDraft(tx *model.Tx, p *Proposal, accept bool) error {
	seen := map[string]bool{}
	for i := range p.Notes {
		n := &p.Notes[i]
		k, err := e.Cat.Kind(tx, n.Kind)
		if err != nil {
			return fmt.Errorf("unknown kind %q: %w", n.Kind, err)
		}
		hash, err := fingerprint(k)
		if err != nil {
			return err
		}
		if accept && (p.KindHashes == nil || p.KindHashes[n.Kind] != hash) {
			return ErrProposalConflict
		}
		p.KindHashes[n.Kind] = hash
		id, err := catalog.ResolveNoteID(p.Source, k, *n)
		if err != nil {
			return err
		}
		if seen[id] {
			return fmt.Errorf("duplicate note %s", id)
		}
		seen[id] = true
		n.ID = id
		var exists bool
		if err := tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM note WHERE id=?)`, id).Scan(&exists); err != nil {
			return err
		}
		if exists {
			return ErrProposalConflict
		}
	}
	return nil
}

func (e *Engine) SubmitDraft(actor string, d Draft) (*Proposal, error) {
	pr := d.Provenance
	if len(d.Notes) == 0 || strings.TrimSpace(pr.Reference) == "" || strings.TrimSpace(pr.Method) == "" || strings.TrimSpace(pr.Reason) == "" {
		return nil, errors.New("draft needs notes, reference, method and reason")
	}
	if actor != "me" && (batchSourceType(actor) == "me" || strings.HasSuffix(actor, ":") || strings.Count(actor, ":") != 1 || strings.ContainsAny(actor, "# /")) {
		return nil, errors.New("invalid proposal source")
	}
	p := &Proposal{Source: actor, Status: "pending", Draft: d, KindHashes: map[string]string{}}
	p.Notes = append([]catalog.NoteIn(nil), d.Notes...)
	err := e.Runner.Write(func(tx *model.Tx) error {
		if err := e.checkDraft(tx, p, false); err != nil {
			return err
		}
		p.ID = ledger.NewID()
		ev := &ledger.Event{ID: p.ID, Actor: actor, Verb: ledger.Drafted, TS: e.Now().UnixMilli()}
		ev.SetData(p)
		return tx.Emit(ev)
	})
	return p, err
}

// Decision events reference the immutable draft. Publication is itself the
// acceptance decision, so a pending draft cannot be accepted twice.
func proposal(x ledger.Execer, id string) (*Proposal, error) {
	ev, err := ledger.Get(x, id)
	if err != nil {
		return nil, err
	}
	if ev.Verb != ledger.Drafted {
		return nil, errors.New("not a draft")
	}
	var p Proposal
	if err := ev.DataInto(&p); err != nil {
		return nil, err
	}
	var verb string
	err = x.QueryRow(`SELECT verb FROM event WHERE ref_id=? AND verb IN (?,?,?) ORDER BY id DESC LIMIT 1`, id, ledger.Proposed, ledger.Rejected, ledger.Withdrawn).Scan(&verb)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		p.Status = "pending"
	case err != nil:
		return nil, err
	case verb == ledger.Proposed:
		p.Status = "accepted"
	default:
		p.Status = verb
	}
	return &p, nil
}

func (e *Engine) Proposal(id string) (*Proposal, error) { return proposal(e.DB, id) }

func (e *Engine) ReviewDraft(reviewer, id, action string) (*Proposal, error) {
	defer e.Cat.Invalidate()
	var p *Proposal
	err := e.Runner.Write(func(tx *model.Tx) error {
		var err error
		p, err = proposal(tx, id)
		if err != nil {
			return err
		}
		required := "pending"
		if action == "withdraw" {
			required = "accepted"
		}
		if p.Status != required {
			return ErrProposalConflict
		}
		decision := &ledger.Event{Actor: reviewer, RefID: id, TS: e.Now().UnixMilli()}
		switch action {
		case "accept":
			if err := e.checkDraft(tx, p, true); err != nil {
				return err
			}
			if _, err := e.publish(tx, reviewer, p.Source, catalog.NoteBatch{Notes: p.Notes}, id); err != nil {
				return err
			}
			for _, n := range p.Notes {
				var active bool
				if err := tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM card WHERE note_id=? AND status='active')`, n.ID).Scan(&active); err != nil {
					return err
				}
				if !active {
					return fmt.Errorf("note %s creates no cards", n.ID)
				}
			}
			p.Status = "accepted"
			return nil
		case "reject":
			decision.Verb = ledger.Rejected
		case "withdraw":
			// Retire only the accepted IDs. The publication, vocabulary, and all
			// learning history remain available to replay and inspection.
			for _, n := range p.Notes {
				ok, err := e.Cat.RetireNote(tx, n.ID, p.Source, decision.TS)
				if err != nil {
					return err
				}
				if ok {
					if err := tx.Emit(&ledger.Event{Actor: reviewer, Verb: ledger.Retired, NoteID: n.ID, TS: decision.TS, RefID: id}); err != nil {
						return err
					}
				}
			}
			decision.Verb = ledger.Withdrawn
		default:
			return errors.New("expected accept, reject or withdraw")
		}
		p.Status = decision.Verb
		return tx.Emit(decision)
	})
	return p, err
}
