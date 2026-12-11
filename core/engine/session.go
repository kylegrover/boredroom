package engine

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/kylegrover/boredroom/core/catalog"
	"github.com/kylegrover/boredroom/core/config"
	"github.com/kylegrover/boredroom/core/exercise"
	"github.com/kylegrover/boredroom/core/judge"
	"github.com/kylegrover/boredroom/core/ledger"
	"github.com/kylegrover/boredroom/core/model"
	"github.com/kylegrover/boredroom/core/session"
	"github.com/kylegrover/boredroom/plugins/interest"
)

// ErrSessionEnded is returned when acting on a finished session.
var ErrSessionEnded = errors.New("session has ended")

// ErrStaleCard is returned when a response names a card that is not the
// session's current card (a double submit or an old tab).
var ErrStaleCard = errors.New("that card is no longer current")

// Shown is a card on screen.
type Shown struct {
	Session   *session.State      `json:"session,omitempty"`
	View      *exercise.View      `json:"view,omitempty"`
	Presented *exercise.Presented `json:"presented,omitempty"`
	Position  int                 `json:"position"` // 1-based
	Pool      string              `json:"pool"`
}

// StartOptions shape a new session.
type StartOptions struct {
	Extra bool   // past the daily new-card limit
	Via   string // page | api
	Topic string // only cards under this concept, e.g. music.chords
}

// StartSession writes session_started.
func (e *Engine) StartSession(actor string, extra bool, via string) (*session.State, error) {
	return e.StartSessionWith(actor, StartOptions{Extra: extra, Via: via})
}

// StartSessionWith starts a session with options, such as one topic.
func (e *Engine) StartSessionWith(actor string, o StartOptions) (*session.State, error) {
	if o.Topic != "" && !catalog.ValidConceptID(o.Topic) {
		return nil, fmt.Errorf("invalid topic %q", o.Topic)
	}
	id := ledger.NewID()
	size := int(config.Float(e.DB, "session.size"))
	if size < 1 {
		size = 5
	}
	err := e.Runner.Write(func(tx *model.Tx) error {
		ev := &ledger.Event{Actor: actor, Verb: ledger.SessionStart, SessionID: id, TS: e.Now().UnixMilli()}
		ev.SetData(session.StartData{Size: size, Extra: o.Extra, Via: o.Via, Topic: o.Topic})
		return tx.Emit(ev)
	})
	if err != nil {
		return nil, err
	}
	return session.Get(e.DB, id)
}

// OpenSession returns the latest session if it is still open and recent
// enough to resume, or nil.
func (e *Engine) OpenSession() (*session.State, error) {
	s, err := session.Latest(e.DB)
	if err != nil || s == nil || s.Ended != 0 {
		return nil, err
	}
	resume := time.Duration(config.Float(e.DB, "session.resume_minutes")) * time.Minute
	if e.Now().Sub(time.UnixMilli(s.LastAt)) > resume {
		return nil, nil
	}
	return s, nil
}

// ResumeOrStart continues the latest session if it is open and recent,
// otherwise starts a new one. This is what opening the page does.
func (e *Engine) ResumeOrStart(actor string) (*session.State, error) {
	s, err := session.Latest(e.DB)
	if err != nil {
		return nil, err
	}
	resume := time.Duration(config.Float(e.DB, "session.resume_minutes")) * time.Minute
	if s != nil && s.Ended == 0 {
		if e.Now().Sub(time.UnixMilli(s.LastAt)) <= resume {
			return s, nil
		}
		if err := e.EndSession(actor, s.ID, "idle"); err != nil {
			return nil, err
		}
	}
	return e.StartSession(actor, false, "page")
}

// EndSession writes session_ended (once).
func (e *Engine) EndSession(actor, id, reason string) error {
	return e.Runner.Write(func(tx *model.Tx) error {
		s, err := session.Get(tx, id)
		if err != nil {
			return err
		}
		if s.Ended != 0 {
			return nil
		}
		ev := &ledger.Event{Actor: actor, Verb: ledger.SessionEnd, SessionID: id, TS: e.Now().UnixMilli()}
		ev.SetData(session.EndData{Reason: reason})
		return tx.Emit(ev)
	})
}

// Current returns the card on screen for a session, presenting the next one
// if none is. It returns nil when the session is over (and ends it).
func (e *Engine) Current(actor, sessionID string) (*Shown, error) {
	s, err := session.Get(e.DB, sessionID)
	if err != nil {
		return nil, err
	}
	if s.Ended != 0 {
		return nil, nil
	}
	if s.CurrentCard != "" {
		return e.renderCurrent(s)
	}
	var shownCard *Shown
	err = e.Runner.Write(func(tx *model.Tx) error {
		s, err := session.Get(tx, sessionID)
		if err != nil {
			return err
		}
		for attempt := 0; attempt < 5; attempt++ {
			pick, err := session.Next(tx, s, e.Now(), e.Rand)
			if err != nil {
				return err
			}
			if pick == nil {
				reason := "done"
				if s.Shown == 0 {
					reason = "empty"
				} else if s.Shown < s.Size {
					reason = "caught-up"
				}
				ev := &ledger.Event{Actor: actor, Verb: ledger.SessionEnd, SessionID: s.ID, TS: e.Now().UnixMilli()}
				ev.SetData(session.EndData{Reason: reason})
				return tx.Emit(ev)
			}
			l, err := exercise.Load(tx, e.Cat, pick.CardID)
			if err != nil {
				return err
			}
			format := exercise.ChooseFormat(config.Formats(tx), l.Card, l.T, e.Rand)
			p, err := exercise.Prepare(tx, e.Cat, l, format, e.Rand)
			if err != nil {
				// A card that can't be shown (bad data) is skipped, not fatal.
				ev := &ledger.Event{Actor: "system", Verb: ledger.Rated, CardID: pick.CardID, SessionID: s.ID}
				ev.SetData(map[string]string{"rating": "bad", "why": err.Error()})
				if err := tx.Emit(ev); err != nil {
					return err
				}
				continue
			}
			ev := &ledger.Event{Actor: actor, Verb: ledger.Presented, CardID: pick.CardID, NoteID: l.Note.ID,
				SessionID: s.ID, TS: e.Now().UnixMilli()}
			ev.SetData(presentedData{Presented: *p, Pool: pick.Pool, Predicted: pick.Predicted})
			if err := tx.Emit(ev); err != nil {
				return err
			}
			v, err := exercise.Render(tx, e.Cat, l, p)
			if err != nil {
				return err
			}
			s2, _ := session.Get(tx, s.ID)
			shownCard = &Shown{Session: s2, View: v, Presented: p, Position: s2.Shown, Pool: pick.Pool}
			return nil
		}
		return errors.New("no showable card after several tries")
	})
	return shownCard, err
}

type presentedData struct {
	exercise.Presented
	Pool      string  `json:"pool,omitempty"`
	Predicted float64 `json:"predicted,omitempty"`
}

func (e *Engine) lastPresented(x ledger.Execer, sessionID, cardID string) (*ledger.Event, *presentedData, error) {
	evs, err := ledger.List(x, ledger.Filter{SessionID: sessionID, CardID: cardID, Verb: ledger.Presented, Desc: true, Limit: 1})
	if err != nil {
		return nil, nil, err
	}
	if len(evs) == 0 {
		return nil, nil, sql.ErrNoRows
	}
	var d presentedData
	if err := evs[0].DataInto(&d); err != nil {
		return nil, nil, err
	}
	return evs[0], &d, nil
}

func (e *Engine) renderCurrent(s *session.State) (*Shown, error) {
	_, d, err := e.lastPresented(e.DB, s.ID, s.CurrentCard)
	if err != nil {
		return nil, err
	}
	l, err := exercise.Load(e.DB, e.Cat, s.CurrentCard)
	if err != nil {
		return nil, err
	}
	v, err := exercise.Render(e.DB, e.Cat, l, &d.Presented)
	if err != nil {
		return nil, err
	}
	return &Shown{Session: s, View: v, Presented: &d.Presented, Position: s.Shown, Pool: d.Pool}, nil
}

// Action is something the learner did to the current card.
type Action struct {
	Kind      string // answer | reveal | skip | open | finish | ack | rate | know | steer
	Response  exercise.Response
	Rating    string // rate: too_easy | too_hard | boring | bad
	Direction string // steer: more | less | off
}

// Outcome is what an action led to.
type Outcome struct {
	Result   *exercise.Result `json:"result,omitempty"`
	Resolved bool             `json:"resolved"` // the card is done; show feedback or the next card
	Message  string           `json:"message"`  // for non-terminal actions, e.g. "Noted: less of Flags"
}

// Respond records an action on the session's current card.
func (e *Engine) Respond(actor, sessionID, cardID string, a Action) (*Outcome, error) {
	out := &Outcome{}
	a.Response.Judged = false // only the engine sets it
	if a.Kind == "answer" {
		a.Response.Judged = e.askJudge(sessionID, cardID, a.Response.Value)
	}
	err := e.Runner.Write(func(tx *model.Tx) error {
		s, err := session.Get(tx, sessionID)
		if err != nil {
			return err
		}
		if s.Ended != 0 {
			return ErrSessionEnded
		}
		if s.CurrentCard == "" || s.CurrentCard != cardID {
			return ErrStaleCard
		}
		pres, pd, err := e.lastPresented(tx, sessionID, cardID)
		if err != nil {
			return err
		}
		l, err := exercise.Load(tx, e.Cat, cardID)
		if err != nil {
			return err
		}
		now := e.Now()
		lat := now.UnixMilli() - pres.TS
		base := func(verb string) *ledger.Event {
			return &ledger.Event{Actor: actor, Verb: verb, CardID: cardID, NoteID: l.Note.ID, SessionID: sessionID,
				TS: now.UnixMilli(), LatencyMS: ledger.Int64(lat)}
		}
		subject := ""
		if len(l.Card.Concepts) > 0 {
			subject = catalog.Subject(l.Card.Concepts[0].ID)
		}
		switch a.Kind {
		case "answer":
			if ex := pd.Presented.ExerciseFor(l.T); (ex == "typed" || ex == "cloze") && strings.TrimSpace(a.Response.Value) == "" {
				return e.reveal(tx, base, l, pd, out)
			}
			res, err := exercise.Grade(tx, e.Cat, l, &pd.Presented, a.Response)
			if err != nil {
				return err
			}
			ev := base(ledger.Answered)
			ev.Correct = res.Correct
			if res.Grade > 0 {
				ev.Grade = ledger.Int(res.Grade)
			}
			ev.Response = a.Response.Value
			if len(a.Response.Values) > 0 {
				ev.Response = strings.Join(a.Response.Values, "\n")
			}
			data := map[string]any{"options": len(pd.Options), "expected": res.Expected, "given": res.Given, "note": res.Note}
			if res.Judged != "" {
				data["judged"] = res.Judged
			}
			ev.SetData(data)
			if err := tx.Emit(ev); err != nil {
				return err
			}
			out.Result, out.Resolved = &res, true
		case "reveal":
			return e.reveal(tx, base, l, pd, out)
		case "ack":
			if err := tx.Emit(base(ledger.Answered)); err != nil {
				return err
			}
			out.Resolved = true
		case "skip":
			if err := tx.Emit(base(ledger.Skipped)); err != nil {
				return err
			}
			out.Resolved = true
		case "open":
			if err := tx.Emit(base(ledger.Opened)); err != nil {
				return err
			}
			out.Message = "Opened in a new tab. Tap Done when you've read it."
		case "finish":
			if err := tx.Emit(base(ledger.Finished)); err != nil {
				return err
			}
			out.Resolved = true
		case "know":
			ev := base(ledger.Asserted)
			ev.SetData(map[string]string{"level": "know"})
			if err := tx.Emit(ev); err != nil {
				return err
			}
			if err := tx.Emit(base(ledger.Skipped)); err != nil {
				return err
			}
			out.Resolved = true
		case "rate":
			switch a.Rating {
			case "too_easy", "too_hard", "boring", "bad":
			default:
				return fmt.Errorf("unknown rating %q", a.Rating)
			}
			ev := base(ledger.Rated)
			ev.SetData(interest.Rating{Rating: a.Rating})
			if err := tx.Emit(ev); err != nil {
				return err
			}
			if a.Rating == "boring" || a.Rating == "bad" {
				if err := tx.Emit(base(ledger.Skipped)); err != nil {
					return err
				}
				out.Resolved = true
			} else {
				out.Message = "Thanks, noted."
			}
		case "steer":
			if subject == "" {
				return errors.New("card has no concept to steer")
			}
			if a.Direction != "more" && a.Direction != "less" && a.Direction != "off" {
				return fmt.Errorf("unknown direction %q", a.Direction)
			}
			ev := &ledger.Event{Actor: actor, Verb: ledger.Steered, ConceptID: subject, CardID: cardID, SessionID: sessionID, TS: now.UnixMilli()}
			ev.SetData(interest.Steer{Direction: a.Direction})
			if err := tx.Emit(ev); err != nil {
				return err
			}
			title := subject
			if c, err := e.Cat.Concept(tx, subject); err == nil {
				title = c.Title
			}
			if a.Direction == "off" {
				if err := tx.Emit(base(ledger.Skipped)); err != nil {
					return err
				}
				out.Resolved = true
			}
			out.Message = fmt.Sprintf("Noted: %s of %s.", map[string]string{"more": "more", "less": "less", "off": "no more"}[a.Direction], title)
		default:
			return fmt.Errorf("unknown action %q", a.Kind)
		}
		return nil
	})
	return out, err
}

func (e *Engine) reveal(tx *model.Tx, base func(string) *ledger.Event, l *exercise.Loaded, pd *presentedData, out *Outcome) error {
	ev := base(ledger.Revealed)
	exp := catalog.First(pd.Expect)
	if ex := pd.Presented.ExerciseFor(l.T); ex != "typed" && ex != "cloze" {
		exp = catalog.First(catalog.Expand(l.T.Answer, l.Note.Fields))
		if exp == "" {
			exp = catalog.First(catalog.FieldString(l.Note.Fields[l.Kind.PrimaryField()]))
		}
	}
	if err := tx.Emit(ev); err != nil {
		return err
	}
	f := false
	out.Result = &exercise.Result{Correct: &f, Grade: 1, Expected: exp, Extra: catalog.Expand(l.T.Extra, l.Note.Fields)}
	out.Resolved = true
	return nil
}

// Steer records more, less, off or on for a concept or prefix.
func (e *Engine) Steer(actor, conceptID, direction string) error {
	if !catalog.ValidConceptID(conceptID) {
		return fmt.Errorf("invalid concept %q", conceptID)
	}
	switch direction {
	case "more", "less", "off", "on":
	default:
		return fmt.Errorf("unknown direction %q", direction)
	}
	return e.Runner.Write(func(tx *model.Tx) error {
		ev := &ledger.Event{Actor: actor, Verb: ledger.Steered, ConceptID: conceptID, TS: e.Now().UnixMilli()}
		ev.SetData(interest.Steer{Direction: direction})
		return tx.Emit(ev)
	})
}

// Assert records "I know this", "some" or "new to me" for a concept.
func (e *Engine) Assert(actor, conceptID, level string) error {
	if !catalog.ValidConceptID(conceptID) {
		return fmt.Errorf("invalid concept %q", conceptID)
	}
	if level != "know" && level != "some" && level != "new" {
		return fmt.Errorf("unknown level %q", level)
	}
	return e.Runner.Write(func(tx *model.Tx) error {
		ev := &ledger.Event{Actor: actor, Verb: ledger.Asserted, ConceptID: conceptID, TS: e.Now().UnixMilli()}
		ev.SetData(map[string]string{"level": level})
		return tx.Emit(ev)
	})
}

// Void cancels an earlier event. Actors other than "me" may void only their
// own events.
func (e *Engine) Void(actor, eventID, reason string) error {
	return e.Runner.Write(func(tx *model.Tx) error {
		ev, err := ledger.Get(tx, eventID)
		if err != nil {
			return fmt.Errorf("event %s: %w", eventID, err)
		}
		if actor != "me" && ev.Actor != actor {
			return errors.New("you may only void your own events")
		}
		if ev.Verb == ledger.Voided {
			return errors.New("cannot void a void")
		}
		if done, _ := ledger.IsVoided(tx, eventID); done {
			return errors.New("already voided")
		}
		v := &ledger.Event{Actor: actor, Verb: ledger.Voided, RefID: eventID}
		v.SetData(map[string]string{"reason": reason})
		return tx.Emit(v)
	})
}

// askJudge asks the AI judge about a typed answer, outside any transaction,
// when the card allows it and fuzzy matching would reject the answer.
func (e *Engine) askJudge(sessionID, cardID, given string) bool {
	given = strings.TrimSpace(given)
	if e.Judge == nil || given == "" || len([]rune(given)) > judge.MaxGiven || !config.Bool(e.DB, "judge.enabled") {
		return false
	}
	_, pd, err := e.lastPresented(e.DB, sessionID, cardID)
	if err != nil {
		return false
	}
	l, err := exercise.Load(e.DB, e.Cat, cardID)
	if err != nil || !l.T.Judge {
		return false
	}
	ex := pd.Presented.ExerciseFor(l.T)
	if ex != "typed" || l.T.GradingFor(ex) != "fuzzy" {
		return false
	}
	expected := catalog.Alternatives(pd.Expect)
	if exercise.FuzzyMatch(given, expected) != exercise.NoMatch {
		return false
	}
	prompt := catalog.Expand(l.T.Title, l.Note.Fields)
	if f, ok := catalog.SoleField(l.T.Prompt); !ok || l.Kind.Fields[f].Type != "image" {
		prompt = strings.TrimSpace(prompt + " " + catalog.Expand(l.T.Prompt, l.Note.Fields))
	}
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
	defer cancel()
	ok, err := e.Judge.Accepts(ctx, judge.Question{Prompt: prompt, Expected: expected, Given: given, Model: config.String(e.DB, "judge.model")})
	return err == nil && ok
}
