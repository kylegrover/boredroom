package engine_test

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	gofsrs "github.com/open-spaced-repetition/go-fsrs/v3"

	"github.com/kylegrover/boredroom/core/catalog"
	"github.com/kylegrover/boredroom/core/config"
	"github.com/kylegrover/boredroom/core/engine"
	"github.com/kylegrover/boredroom/core/ledger"
	"github.com/kylegrover/boredroom/core/model"
	"github.com/kylegrover/boredroom/plugins/fsrs"
)

func review(t *testing.T, e *engine.Engine, card string, at time.Time, grade int) *ledger.Event {
	t.Helper()
	ev := &ledger.Event{Verb: ledger.Answered, CardID: card, TS: at.UnixMilli(), Correct: ledger.Bool(grade > 1), Grade: ledger.Int(grade)}
	ev.SetData(map[string]any{"observation_id": ledger.NewID(), "format": "typed", "unaided": true})
	id, err := e.AppendEvent("me", ev)
	if err != nil {
		t.Fatal(err)
	}
	stored, err := ledger.Get(e.DB, id)
	if err != nil {
		t.Fatal(err)
	}
	return stored
}

func decision(t *testing.T, ev *ledger.Event) fsrs.Decision {
	t.Helper()
	var d struct {
		Scheduler fsrs.Decision `json:"scheduler"`
	}
	if err := ev.DataInto(&d); err != nil {
		t.Fatal(err)
	}
	if d.Scheduler.ProfileID == "" {
		t.Fatal("missing scheduler profile")
	}
	return d.Scheduler
}

func checkDue(t *testing.T, e *engine.Engine, card string, want time.Time) {
	t.Helper()
	var due int64
	if err := e.DB.QueryRow(`SELECT due FROM d_card_memory WHERE card_id=?`, card).Scan(&due); err != nil {
		t.Fatal(err)
	}
	if due != want.UnixMilli() {
		t.Errorf("due %v, want %v", time.UnixMilli(due).UTC(), want)
	}
}

func TestSchedulerReplayAfterDefaultChange(t *testing.T) {
	for _, schedule := range []string{"srs", "daily"} {
		t.Run(schedule, func(t *testing.T) {
			// Simulate a new release's defaults or moving to a different server.
			key, original, changed := "memory.maximum_interval", any(36500.0), any(2.0)
			at := time.Date(2026, 3, 29, 0, 30, 0, 0, time.UTC)
			want := at.AddDate(0, 0, 16)
			if schedule == "daily" {
				key, original, changed = "timezone", "Europe/Madrid", "UTC"
				want = time.Date(2026, 3, 29, 22, 0, 0, 0, time.UTC) // DST starts today
			}
			prev := config.Defaults[key]
			t.Cleanup(func() { config.Defaults[key] = prev })
			config.Defaults[key] = original
			dir := t.TempDir()
			e := openAt(t, dir)
			b := wordBatch()
			tmpl := b.Kinds[0].Templates["recall"]
			tmpl.Schedule = schedule
			b.Kinds[0].Templates["recall"] = tmpl
			card := presentWord(t, e, b).View.CardID
			d := decision(t, review(t, e, card, at, 4))
			if d.DueMS == nil || *d.DueMS != want.UnixMilli() {
				t.Fatalf("wrong recorded due: %+v", d)
			}
			if schedule == "daily" {
				if d.Profile.Zone != "Europe/Madrid" || d.Profile.Policy != "daily/v1" || d.Profile.Parameters != nil {
					t.Errorf("daily profile: %+v", d.Profile)
				}
			} else {
				if d.Profile.Implementation != "go-fsrs/v3@v3.3.1" || d.Profile.Parameters == nil || *d.Profile.Parameters != gofsrs.DefaultParam() || d.Rating != gofsrs.Easy {
					t.Fatalf("unexpected FSRS decision: %+v", d)
				}
				// Changing this fixture requires reviewing the implementation and policy IDs.
				// srs/v2 (choice picks rate Hard) replaced the srs/v1 profile 28a5bdea…; old
				// srs/v1 reviews keep their recorded ID and still validate.
				if d.ProfileID != "3576f428e12206ddf6c433b0c4fe7606b772f8cacf7da1fbcb8742e254ef48a8" {
					t.Fatalf("unexpected default FSRS profile: %s", d.ProfileID)
				}
			}
			checkDue(t, e, card, want)
			if err := e.Close(); err != nil {
				t.Fatal(err)
			}
			config.Defaults[key] = changed
			e = openAt(t, dir)
			if err := e.RebuildCatalog(); err != nil {
				t.Fatal(err)
			}
			checkDue(t, e, card, want)
		})
	}
}

func TestSchedulerCorrection(t *testing.T) {
	e := open(t)
	c := presentWord(t, e, wordBatch())
	answerRight(t, e, c)
	first := onlyEvent(t, e, ledger.Answered)
	at := first.Time().UTC().Add(10 * time.Minute)
	second := review(t, e, c.View.CardID, at, 3)
	a, b := decision(t, first), decision(t, second)
	if a.DueMS == nil || *a.DueMS != at.UnixMilli() || a.Rating != gofsrs.Good || a.ProfileID != b.ProfileID ||
		b.Rating != gofsrs.Good || b.DueMS == nil || *b.DueMS != at.AddDate(0, 0, 4).UnixMilli() {
		t.Fatalf("unexpected decisions: %+v then %+v", a, b)
	}
	checkDue(t, e, c.View.CardID, time.UnixMilli(*b.DueMS))
	if err := e.Void("me", first.ID, "correction"); err != nil {
		t.Fatal(err)
	}
	checkDue(t, e, c.View.CardID, at.Add(10*time.Minute))
	stored, err := ledger.Get(e.DB, second.ID)
	if err != nil || string(stored.Data) != string(second.Data) {
		t.Fatalf("correction changed original decision: %v", err)
	}
}

func TestSchedulerEffectiveParameters(t *testing.T) {
	e := open(t)
	card := presentWord(t, e, wordBatch()).View.CardID
	if _, err := e.SetConfig("me", map[string]any{"memory.desired_retention": 0.85, "memory.maximum_interval": 5.0}, false); err != nil {
		t.Fatal(err)
	}
	weights := gofsrs.DefaultWeights()
	weights[3] = 8.5
	params := &ledger.Event{Actor: "system", Verb: ledger.ParamsSet}
	params.SetData(fsrs.Params{Model: "fsrs", Weights: weights[:]})
	if err := e.Runner.Write(func(tx *model.Tx) error { return tx.Emit(params) }); err != nil {
		t.Fatal(err)
	}
	at := e.Now()
	d := decision(t, review(t, e, card, at, 4))
	p := d.Profile.Parameters
	if p == nil || p.RequestRetention != 0.85 || p.MaximumInterval != 5 || p.W != weights {
		t.Fatalf("wrong effective parameters: %+v", p)
	}
	checkDue(t, e, card, at.AddDate(0, 0, 5))
	before := dump(t, e)["d_card_memory"]
	// Withdrawing the weights changes future reviews, not past inputs.
	if err := e.Void("me", params.ID, "withdraw weights"); err != nil {
		t.Fatal(err)
	}
	if after := dump(t, e)["d_card_memory"]; after != before {
		t.Fatalf("withdrawal rewrote memory: %s -> %s", before, after)
	}
	d2 := decision(t, review(t, e, card, at.AddDate(0, 0, 5), 3))
	if d2.ProfileID == d.ProfileID || d2.Profile.Parameters == nil || d2.Profile.Parameters.W != gofsrs.DefaultWeights() {
		t.Fatal("new review did not use restored weights")
	}
}

func TestSchedulerReplayRejectsDamagedProfile(t *testing.T) {
	e := open(t)
	card := presentWord(t, e, wordBatch()).View.CardID
	ev := review(t, e, card, e.Now(), 4)
	before := dump(t, e)["d_card_memory"]
	// Append a malformed copy rather than altering the original ledger row.
	ev.ID = ""
	ev.Data = json.RawMessage(strings.Replace(string(ev.Data), `"MaximumInterval":36500`, `"MaximumInterval":1`, 1))
	if err := ledger.Append(e.DB, ev); err != nil {
		t.Fatal(err)
	}
	if err := e.Runner.Rebuild(); err == nil || !strings.Contains(err.Error(), "scheduler profile checksum") {
		t.Fatalf("expected checksum failure, got %v", err)
	}
	if dump(t, e)["d_card_memory"] != before {
		t.Error("failed replay replaced memory")
	}
}

func TestSchedulerPolicies(t *testing.T) {
	for _, tc := range []struct {
		schedule, action, verb, policy string
		rating                         gofsrs.Rating
	}{
		{"srs", "reveal", ledger.Revealed, "none/v1", 0},
		{"srs", "know", ledger.Asserted, "none/v1", 0},
		{"once", "finish", ledger.Finished, "done/v1", 0},
		{"srs", "ack", ledger.Answered, "none/v1", 0},
	} {
		t.Run(tc.action, func(t *testing.T) {
			e := open(t)
			b := wordBatch()
			tmpl := b.Kinds[0].Templates["recall"]
			tmpl.Schedule = tc.schedule
			switch tc.action {
			case "finish":
				tmpl.Exercise, tmpl.URL = "read", "https://example.com"
			case "ack":
				tmpl.Exercise = "fact"
			}
			b.Kinds[0].Templates["recall"] = tmpl
			if _, err := e.ApplyBatch("agent:helper", "agent:helper", b); err != nil {
				t.Fatal(err)
			}
			s, err := e.StartSession("me", true, "test")
			if err != nil {
				t.Fatal(err)
			}
			c, err := e.Advance("me", s.ID)
			if err != nil || c == nil {
				t.Fatalf("missing %s exercise: %v", tmpl.Exercise, err)
			}
			if _, err := e.Respond("me", c.Session.ID, c.Session.AttemptID, engine.Action{Kind: tc.action}); err != nil {
				t.Fatal(err)
			}
			d := decision(t, onlyEvent(t, e, tc.verb))
			if d.Profile.Policy != tc.policy || d.Rating != tc.rating || (d.DueMS != nil) != (tc.rating != 0) {
				t.Fatalf("unexpected decision: %+v", d)
			}
			if err := e.Runner.Rebuild("fsrs"); err != nil {
				t.Fatal(err)
			}
			if got := dump(t, e)["d_card_memory"]; (got == "") != (tc.policy == "none/v1") {
				t.Fatalf("unexpected memory: %s", got)
			}
		})
	}
}

func TestSchedulerNever(t *testing.T) {
	e := open(t)
	b := wordBatch()
	tmpl := b.Kinds[0].Templates["recall"]
	tmpl.Schedule = "never"
	b.Kinds[0].Templates["recall"] = tmpl
	if _, err := e.ApplyBatch("agent:helper", "agent:helper", b); err != nil {
		t.Fatal(err)
	}
	d := decision(t, review(t, e, "helper:one#recall", e.Now(), 4))
	if d.Profile.Policy != "none/v1" || d.DueMS != nil || dump(t, e)["d_card_memory"] != "" {
		t.Fatalf("scheduled a never card: %+v", d)
	}
}

func TestSchedulerReserved(t *testing.T) {
	e := open(t)
	c := presentWord(t, e, wordBatch())
	ev := &ledger.Event{Verb: ledger.Answered, CardID: c.View.CardID, Correct: ledger.Bool(true), Data: json.RawMessage(`{"observation_id":"reserved","Scheduler":{"due_ms":1}}`)}
	if _, err := e.AppendEvent("me", ev); err == nil {
		t.Error("client supplied a scheduler decision")
	}
}

// srs/v2: a correct pick from shown options is a pass with a smaller
// stability gain (Hard) than producing the answer (Good). A review written
// under srs/v1 keeps its Good on replay.
func TestSchedulerChoiceIsWeaker(t *testing.T) {
	e := open(t)
	b := wordBatch()
	tmpl := b.Kinds[0].Templates["recall"]
	tmpl.Formats = []string{"typed", "choice"}
	tmpl.Options = &catalog.OptionsSpec{From: "word", N: 3}
	b.Kinds[0].Templates["recall"] = tmpl
	b.Notes = append(b.Notes, catalog.NoteIn{Key: "two", Kind: "helper/word", Fields: map[string]any{"word": "green", "meaning": "Color of grass"}})
	if _, err := e.ApplyBatch("agent:helper", "agent:helper", b); err != nil {
		t.Fatal(err)
	}
	if _, err := e.SetConfig("me", map[string]any{"formats": map[string]any{"demo": "choice"}}, false); err != nil {
		t.Fatal(err)
	}
	s, err := e.StartSession("me", false, "test")
	if err != nil {
		t.Fatal(err)
	}
	c, err := e.Advance("me", s.ID)
	if err != nil || c == nil || c.View.Exercise != "choice" {
		t.Fatalf("want a choice card: %+v %v", c, err)
	}
	answerRight(t, e, c)
	ev := onlyEvent(t, e, ledger.Answered)
	d := decision(t, ev)
	if d.Profile.Policy != "srs/v2" || d.Rating != gofsrs.Hard {
		t.Fatalf("choice pass should be srs/v2 Hard: %+v", d)
	}
	hardDue := *d.DueMS

	// The same review as recorded before srs/v2 existed: Good under srs/v1.
	// It must validate and schedule as it always did.
	var data map[string]any
	if err := ev.DataInto(&data); err != nil {
		t.Fatal(err)
	}
	sch := data["scheduler"].(map[string]any)
	prof := sch["profile"].(map[string]any)
	prof["policy"] = "srs/v1"
	sch["rating"] = int(gofsrs.Good)
	p := fsrs.Profile{Policy: "srs/v1", Implementation: d.Profile.Implementation, Parameters: d.Profile.Parameters}
	id, err := p.ID()
	if err != nil {
		t.Fatal(err)
	}
	sch["profile_id"] = id
	f := gofsrs.NewFSRS(*d.Profile.Parameters)
	sch["due_ms"] = f.Next(gofsrs.NewCard(), ev.Time().UTC(), gofsrs.Good).Card.Due.UnixMilli()
	// The ledger is append-only, so replay the old-style copy into a second
	// instance holding the same content.
	e2 := open(t)
	if _, err := e2.ApplyBatch("agent:helper", "agent:helper", b); err != nil {
		t.Fatal(err)
	}
	ev.ID, ev.Data = "", json.RawMessage(mustJSON(t, data))
	if err := ledger.Append(e2.DB, ev); err != nil {
		t.Fatal(err)
	}
	if err := e2.Runner.Rebuild("fsrs"); err != nil {
		t.Fatalf("srs/v1 choice review no longer replays: %v", err)
	}
	var due int64
	if err := e2.DB.QueryRow(`SELECT due FROM d_card_memory WHERE card_id=?`, c.View.CardID).Scan(&due); err != nil {
		t.Fatal(err)
	}
	if due != sch["due_ms"].(int64) || due <= hardDue {
		t.Fatalf("v1 replay due %d, want %d (later than v2 Hard %d)", due, sch["due_ms"], hardDue)
	}
}

func mustJSON(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}
