package engine

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
	"time"

	"github.com/kylegrover/boredroom/core/app"
	"github.com/kylegrover/boredroom/core/catalog"
	"github.com/kylegrover/boredroom/core/config"
	"github.com/kylegrover/boredroom/core/ledger"
	"github.com/kylegrover/boredroom/core/model"
	"github.com/kylegrover/boredroom/core/session"
	"github.com/kylegrover/boredroom/plugins/elo"
	"github.com/kylegrover/boredroom/plugins/fsrs"
	"github.com/kylegrover/boredroom/plugins/interest"
)

// ---- config ----

// ConfigHeader starts an exported config file.
func ConfigHeader() string {
	return app.Name + " settings. Edit and import with `" + app.Name + " config import <file>`.\n" +
		"Only keys you set are listed; anything missing uses its default.\n" +
		"See `" + app.Name + " config show --all` for every key and its meaning."
}

// SetConfig applies a flat set of keys (nil value removes a key).
// With replace, keys not in desired are removed. It returns the changes.
func (e *Engine) SetConfig(actor string, desired map[string]any, replace bool) ([]config.Change, error) {
	var changes []config.Change
	err := e.Runner.Write(func(tx *model.Tx) error {
		cur, err := config.Current(tx)
		if err != nil {
			return err
		}
		var del []config.Change
		for k, v := range desired {
			if v == nil {
				if old, ok := cur[k]; ok {
					del = append(del, config.Change{Key: k, Old: old})
				}
				delete(desired, k)
			}
		}
		changes, err = config.Diff(cur, desired, replace)
		if err != nil {
			return err
		}
		sort.Slice(del, func(i, j int) bool { return del[i].Key < del[j].Key })
		changes = append(changes, del...)
		return config.Emit(tx, actor, changes)
	})
	return changes, err
}

// SetConfigValue sets one key from text, parsing it as YAML so numbers,
// lists and maps work: `set session.size 8`.
func (e *Engine) SetConfigValue(actor, key, raw string) ([]config.Change, error) {
	flat, err := config.ParseYAML([]byte("v: " + raw))
	if err != nil {
		return nil, err
	}
	var v any
	for k, val := range flat {
		if k == "v" {
			v = val
		} else if strings.HasPrefix(k, "v.") {
			// a map value was flattened; rebuild it
			m, _ := v.(map[string]any)
			if m == nil {
				m = map[string]any{}
			}
			m[strings.TrimPrefix(k, "v.")] = val
			v = m
		}
	}
	if raw == "" || raw == "null" || raw == "~" {
		return e.SetConfig(actor, map[string]any{key: nil}, false)
	}
	return e.SetConfig(actor, map[string]any{key: v}, false)
}

// ImportConfig reads YAML and makes the settings match it exactly.
func (e *Engine) ImportConfig(actor string, b []byte) ([]config.Change, error) {
	flat, err := config.ParseYAML(b)
	if err != nil {
		return nil, fmt.Errorf("read settings: %w", err)
	}
	return e.SetConfig(actor, flat, true)
}

// ExportConfig writes the keys that differ from defaults as YAML.
func (e *Engine) ExportConfig() ([]byte, error) {
	cur, err := config.Current(e.DB)
	if err != nil {
		return nil, err
	}
	return config.ToYAML(cur, ConfigHeader())
}

// ---- tokens ----

// Scopes an API token may carry.
var Scopes = map[string]string{
	"learn":   "start sessions and answer cards",
	"read":    "read the ledger, catalog and learner summary",
	"propose": "submit draft notes for review",
	"config":  "change settings",
	"events":  "append arbitrary events (as its own actor)",
	"admin":   "all scopes, including proposal review",
}

// Token is an API token's record (never the secret).
type Token struct {
	ID        string    `json:"id"`
	Actor     string    `json:"actor"`
	Scopes    []string  `json:"scopes,omitempty"`
	CreatedAt time.Time `json:"created_at"`
	Revoked   bool      `json:"revoked"`
}

// Has reports whether the token carries a scope (admin carries all).
func (t *Token) Has(scope string) bool {
	for _, s := range t.Scopes {
		if s == scope || s == "admin" {
			return true
		}
	}
	return false
}

func hashToken(secret string) string {
	h := sha256.Sum256([]byte(secret))
	return hex.EncodeToString(h[:])
}

// CreateToken makes a token and returns its secret, shown once.
func (e *Engine) CreateToken(actor string, scopes []string) (*Token, string, error) {
	if actor == "" {
		return nil, "", errors.New("a token needs an actor, such as agent:tutor or script:import")
	}
	if actor != "me" && !strings.Contains(actor, ":") {
		return nil, "", errors.New("actor must be me or kind:name, such as agent:tutor")
	}
	if len(scopes) == 0 {
		return nil, "", errors.New("a token needs at least one scope")
	}
	for _, s := range scopes {
		if _, ok := Scopes[s]; !ok {
			return nil, "", fmt.Errorf("unknown scope %q", s)
		}
	}
	buf := make([]byte, 24)
	if _, err := rand.Read(buf); err != nil {
		return nil, "", err
	}
	secret := strings.ToLower(app.Name[:min(4, len(app.Name))]) + "_" + base64.RawURLEncoding.EncodeToString(buf)
	t := &Token{ID: ledger.NewID(), Actor: actor, Scopes: scopes, CreatedAt: e.Now()}
	_, err := e.DB.Exec(`INSERT INTO api_token(id, actor, scopes, hash, created_at) VALUES (?,?,?,?,?)`,
		t.ID, actor, strings.Join(scopes, ","), hashToken(secret), t.CreatedAt.UnixMilli())
	if err != nil {
		return nil, "", err
	}
	return t, secret, nil
}

// Tokens lists tokens.
func (e *Engine) Tokens() ([]Token, error) {
	rows, err := e.DB.Query(`SELECT id, actor, scopes, created_at, revoked_at IS NOT NULL FROM api_token ORDER BY created_at`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Token
	for rows.Next() {
		var t Token
		var scopes string
		var at int64
		if err := rows.Scan(&t.ID, &t.Actor, &scopes, &at, &t.Revoked); err != nil {
			return nil, err
		}
		t.Scopes = strings.Split(scopes, ",")
		t.CreatedAt = time.UnixMilli(at)
		out = append(out, t)
	}
	return out, rows.Err()
}

// RevokeToken revokes a token by id.
func (e *Engine) RevokeToken(id string) error {
	r, err := e.DB.Exec(`UPDATE api_token SET revoked_at=? WHERE id=? AND revoked_at IS NULL`, e.Now().UnixMilli(), id)
	if err != nil {
		return err
	}
	if n, _ := r.RowsAffected(); n == 0 {
		return fmt.Errorf("no active token %s", id)
	}
	return nil
}

// Authenticate looks up a token by its secret.
func (e *Engine) Authenticate(secret string) (*Token, error) {
	var t Token
	var scopes string
	var at int64
	err := e.DB.QueryRow(`SELECT id, actor, scopes, created_at FROM api_token WHERE hash=? AND revoked_at IS NULL`,
		hashToken(secret)).Scan(&t.ID, &t.Actor, &scopes, &at)
	if err != nil {
		return nil, errors.New("unknown or revoked token")
	}
	t.Scopes = strings.Split(scopes, ",")
	t.CreatedAt = time.UnixMilli(at)
	return &t, nil
}

// ---- quick add ----

// QuickAdd adds one of your own notes with the built-in me kinds:
// kind is qa, fact or link.
func (e *Engine) QuickAdd(actor, kind string, fields map[string]any) (string, error) {
	kindID := "me/" + kind
	k, err := e.Cat.Kind(e.DB, kindID)
	if err != nil {
		return "", fmt.Errorf("the %s kind isn't installed; run `%s init`", kindID, app.Name)
	}
	clean := map[string]any{}
	for _, f := range k.FieldNames() {
		if v, ok := fields[f]; ok {
			if s, ok := v.(string); ok {
				v = strings.TrimSpace(s)
				if v == "" {
					continue
				}
			}
			clean[f] = v
		}
	}
	if t, _ := clean["topic"].(string); t == "" {
		clean["topic"] = "me.notes"
	} else {
		t = strings.ToLower(strings.ReplaceAll(t, " ", "-"))
		if !strings.HasPrefix(t, "me.") {
			t = "me." + t
		}
		if !catalog.ValidConceptID(t) {
			return "", fmt.Errorf("topic %q should look like me.cooking or cooking", t)
		}
		clean["topic"] = t
	}
	key := ledger.NewID()
	if kf := k.KeyField(); kf != "" {
		clean[kf] = strings.ToLower(key)
	}
	st, err := e.ApplyBatch(actor, "me", catalog.NoteBatch{Notes: []catalog.NoteIn{{Kind: kindID, Fields: clean}}})
	if err != nil {
		return "", err
	}
	if st.Cards == 0 {
		return "", errors.New("that note made no cards; fill in the required fields")
	}
	return "me:" + strings.ToLower(key), nil
}

// ---- saved ----

// SavedItem is a bookmarked card.
type SavedItem struct {
	CardID string    `json:"card_id"`
	Title  string    `json:"title"`
	Detail string    `json:"detail"`
	URL    string    `json:"url"`
	At     time.Time `json:"at"`
}

// Saved lists bookmarks, newest first.
func (e *Engine) Saved(limit int) ([]SavedItem, error) {
	evs, err := ledger.List(e.DB, ledger.Filter{Verb: ledger.Saved, Desc: true, Limit: limit})
	if err != nil {
		return nil, err
	}
	var out []SavedItem
	seen := map[string]bool{}
	for _, ev := range evs {
		if seen[ev.CardID] {
			continue
		}
		if v, _ := ledger.IsVoided(e.DB, ev.ID); v {
			continue
		}
		seen[ev.CardID] = true
		it := SavedItem{CardID: ev.CardID, At: time.UnixMilli(ev.TS)}
		if n, err := e.Cat.Note(e.DB, ev.NoteID); err == nil {
			if k, err := e.Cat.Kind(e.DB, n.KindID); err == nil {
				it.Title = catalog.FieldString(n.Fields[k.PrimaryField()])
				if c, err := e.Cat.Card(e.DB, ev.CardID); err == nil {
					if t, ok := k.Templates[c.Template]; ok {
						it.Detail = catalog.Expand(t.Answer, n.Fields)
						it.URL = catalog.Expand(t.URL, n.Fields)
					}
				}
			}
		}
		out = append(out, it)
	}
	return out, nil
}

// ---- summary ----

// Focus is an active subtopic. Self-reports set a starting point; only
// independent checks contribute to the two counters.
type Focus struct {
	ID, Title, Level string
	Checks, Right    int
}

func (e *Engine) FocusTopics() (map[string][]Focus, error) {
	rows, err := e.DB.Query(`WITH available AS (
        SELECT DISTINCT cc.concept_id FROM card_concept cc JOIN card c ON c.id=cc.card_id
        WHERE c.status='active' AND c.schedule='srs'
    ), reports AS (
        SELECT concept_id,json_extract(data,'$.level') AS level,
               row_number() OVER(PARTITION BY concept_id ORDER BY id DESC) AS rank
        FROM event WHERE verb='asserted' AND card_id IS NULL AND ` + ledger.Live + `
    ) SELECT c.id,c.title,coalesce(r.level,''),coalesce(s.attempts,0),coalesce(s.correct,0)
      FROM available a JOIN concept c ON c.id=a.concept_id
      LEFT JOIN d_concept_skill s ON s.concept_id=c.id
      LEFT JOIN reports r ON r.concept_id=c.id AND r.rank=1
      WHERE c.status='active' ORDER BY c.title,c.id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string][]Focus{}
	for rows.Next() {
		var f Focus
		if err := rows.Scan(&f.ID, &f.Title, &f.Level, &f.Checks, &f.Right); err != nil {
			return nil, err
		}
		if sub := catalog.Subject(f.ID); sub != f.ID {
			out[sub] = append(out[sub], f)
		}
	}
	return out, rows.Err()
}

// Subject is one top-level area in the learner summary.
type Subject struct {
	ID       string  `json:"id"`
	Title    string  `json:"title"`
	Cards    int     `json:"cards"`
	Seen     int     `json:"seen"`
	Mature   int     `json:"mature"`
	Due      int     `json:"due"`
	Ability  float64 `json:"ability"` // 0..1, predicted success on an average card
	Attempts int     `json:"attempts"`
	Interest float64 `json:"interest"`
	Off      bool    `json:"off"`
}

// Summary is the learner's state at a glance.
type Summary struct {
	Now          time.Time        `json:"now"`
	Limits       session.Limits   `json:"limits"`
	SessionToday int              `json:"session_today"`
	AnsweredDay  int              `json:"answered_day"`
	CorrectDay   int              `json:"correct_day"`
	Streak       int              `json:"streak"` // days in a row with at least one answer
	Subjects     []Subject        `json:"subjects,omitempty"`
	Recent       []*session.State `json:"recent,omitempty"`
}

// LearnerSummary computes the summary shown on /me and over the API.
func (e *Engine) LearnerSummary() (*Summary, error) {
	now := e.Now()
	s := &Summary{Now: now}
	var err error
	if s.Limits, err = session.ComputeLimits(e.DB, now); err != nil {
		return nil, err
	}
	day := session.DayStart(e.DB, now)
	e.DB.QueryRow(`SELECT count(*) FROM event WHERE verb='session_started' AND ts>=? AND `+ledger.Live, day.UnixMilli()).Scan(&s.SessionToday)
	e.DB.QueryRow(`SELECT count(*), coalesce(sum(correct),0) FROM event WHERE verb='answered' AND json_extract(data,'$.evidence.kind')='independent' AND ts>=? AND `+ledger.Live,
		day.UnixMilli()).Scan(&s.AnsweredDay, &s.CorrectDay)
	// streak
	for d := 0; d < 3650; d++ {
		from := day.AddDate(0, 0, -d)
		var n int
		e.DB.QueryRow(`SELECT count(*) FROM event WHERE verb IN ('answered','revealed','finished') AND ts>=? AND ts<? AND `+ledger.Live,
			from.UnixMilli(), from.AddDate(0, 0, 1).UnixMilli()).Scan(&n)
		if n == 0 {
			if d == 0 {
				continue // today not started yet doesn't break the streak
			}
			break
		}
		s.Streak++
	}
	skill, err := elo.Load(e.DB)
	if err != nil {
		return nil, err
	}
	interests, err := interest.Load(e.DB)
	if err != nil {
		return nil, err
	}
	rows, err := e.DB.Query(`SELECT c.id, cc.concept_id, m.state, m.due, m.stability FROM card c
		JOIN card_concept cc ON cc.card_id=c.id
		LEFT JOIN d_card_memory m ON m.card_id=c.id
		WHERE c.status='active' AND c.schedule<>'never' ORDER BY c.id, cc.weight DESC, cc.concept_id`)
	if err != nil {
		return nil, err
	}
	bySubj := map[string]*Subject{}
	counted := map[string]bool{}
	for rows.Next() {
		var cardID, cid string
		var state, due *int64
		var stab *float64
		if err := rows.Scan(&cardID, &cid, &state, &due, &stab); err != nil {
			rows.Close()
			return nil, err
		}
		sub := catalog.Subject(cid)
		if counted[cardID] { // each card counts once, under its main concept
			continue
		}
		counted[cardID] = true
		x := bySubj[sub]
		if x == nil {
			x = &Subject{ID: sub}
			bySubj[sub] = x
		}
		x.Cards++
		if state != nil {
			x.Seen++
			if stab != nil && *stab >= 21 {
				x.Mature++
			}
			if due != nil && *due <= now.UnixMilli() && *state != fsrs.StateDone {
				x.Due++
			}
		}
	}
	rows.Close()
	for _, x := range bySubj {
		if c, err := e.Cat.Concept(e.DB, x.ID); err == nil {
			x.Title = c.Title
		} else {
			x.Title = catalog.Humanize(x.ID)
		}
		x.Ability, x.Attempts = 0.5, 0
		var sumW, sumP float64
		for id, row := range skill.Concepts() {
			if id != x.ID && !strings.HasPrefix(id, x.ID+".") || row.Attempts == 0 {
				continue
			}
			w := float64(row.Attempts)
			sumW += w
			sumP += w / (1 + expNeg(row.Ability))
			x.Attempts += row.Attempts
		}
		if sumW > 0 {
			x.Ability = sumP / sumW
		}
		x.Interest = interests.Weight(x.ID)
		x.Off = x.Interest == 0
		s.Subjects = append(s.Subjects, *x)
	}
	sort.Slice(s.Subjects, func(i, j int) bool { return s.Subjects[i].ID < s.Subjects[j].ID })
	s.Recent, _ = session.Recent(e.DB, 5)
	return s, nil
}

func expNeg(a float64) float64 { return math.Exp(-a) }

// ---- events from API clients ----

// appendable are the verbs an API client may write directly. Sessions,
// catalog changes, settings and voids go through their own operations.
var appendable = map[string]bool{
	ledger.Answered: true, ledger.Asserted: true, ledger.Steered: true,
	ledger.Rated: true, ledger.Saved: true,
}

func outcomeData(ev *ledger.Event) (map[string]json.RawMessage, error) {
	data := map[string]json.RawMessage{}
	if err := ev.DataInto(&data); err != nil || data == nil {
		return nil, errors.New("outcome data must be an object")
	}
	for key := range data {
		if strings.EqualFold(key, "assessment") || strings.EqualFold(key, "scheduler") {
			return nil, fmt.Errorf("%s is set by the engine", key)
		}
	}
	return data, nil
}

// Pin the authored assessment and the scheduler's original decision in the
// same transaction as the outcome. Both direct and session writes come here.
func (e *Engine) emitOutcome(tx *model.Tx, ev *ledger.Event, a model.Assessment, evidence model.Evidence) error {
	data, err := outcomeData(ev)
	if err != nil {
		return err
	}
	if ev.TS == 0 {
		ev.TS = e.Now().UnixMilli()
	}
	data["evidence"], err = json.Marshal(evidence)
	if err != nil {
		return err
	}
	ev.SetData(data)
	d, err := fsrs.Decide(tx, ev, a.Schedule)
	if err != nil {
		return err
	}
	data["assessment"], err = json.Marshal(a)
	if err != nil {
		return err
	}
	data["scheduler"], err = json.Marshal(d)
	if err != nil {
		return err
	}
	ev.V = 3
	ev.SetData(data)
	return tx.Emit(ev)
}

var ErrDuplicateObservation = errors.New("observation ID already used")

// Direct clients have no presentation ID. Reserve their key permanently,
// including after a correction, within the authenticated actor's namespace.
func validateDirect(tx *model.Tx, ev *ledger.Event) error {
	if ev.SessionID != "" || ev.RefID != "" {
		return errors.New("use session actions for session events")
	}
	if ev.Verb != ledger.Answered && (ev.Grade != nil || ev.Correct != nil) {
		return errors.New("only answers have grades")
	}
	if ev.Verb != ledger.Answered && ev.Verb != ledger.Asserted {
		return nil
	}
	data, err := outcomeData(ev)
	if err != nil {
		return err
	}
	for key := range data {
		switch strings.ToLower(key) {
		case "observation_id", "options", "level":
			if key != strings.ToLower(key) {
				return errors.New("use lowercase observation fields")
			}
		case "judged", "evidence":
			return errors.New("grading provenance is set by the engine")
		}
	}
	var d struct {
		Key     string `json:"observation_id"`
		Options int    `json:"options"`
		Level   string `json:"level"`
	}
	if err := ev.DataInto(&d); err != nil || strings.TrimSpace(d.Key) == "" || len(d.Key) > 128 {
		return errors.New("expected data.observation_id (1-128 bytes)")
	}
	if ev.Verb == ledger.Answered {
		if ev.CardID == "" || ev.ConceptID != "" || ev.Correct == nil || d.Options < 0 || d.Options == 1 {
			return errors.New("expected a card, correctness and valid option count")
		}
		if g := ev.Grade; g != nil && (*g < 1 || *g > 4 || (*g > 1) != *ev.Correct) {
			return errors.New("invalid or conflicting grade")
		}
	} else if (ev.CardID == "") == (ev.ConceptID == "") || (d.Level != "know" && d.Level != "some" && d.Level != "new") {
		return errors.New("expected one assertion target and a valid level")
	}
	var used bool
	if err := tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM event WHERE actor=? AND verb IN ('answered','asserted') AND session_id IS NULL AND json_extract(data,'$.observation_id')=?)`, ev.Actor, d.Key).Scan(&used); err != nil {
		return err
	}
	if used {
		return ErrDuplicateObservation
	}
	// Canonicalize duplicate JSON keys before indexing and replay.
	ev.SetData(data)
	return nil
}

// AppendEvent writes an event for an API client, as that client's actor.
func (e *Engine) AppendEvent(actor string, ev *ledger.Event) (string, error) {
	if !appendable[ev.Verb] && !strings.HasPrefix(ev.Verb, "x.") || strings.HasPrefix(ev.Verb, "x.board.") || strings.HasPrefix(ev.Verb, "x.chain.") || strings.HasPrefix(ev.Verb, "x.higher.") {
		return "", fmt.Errorf("verb %q can't be written directly", ev.Verb)
	}
	copyEvent := *ev
	ev = &copyEvent
	ev.Actor = actor
	ev.ID = ""
	ev.V = 1
	err := e.Runner.Write(func(tx *model.Tx) error {
		if err := validateDirect(tx, ev); err != nil {
			return err
		}
		if ev.CardID == "" {
			return tx.Emit(ev)
		}
		c, err := e.Cat.Card(tx, ev.CardID)
		if err != nil {
			return fmt.Errorf("no card %s: %w", ev.CardID, err)
		}
		ev.NoteID = c.NoteID
		if ev.Verb == ledger.Answered || ev.Verb == ledger.Asserted {
			// Direct observations have no engine presentation. Pin the catalog
			// at ingestion, even if the client supplies an earlier timestamp.
			var input struct {
				Format  string `json:"format"`
				Options int    `json:"options"`
				Unaided bool   `json:"unaided"`
			}
			if err := ev.DataInto(&input); err != nil {
				return err
			}
			d := model.Evidence{Version: 1, Kind: "external", Purpose: "external", Method: "reported/v1", Format: "unknown", Assistance: "unknown", Options: input.Options}
			if input.Format != "" {
				d.Format = input.Format
			}
			if ev.Verb == ledger.Asserted {
				d.Kind = "self_report"
			} else if input.Unaided {
				switch input.Format {
				case "typed", "cloze", "order", "map", "choice":
				default:
					return errors.New("expected an independently checked format")
				}
				if c.Exercise == "read" || c.Exercise == "fact" || c.Exercise == "reveal" || input.Format == "choice" && input.Options < 2 || input.Format != "choice" && input.Format != "map" && input.Options != 0 {
					return errors.New("invalid independent answer conditions")
				}
				d.Kind = "independent"
				d.Assistance = "none"
			}
			return e.emitOutcome(tx, ev, model.AssessmentFor(c), d)
		}
		return tx.Emit(ev)
	})
	return ev.ID, err
}
