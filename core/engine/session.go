package engine

import (
	"context"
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
	"github.com/kylegrover/boredroom/plugins/elo"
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
	Presented *exercise.Presented `json:"-"`
	Position  int                 `json:"position"` // 1-based
	Pool      string              `json:"pool"`
}

// StartOptions shape a new session.
type StartOptions struct {
	ReplaceOpen bool   // explicitly replace the latest round on the page
	Extra       bool   // past the daily new-card limit
	Via         string // page | api
	Topic       string // only cards under this concept, e.g. music.chords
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
	err := e.Runner.Write(func(tx *model.Tx) error {
		size := int(config.Float(tx, "session.size"))
		if size < 1 {
			size = 5
		}
		if o.Topic != "" {
			sets, err := session.Discoveries(tx)
			if err != nil {
				return err
			}
			for _, d := range sets {
				if d.ID == o.Topic {
					size = min(size, max(1, d.Total-d.Done))
					break
				}
			}
		}
		if o.ReplaceOpen {
			latest, err := session.Latest(tx)
			if err != nil {
				return err
			}
			if latest != nil && latest.Ended == 0 {
				end := &ledger.Event{Actor: actor, Verb: ledger.SessionEnd, SessionID: latest.ID, TS: e.Now().UnixMilli()}
				end.SetData(session.EndData{Reason: "replaced"})
				if err := tx.Emit(end); err != nil {
					return err
				}
			}
		}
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

// Peek reads one snapshot. A nil card in an open session means an explicit
// advance is needed, including when a revision is no longer valid.
func (e *Engine) Peek(id string) (card *Shown, done bool, err error) {
	tx, err := e.DB.Begin()
	if err != nil {
		return nil, false, err
	}
	defer tx.Rollback()
	s, err := session.Get(tx, id)
	if err != nil {
		return nil, false, err
	}
	if s.Ended != 0 || s.CurrentCard == "" {
		return nil, s.Ended != 0, nil
	}
	p, err := e.loadPresentation(tx, s)
	if errors.Is(err, ErrStaleCard) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	return p.shown(s), false, nil
}

func (p *presentation) shown(s *session.State) *Shown {
	return &Shown{Session: s, View: p.view, Presented: &p.data.Presented, Position: s.Shown, Pool: p.data.Pool}
}

// Advance resumes an existing presentation or picks the next card. It
// returns nil when the session is over (and ends it).
func (e *Engine) Advance(actor, sessionID string) (*Shown, error) {
	var shownCard *Shown
	err := e.Runner.Write(func(tx *model.Tx) error {
		s, err := session.Get(tx, sessionID)
		if err != nil || s.Ended != 0 {
			return err
		}
		if s.CurrentCard != "" {
			p, err := e.loadPresentation(tx, s)
			if err == nil {
				shownCard = p.shown(s)
				return nil
			}
			if !errors.Is(err, ErrStaleCard) {
				return err
			}
			if err := e.invalidate(tx, p); err != nil {
				return err
			}
		}
		for attempt := 0; attempt < 5; attempt++ {
			pick, err := session.Next(tx, e.Cat, s, e.Now(), e.Rand)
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
			format := pick.Format
			if format == "" {
				format = exercise.ChooseFormat(config.Formats(tx), l.Card, l.T, e.Rand)
			}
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
			v, err := exercise.Render(tx, e.Cat, l, p)
			if err != nil {
				return err
			}
			revision, err := fingerprint(l)
			if err != nil {
				return err
			}
			viewHash, err := fingerprint(v)
			if err != nil {
				return err
			}
			ev := &ledger.Event{Actor: actor, Verb: ledger.Presented, V: 2, CardID: pick.CardID, NoteID: l.Note.ID,
				SessionID: s.ID, TS: e.Now().UnixMilli()}
			ev.SetData(presentedData{Presented: *p, Pool: pick.Pool,
				Question:   &questionContext{Format: v.Exercise, Title: v.Title, Prompt: v.Prompt.Text},
				Predicted:  elo.Predict(tx, l.Card, v.OptionCount()),
				Assessment: model.AssessmentFor(l.Card), Revision: revision, ViewHash: viewHash})
			if err := tx.Emit(ev); err != nil {
				return err
			}
			s2, err := session.Get(tx, s.ID)
			if err != nil {
				return err
			}
			shownCard = &Shown{Session: s2, View: v, Presented: p, Position: s2.Shown, Pool: pick.Pool}
			return nil
		}
		return errors.New("no showable card after several tries")
	})
	return shownCard, err
}

// Comment attaches a note to exactly what was shown, even on the answer
// screen after the attempt closed. Never resolve or regrade the card.
func (e *Engine) Comment(actor, sid, attempt, text string) error {
	text = strings.TrimSpace(text)
	if sid == "" || attempt == "" || text == "" || len([]rune(text)) > 1000 {
		return errors.New("a card and a note of 1–1000 characters are required")
	}
	return e.Runner.Write(func(tx *model.Tx) error {
		shown, err := ledger.Get(tx, attempt)
		if err != nil || shown.Verb != ledger.Presented || shown.SessionID != sid {
			return ErrStaleCard
		}
		var p presentedData
		if err := shown.DataInto(&p); err != nil {
			return err
		}
		ev := &ledger.Event{Actor: actor, Verb: ledger.Commented, SessionID: sid, RefID: attempt, CardID: shown.CardID, NoteID: shown.NoteID, Response: text, TS: e.Now().UnixMilli()}
		ev.SetData(p.Question)
		return tx.Emit(ev)
	})
}

// Action is something the learner did to the current card.
type Action struct {
	RemindDays int    // optional one-time reminder for a self-grade
	Kind       string // answer | reveal | skip | open | finish | ack | rate | know | steer
	Response   exercise.Response
	Rating     string // rate: too_easy | too_hard | boring | bad
	Direction  string // steer: more | less | off
}

// Outcome is what an action led to.
type Outcome struct {
	Result   *exercise.Result `json:"result,omitempty"`
	Resolved bool             `json:"resolved"` // the card is done; show feedback or the next card
	Message  string           `json:"message"`  // for non-terminal actions, e.g. "Noted: less of Flags"
}

// Respond records an action on the session's current card.
func (e *Engine) Respond(actor, sessionID, attemptID string, a Action) (*Outcome, error) {
	out := &Outcome{}
	var judgment judgeResult
	a.Response.Judged = false // only the engine sets it
	if a.Kind == "answer" {
		judgment = e.askJudge(sessionID, attemptID, a.Response.Value)
		a.Response.Judged = judgment.verdict == "accepted"
	}
	var invalidated bool
	err := e.Runner.Write(func(tx *model.Tx) error {
		s, err := session.Get(tx, sessionID)
		if err != nil {
			return err
		}
		if s.Ended != 0 {
			return ErrSessionEnded
		}
		if attemptID == "" || s.AttemptID != attemptID || s.CurrentCard == "" {
			return ErrStaleCard
		}
		p, err := e.loadPresentation(tx, s)
		if errors.Is(err, ErrStaleCard) {
			invalidated = true
			return e.invalidate(tx, p)
		}
		if err != nil {
			return err
		}
		return e.resolve(tx, actor, p, a, judgment, out)
	})
	if err == nil && invalidated {
		return nil, ErrStaleCard
	}
	return out, err
}

// resolve grades an already validated presentation in the caller's transaction.
func (e *Engine) resolve(tx *model.Tx, actor string, p *presentation, a Action, judgment judgeResult, out *Outcome) error {
	cardID, sessionID := p.event.CardID, p.event.SessionID
	if a.Kind == "answer" && (p.view.Exercise == "choice" || p.view.Exercise == "map") {
		value, err := p.view.Selection(a.Response.Value)
		if err != nil {
			return err
		}
		a.Response.Value = value
	}
	if err := p.validate(a); err != nil {
		return err
	}
	l, pd := p.loaded, &p.data
	now := e.Now()
	lat := now.UnixMilli() - p.event.TS
	base := func(verb string) *ledger.Event {
		ev := &ledger.Event{Actor: actor, Verb: verb, CardID: cardID, NoteID: l.Note.ID, SessionID: sessionID, TS: now.UnixMilli(), RefID: p.event.ID}
		if sessionID != "" {
			ev.LatencyMS = ledger.Int64(lat)
		}
		return ev
	}
	outcome := func(ev *ledger.Event) error {
		evidence := p.evidence(ev.Verb, judgment)
		if evidence.Kind == "independent" {
			// A practice game may have opened after this question was presented.
			var primed bool
			if err := tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM event WHERE note_id=? AND verb IN (?,?) AND ts>=?)`, ev.NoteID, ledger.GameShown, ledger.GameTurn, min(p.event.TS, now.Add(-session.GameCooldown).UnixMilli())).Scan(&primed); err != nil {
				return err
			}
			if primed {
				evidence.Kind = "practice"
				evidence.Assistance = "recent_game"
				out.Message = "Recently practiced in a game. This answer won’t change your review schedule."
			}
		}
		return e.emitOutcome(tx, ev, pd.Assessment, evidence)
	}
	subject := ""
	if len(l.Card.Concepts) > 0 {
		subject = catalog.Subject(l.Card.Concepts[0].ID)
	}
	switch a.Kind {
	case "answer":
		if ex := pd.Presented.ExerciseFor(l.T); (ex == "typed" || ex == "cloze") && strings.TrimSpace(a.Response.Value) == "" {
			return e.reveal(tx, base(ledger.Revealed), p, out)
		}
		res, err := exercise.Grade(tx, e.Cat, l, &pd.Presented, a.Response)
		if err != nil {
			return err
		}
		data := map[string]any{"options": p.view.OptionCount(), "expected": res.Expected, "given": res.Given, "note": res.Note}
		if a.RemindDays != 0 {
			data["remind_at"] = session.DayStart(tx, now).AddDate(0, 0, a.RemindDays).UnixMilli()
			out.Message = "Self-assessment saved with a reminder."
		}
		if res.Judged != "" {
			data["judged"] = res.Judged
		}
		ev := base(ledger.Answered)
		ev.SetData(data)
		ev.Correct = res.Correct
		if res.Grade > 0 {
			ev.Grade = ledger.Int(res.Grade)
		}
		ev.Response = a.Response.Value
		if len(a.Response.Values) > 0 {
			ev.Response = strings.Join(a.Response.Values, "\n")
		}
		if err := outcome(ev); err != nil {
			return err
		}
		if res.Correct != nil && !*res.Correct {
			res.Map = p.view.Map.Correction(pd.Expect, a.Response.Value)
		}
		out.Result, out.Resolved = &res, true
	case "reveal":
		return e.reveal(tx, base(ledger.Revealed), p, out)
	case "save":
		out.Message = "Saved. It's on the Saved page."
		return tx.Emit(base(ledger.Saved))
	case "end":
		ev := base(ledger.SessionEnd)
		ev.SetData(session.EndData{Reason: "ended"})
		out.Resolved = true
		return tx.Emit(ev)
	case "ack":
		if err := outcome(base(ledger.Answered)); err != nil {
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
		if err := outcome(base(ledger.Finished)); err != nil {
			return err
		}
		out.Resolved = true
	case "know":
		ev := base(ledger.Asserted)
		ev.SetData(map[string]any{"level": "know"})
		if err := outcome(ev); err != nil {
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
		ev := base(ledger.Steered)
		ev.ConceptID = subject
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
}

func (e *Engine) reveal(tx *model.Tx, ev *ledger.Event, p *presentation, out *Outcome) error {
	l, pd := p.loaded, &p.data
	exp := catalog.First(pd.Expect)
	if ex := pd.Presented.ExerciseFor(l.T); ex != "typed" && ex != "cloze" {
		exp = catalog.First(catalog.Expand(l.T.Answer, l.Note.Fields))
		if exp == "" {
			exp = catalog.First(catalog.FieldString(l.Note.Fields[l.Kind.PrimaryField()]))
		}
	}
	if err := e.emitOutcome(tx, ev, pd.Assessment, p.evidence(ev.Verb, judgeResult{})); err != nil {
		return err
	}
	f := false
	out.Result = &exercise.Result{Map: p.view.Map.Correction(pd.Expect, ""), Correct: &f, Grade: 1, Expected: exp, Extra: catalog.ExpandText(l.T.Extra, l.Note.Fields)}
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
		switch ev.Verb {
		case ChainStarted, ChainTurn, HigherStarted, HigherTurn, ledger.DailyStarted, ledger.DailyTurn, ledger.GameStarted, ledger.GameShown, ledger.GameTurn, ledger.GameEnded,
			ledger.ThreadStarted, ledger.ThreadStep, ledger.Voided, ledger.Presented, ledger.Invalidated, ledger.SessionStart, ledger.SessionEnd,
			ledger.Drafted, ledger.Rejected, ledger.Withdrawn, ledger.Proposed, ledger.Retired:
			return errors.New("cannot void a structural event")
		}
		if done, _ := ledger.IsVoided(tx, eventID); done {
			return errors.New("already voided")
		}
		v := &ledger.Event{Actor: actor, Verb: ledger.Voided, RefID: eventID}
		v.SetData(map[string]string{"reason": reason})
		if err := tx.Emit(v); err != nil {
			return err
		}
		// Removing evidence must not resurrect the old presentation on replay.
		if ev.SessionID != "" && ev.RefID != "" {
			switch ev.Verb {
			case ledger.Answered, ledger.Finished, ledger.Revealed, ledger.Skipped, ledger.Asserted:
				close := &ledger.Event{Actor: "system", Verb: ledger.Invalidated, SessionID: ev.SessionID, CardID: ev.CardID, NoteID: ev.NoteID, RefID: ev.RefID, TS: e.Now().UnixMilli()}
				close.SetData(map[string]string{"reason": "outcome_voided"})
				return tx.Emit(close)
			}
		}
		return nil
	})
}

type judgeResult struct{ model, verdict string }

// askJudge asks the AI judge about a typed answer, outside any transaction,
// when the card allows it and fuzzy matching would reject the answer.
func (e *Engine) askJudge(sessionID, attemptID, given string) judgeResult {
	given = strings.TrimSpace(given)
	if e.Judge == nil || given == "" || len([]rune(given)) > judge.MaxGiven || !config.Bool(e.DB, "judge.enabled") {
		return judgeResult{}
	}
	s, err := session.Get(e.DB, sessionID)
	if err != nil || s.Ended != 0 || s.CurrentCard == "" || attemptID == "" || s.AttemptID != attemptID {
		return judgeResult{}
	}
	p, err := e.loadPresentation(e.DB, s)
	if err != nil || !p.loaded.T.Judge {
		return judgeResult{}
	}
	l, pd := p.loaded, &p.data
	ex := pd.Presented.ExerciseFor(l.T)
	if ex != "typed" || l.T.GradingFor(ex) != "fuzzy" {
		return judgeResult{}
	}
	expected := catalog.Alternatives(pd.Expect)
	if exercise.FuzzyMatch(given, expected) != exercise.NoMatch {
		return judgeResult{}
	}
	prompt := catalog.Expand(l.T.Title, l.Note.Fields)
	if f, ok := catalog.SoleField(l.T.Prompt); !ok || l.Kind.Fields[f].Type != "image" {
		prompt = strings.TrimSpace(prompt + " " + catalog.Expand(l.T.Prompt, l.Note.Fields))
	}
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
	defer cancel()
	result := judgeResult{model: config.String(e.DB, "judge.model"), verdict: "rejected"}
	ok, err := e.Judge.Accepts(ctx, judge.Question{Prompt: prompt, Expected: expected, Given: given, Model: result.model})
	if err != nil {
		result.verdict = "unavailable"
	} else if ok {
		result.verdict = "accepted"
	}
	return result
}

// RoundMiss is one card answered wrong, or revealed, in a round, for the
// recap at the end.
type RoundMiss struct {
	Prompt   string `json:"prompt"`
	Expected string `json:"expected"`
	Given    string `json:"given,omitempty"`
	Revealed bool   `json:"revealed,omitempty"`
	// Image is the question's picture (a flag, an outline), if it had one.
	Image string `json:"image,omitempty"`
}

// RoundMisses lists the round's misses and reveals in the order they came,
// skipping voided answers. The prompt is what was asked at the time; the
// answer is shown in the card's current words. It reads only.
func (e *Engine) RoundMisses(sid string) ([]RoundMiss, error) {
	evs, err := ledger.List(e.DB, ledger.Filter{SessionID: sid})
	if err != nil {
		return nil, err
	}
	voided := map[string]bool{}
	prompts := map[string]string{}
	shown := map[string]exercise.Presented{}
	for _, ev := range evs {
		switch ev.Verb {
		case ledger.Voided:
			voided[ev.RefID] = true
		case ledger.Presented:
			var d presentedData
			if ev.DataInto(&d) == nil && d.Question != nil {
				shown[ev.ID] = d.Presented
				p := strings.TrimSpace(d.Question.Prompt)
				if t := strings.TrimSpace(d.Question.Title); p == "" {
					p = t
				} else if t != "" && !strings.Contains(t, p) {
					p = t + ": " + p
				}
				prompts[ev.ID] = p
			}
		}
	}
	var out []RoundMiss
	for _, ev := range evs {
		if voided[ev.ID] || ev.CardID == "" {
			continue
		}
		missed := ev.Verb == ledger.Answered && ev.Correct != nil && !*ev.Correct
		if !missed && ev.Verb != ledger.Revealed {
			continue
		}
		m := RoundMiss{Prompt: prompts[ev.RefID], Revealed: ev.Verb == ledger.Revealed}
		if l, err := exercise.Load(e.DB, e.Cat, ev.CardID); err == nil {
			m.Expected = catalog.First(catalog.Expand(l.T.Answer, l.Note.Fields))
			if m.Expected == "" {
				m.Expected = catalog.First(catalog.FieldString(l.Note.Fields[l.Kind.PrimaryField()]))
			}
			if p, ok := shown[ev.RefID]; ok {
				if v, err := exercise.Render(e.DB, e.Cat, l, &p); err == nil {
					m.Image = v.Prompt.Image
				}
			}
			// "Which is the flag of X?" shows picture options, not a prompt
			// picture: show the right option.
			if o := l.T.Options; m.Image == "" && o != nil && l.Kind.Fields[o.From].Type == "image" {
				m.Image = exercise.AssetURL(l.Note, catalog.FieldString(l.Note.Fields[o.From]))
			}
		}
		if missed {
			var d struct {
				Given string `json:"given"`
			}
			_ = ev.DataInto(&d)
			m.Given = d.Given
			// A map answer is a place id; name it.
			if strings.Contains(m.Given, ":") && !strings.Contains(m.Given, " ") {
				if n, err := e.Cat.Note(e.DB, m.Given); err == nil && n != nil {
					if k, err := e.Cat.Kind(e.DB, n.KindID); err == nil {
						m.Given = catalog.First(catalog.FieldString(n.Fields[k.PrimaryField()]))
					}
				}
			}
		}
		if m.Expected == "" || m.Prompt == "" {
			continue
		}
		out = append(out, m)
	}
	return out, nil
}
