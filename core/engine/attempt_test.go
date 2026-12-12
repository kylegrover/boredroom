package engine_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/kylegrover/boredroom/core/engine"
	"github.com/kylegrover/boredroom/core/exercise"
	"github.com/kylegrover/boredroom/core/judge"
	"github.com/kylegrover/boredroom/core/ledger"
	"github.com/kylegrover/boredroom/core/session"
)

func TestDirectIntegrity(t *testing.T) {
	e := open(t)
	c := presentWord(t, e, wordBatch())
	input := func() *ledger.Event {
		ev := &ledger.Event{Verb: ledger.Answered, CardID: c.View.CardID, Correct: ledger.Bool(true)}
		ev.SetData(map[string]any{"observation_id": "first"})
		return ev
	}
	for name, change := range map[string]func(*ledger.Event){
		"session": func(ev *ledger.Event) { ev.SessionID = c.Session.ID }, "cardless": func(ev *ledger.Event) { ev.CardID = "" }, "reference": func(ev *ledger.Event) { ev.RefID = c.Session.AttemptID }, "grade": func(ev *ledger.Event) { ev.Grade = ledger.Int(5) }, "contradiction": func(ev *ledger.Event) { ev.Grade = ledger.Int(1) }, "missing": func(ev *ledger.Event) { ev.Data = nil }, "options": func(ev *ledger.Event) { ev.SetData(map[string]any{"observation_id": "first", "options": -1}) },
	} {
		ev := input()
		change(ev)
		if _, err := e.AppendEvent("me", ev); err == nil {
			t.Errorf("accepted %s", name)
		}
	}
	id, err := e.AppendEvent("me", input())
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if _, err := e.AppendEvent("me", input()); err == nil {
			t.Fatal("duplicate accepted")
		}
		other := input()
		other.Correct = ledger.Bool(false)
		if _, err := e.AppendEvent("me", other); err == nil {
			t.Fatal("conflicting retry accepted")
		}
		if voided, err := ledger.IsVoided(e.DB, id); err != nil {
			t.Fatal(err)
		} else if !voided {
			if err := e.Void("me", id, "correction"); err != nil {
				t.Fatal(err)
			}
		}
	}
	onlyEvent(t, e, ledger.Answered)
}

func TestAttemptIntegrity(t *testing.T) {
	for _, kind := range []string{"ack", "finish", "open", "know", "void"} {
		t.Run(kind, func(t *testing.T) {
			e := open(t)
			c := presentWord(t, e, wordBatch())
			sid := c.Session.ID
			act := func(kind string) error {
				_, err := e.Respond("me", sid, c.View.CardID, c.Session.AttemptID, engine.Action{Kind: kind, Response: exercise.Response{Value: "blue"}})
				return err
			}
			switch kind {
			case "know":
				if err := act(kind); err != nil {
					t.Fatal(err)
				}
				st, err := session.Get(e.DB, sid)
				if err != nil || st.Skipped != 0 || st.CurrentCard != "" {
					t.Fatalf("assertion must close without a skip: %+v %v", st, err)
				}
			case "void":
				if err := act("answer"); err != nil {
					t.Fatal(err)
				}
				if err := e.Void("me", onlyEvent(t, e, ledger.Answered).ID, "misgraded"); err != nil {
					t.Fatal(err)
				}
				if err := act("answer"); !errors.Is(err, engine.ErrStaleCard) {
					t.Fatalf("void resurrected attempt: %v", err)
				}
			default:
				if err := act(kind); err == nil {
					t.Fatalf("typed accepted %s", kind)
				}
			}
		})
	}
}

func TestConcurrentAttempts(t *testing.T) {
	for _, other := range []string{"blue", "red", "skip"} {
		t.Run(other, func(t *testing.T) {
			dir := t.TempDir()
			e := openAt(t, dir)
			if _, err := e.ApplyBatch("agent:helper", "agent:helper", wordBatch()); err != nil {
				t.Fatal(err)
			}
			s, err := e.StartSession("me", true, "test")
			if err != nil {
				t.Fatal(err)
			}
			type result struct {
				c   *engine.Shown
				err error
			}
			advances := make(chan result, 2)
			for range 2 {
				go func() { c, err := e.Advance("me", s.ID); advances <- result{c, err} }()
			}
			first, second := <-advances, <-advances
			if first.err != nil || second.err != nil || first.c == nil || second.c == nil || first.c.Session.AttemptID != second.c.Session.AttemptID {
				t.Fatalf("advances: %+v %+v", first, second)
			}
			p := first.c
			if p.Session.AttemptID != onlyEvent(t, e, ledger.Presented).ID {
				t.Fatal("wrong attempt")
			}
			results := make(chan error, 2)
			for _, v := range []string{"blue", other} {
				go func() {
					a := engine.Action{Kind: "answer", Response: exercise.Response{Value: v}}
					if v == "skip" {
						a.Kind = "skip"
					}
					_, err := e.Respond("me", s.ID, p.View.CardID, p.Session.AttemptID, a)
					results <- err
				}()
			}
			a, b := <-results, <-results
			if a != nil {
				a, b = b, a
			}
			if a != nil || !errors.Is(b, engine.ErrStaleCard) {
				t.Fatalf("expected one winner, got %v and %v", a, b)
			}
			st, err := session.Get(e.DB, s.ID)
			if err != nil || st.Answered+st.Skipped != 1 || st.AttemptID != "" {
				t.Fatalf("state: %+v %v", st, err)
			}
			if err := e.Close(); err != nil {
				t.Fatal(err)
			}
			e = openAt(t, dir)
			for range 2 {
				got, err := session.Get(e.DB, s.ID)
				if err != nil || *got != *st {
					t.Fatalf("state drift: %+v %v", got, err)
				}
				if err := e.Runner.Rebuild(); err != nil {
					t.Fatal(err)
				}
			}
		})
	}
}

func TestLateJudge(t *testing.T) {
	for _, winner := range []string{"skip", "end", "answer", "edit"} {
		t.Run(winner, func(t *testing.T) {
			e := open(t)
			b := wordBatch()
			tmpl := b.Kinds[0].Templates["recall"]
			tmpl.Judge = true
			b.Kinds[0].Templates["recall"] = tmpl
			c := presentWord(t, e, b)
			j := blockingJudge{make(chan struct{}), make(chan struct{})}
			e.Judge = j
			respond := func(kind, value string) error {
				_, err := e.Respond("me", c.Session.ID, c.View.CardID, c.Session.AttemptID, engine.Action{Kind: kind, Response: exercise.Response{Value: value}})
				return err
			}
			done := make(chan error, 1)
			go func() { done <- respond("answer", "different") }()
			select {
			case <-j.started:
			case err := <-done:
				t.Fatalf("no judge: %v", err)
			case <-time.After(3 * time.Second):
				t.Fatal("judge did not start")
			}
			var err error
			if winner == "edit" {
				b.Notes[0].Fields["word"] = "green"
				_, err = e.ApplyBatch("agent:helper", "agent:helper", b)
			} else {
				err = respond(winner, "blue")
			}
			close(j.release)
			if err != nil {
				t.Fatal(err)
			}
			want := engine.ErrStaleCard
			if winner == "end" {
				want = engine.ErrSessionEnded
			}
			if err := <-done; !errors.Is(err, want) {
				t.Fatalf("late judge: %v", err)
			}
			if err := respond("answer", "different"); !errors.Is(err, want) {
				t.Fatalf("retry: %v", err)
			}
			answers, err := ledger.List(e.DB, ledger.Filter{Verb: ledger.Answered})
			if err != nil || len(answers) > 1 || len(answers) == 1 && answers[0].Response != "blue" {
				t.Fatalf("answers: %v %v", answers, err)
			}
		})
	}
}

type blockingJudge struct{ started, release chan struct{} }

func (j blockingJudge) Accepts(ctx context.Context, _ judge.Question) (bool, error) {
	close(j.started)
	select {
	case <-j.release:
		return true, nil
	case <-ctx.Done():
		return false, ctx.Err()
	}
}
