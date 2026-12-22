// Package ledger is the append-only event log. Every answer, skip, steer,
// catalog change and config change is one immutable row in the event table;
// everything else in the database can be rebuilt from it.
package ledger

import (
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/oklog/ulid/v2"
)

// Core verbs. Plugins add their own as x.<plugin>.<verb>.
const (
	Presented     = "presented" // a card was shown
	Answered      = "answered"  // graded response
	Revealed      = "revealed"  // gave up and looked at the answer
	Skipped       = "skipped"   // moved on without answering
	Opened        = "opened"    // a reading item was opened
	Finished      = "finished"  // a reading item was finished
	Commented     = "commented" // free text about a presentation, not a grade
	Rated         = "rated"     // too easy, too hard, boring, bad card
	Asserted      = "asserted"  // I know this / some / new to me
	Steered       = "steered"   // more, less or off for a concept
	Saved         = "saved"     // a connector brought something in
	Drafted       = "drafted"   // inert candidate notes awaiting review
	Rejected      = "rejected"
	Withdrawn     = "withdrawn"
	Proposed      = "proposed"   // a note, concept, edge or pack was added or changed
	Retired       = "retired"    // a note, card or concept left the catalog
	ConfigSet     = "config_set" // a config key changed
	Planned       = "planned"    // agent notebook: a plan version
	Noted         = "noted"      // agent notebook: a finding or experiment
	Ran           = "ran"        // agent notebook: a run finished
	DailyStarted  = "daily.started"
	DailyTurn     = "daily.turn"
	GameStarted   = "game.started"
	GameShown     = "game.shown"
	GameTurn      = "game.turn"
	GameEnded     = "game.ended"
	IntakeSaved   = "intake.saved"
	ThreadStarted = "thread_started"
	ThreadStep    = "thread_step"
	Invalidated   = "invalidated"
	SessionStart  = "session_started"
	SessionEnd    = "session_ended"
	ParamsSet     = "params_set" // a model's parameters changed
	Voided        = "voided"     // cancels an earlier event by ref_id
)

// CoreVerbs is the set of verbs the core understands.
var CoreVerbs = map[string]bool{
	DailyStarted: true, DailyTurn: true,
	GameStarted: true, GameShown: true, GameTurn: true, GameEnded: true,
	IntakeSaved: true, ThreadStarted: true, ThreadStep: true, Presented: true, Invalidated: true, Answered: true, Revealed: true, Skipped: true, Opened: true,
	Finished: true, Commented: true, Rated: true, Asserted: true, Steered: true, Saved: true,
	Drafted: true, Rejected: true, Withdrawn: true, Proposed: true, Retired: true, ConfigSet: true, Planned: true, Noted: true,
	Ran: true, SessionStart: true, SessionEnd: true, ParamsSet: true, Voided: true,
}

// ValidVerb reports whether v is a core verb or a namespaced plugin verb.
func ValidVerb(v string) bool {
	if CoreVerbs[v] {
		return true
	}
	parts := strings.Split(v, ".")
	return len(parts) == 3 && parts[0] == "x" && parts[1] != "" && parts[2] != ""
}

// Event is one row of the ledger.
type Event struct {
	ID         string          `json:"id"`
	TS         int64           `json:"ts"`
	RecordedAt int64           `json:"recorded_at"`
	V          int             `json:"v"`
	Actor      string          `json:"actor"`
	Verb       string          `json:"verb"`
	CardID     string          `json:"card_id,omitempty"`
	NoteID     string          `json:"note_id,omitempty"`
	ConceptID  string          `json:"concept_id,omitempty"`
	SessionID  string          `json:"session_id,omitempty"`
	Correct    *bool           `json:"correct,omitempty"`
	Grade      *int            `json:"grade,omitempty"`
	LatencyMS  *int64          `json:"latency_ms,omitempty"`
	Response   string          `json:"response,omitempty"`
	RefID      string          `json:"ref_id,omitempty"`
	Data       json.RawMessage `json:"data,omitempty"`
}

// Time returns the event's ts as a time.Time.
func (e *Event) Time() time.Time { return time.UnixMilli(e.TS) }

// DataInto decodes the event's JSON payload into v.
func (e *Event) DataInto(v any) error {
	if len(e.Data) == 0 {
		return nil
	}
	return json.Unmarshal(e.Data, v)
}

// SetData encodes v as the event's payload.
func (e *Event) SetData(v any) {
	b, err := json.Marshal(v)
	if err != nil {
		panic(fmt.Sprintf("ledger: encode data: %v", err))
	}
	e.Data = b
}

// Bool and Int are small helpers for the optional columns.
func Bool(b bool) *bool    { return &b }
func Int(i int) *int       { return &i }
func Int64(i int64) *int64 { return &i }

var (
	entropyMu sync.Mutex
	entropy   = ulid.Monotonic(rand.Reader, 0)
	// Now is the clock used for recorded_at and default ts; tests replace it.
	Now = time.Now
)

// NewID returns a new ULID string. IDs from one process sort in the order
// they were made.
func NewID() string {
	entropyMu.Lock()
	defer entropyMu.Unlock()
	return ulid.MustNew(ulid.Timestamp(Now()), entropy).String()
}

// Execer is satisfied by *sql.Tx and *sql.DB.
type Execer interface {
	Exec(query string, args ...any) (sql.Result, error)
	Query(query string, args ...any) (*sql.Rows, error)
	QueryRow(query string, args ...any) *sql.Row
}

// Append validates e, fills its id and timestamps, and inserts it.
func Append(x Execer, e *Event) error {
	if e.Actor == "" {
		return errors.New("ledger: event needs an actor")
	}
	if !ValidVerb(e.Verb) {
		return fmt.Errorf("ledger: unknown verb %q", e.Verb)
	}
	if e.Verb == Voided && e.RefID == "" {
		return errors.New("ledger: voided needs ref_id")
	}
	now := Now().UnixMilli()
	if e.ID == "" {
		e.ID = NewID()
	}
	if e.TS == 0 {
		e.TS = now
	}
	e.RecordedAt = now
	if e.V == 0 {
		e.V = 1
	}
	var data any
	if len(e.Data) > 0 {
		if !json.Valid(e.Data) {
			return errors.New("ledger: data is not valid JSON")
		}
		data = string(e.Data)
	}
	_, err := x.Exec(`INSERT INTO event (id, ts, recorded_at, v, actor, verb, card_id, note_id,
		concept_id, session_id, correct, grade, latency_ms, response, ref_id, data)
		VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		e.ID, e.TS, e.RecordedAt, e.V, e.Actor, e.Verb, ns(e.CardID), ns(e.NoteID),
		ns(e.ConceptID), ns(e.SessionID), e.Correct, e.Grade, e.LatencyMS, ns(e.Response),
		ns(e.RefID), data)
	return err
}

func ns(s string) any {
	if s == "" {
		return nil
	}
	return s
}

const cols = `id, ts, recorded_at, v, actor, verb, card_id, note_id, concept_id, session_id,
	correct, grade, latency_ms, response, ref_id, data`

// Scan reads one event from rows selected with the standard column list.
func scan(r interface{ Scan(...any) error }) (*Event, error) {
	var e Event
	var card, note, concept, sess, resp, ref, data sql.NullString
	var correct, grade, lat sql.NullInt64
	if err := r.Scan(&e.ID, &e.TS, &e.RecordedAt, &e.V, &e.Actor, &e.Verb, &card, &note,
		&concept, &sess, &correct, &grade, &lat, &resp, &ref, &data); err != nil {
		return nil, err
	}
	e.CardID, e.NoteID, e.ConceptID, e.SessionID = card.String, note.String, concept.String, sess.String
	e.Response, e.RefID = resp.String, ref.String
	if correct.Valid {
		e.Correct = Bool(correct.Int64 != 0)
	}
	if grade.Valid {
		e.Grade = Int(int(grade.Int64))
	}
	if lat.Valid {
		e.LatencyMS = Int64(lat.Int64)
	}
	if data.Valid {
		e.Data = json.RawMessage(data.String)
	}
	return &e, nil
}

// Get loads one event by id.
func Get(x Execer, id string) (*Event, error) {
	return scan(x.QueryRow(`SELECT `+cols+` FROM event WHERE id=?`, id))
}

// Filter selects events for List.
type Filter struct {
	After     string // events with id greater than this
	Since     int64  // ts >= Since (unix ms)
	Verb      string
	Actor     string
	CardID    string
	ConceptID string
	SessionID string
	Live      bool // leave out voided events
	Limit     int
	Desc      bool
}

// List returns events matching f, oldest first unless f.Desc.
func List(x Execer, f Filter) ([]*Event, error) {
	q := `SELECT ` + cols + ` FROM event WHERE 1=1`
	var args []any
	add := func(cond string, v ...any) { q += " AND " + cond; args = append(args, v...) }
	if f.Live {
		add(Live)
	}
	if f.After != "" {
		add("id > ?", f.After)
	}
	if f.Since > 0 {
		add("ts >= ?", f.Since)
	}
	if f.Verb != "" {
		add("verb = ?", f.Verb)
	}
	if f.Actor != "" {
		add("actor = ?", f.Actor)
	}
	if f.CardID != "" {
		add("card_id = ?", f.CardID)
	}
	if f.ConceptID != "" {
		// Use the same historical links as the projections, even when the
		// card has since left the catalog. Other actions have no assessment.
		add(`(concept_id = ? OR CASE
			WHEN verb IN ('presented','answered','revealed','asserted','finished')
			THEN EXISTS (SELECT 1 FROM json_each(event.data, '$.assessment.concepts')
			             WHERE json_extract(value, '$.id') = ?)
			ELSE card_id IN (SELECT card_id FROM card_concept WHERE concept_id = ?)
		END)`, f.ConceptID, f.ConceptID, f.ConceptID)
	}
	if f.SessionID != "" {
		add("session_id = ?", f.SessionID)
	}
	if f.Desc {
		q += " ORDER BY id DESC"
	} else {
		q += " ORDER BY id"
	}
	if f.Limit > 0 {
		q += fmt.Sprintf(" LIMIT %d", f.Limit)
	}
	rows, err := x.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*Event
	for rows.Next() {
		e, err := scan(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// Live is a SQL condition that leaves out events a voided event cancelled.
// Queries over the event table that count or summarize add it.
const Live = `id NOT IN (SELECT ref_id FROM event WHERE verb = 'voided' AND ref_id IS NOT NULL)`

// Replay calls fn for every event in recorded order, skipping events that a
// later voided event cancelled (and the voided events themselves).
func Replay(x Execer, fn func(*Event) error) error {
	rows, err := x.Query(`SELECT ` + cols + ` FROM event
		WHERE verb <> 'voided'
		  AND id NOT IN (SELECT ref_id FROM event WHERE verb = 'voided' AND ref_id IS NOT NULL)
		ORDER BY id`)
	if err != nil {
		return err
	}
	var evs []*Event
	for rows.Next() {
		e, err := scan(rows)
		if err != nil {
			rows.Close()
			return err
		}
		evs = append(evs, e)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	// Rows are fully read before fn runs, because fn writes through the same
	// single connection.
	for _, e := range evs {
		if err := fn(e); err != nil {
			return fmt.Errorf("replay %s %s: %w", e.ID, e.Verb, err)
		}
	}
	return nil
}

// IsVoided reports whether a voided event references id.
func IsVoided(x Execer, id string) (bool, error) {
	var n int
	err := x.QueryRow(`SELECT count(*) FROM event WHERE verb='voided' AND ref_id=?`, id).Scan(&n)
	return n > 0, err
}

// LastID returns the newest event id, or "" for an empty ledger.
func LastID(x Execer) (string, error) {
	var id sql.NullString
	err := x.QueryRow(`SELECT max(id) FROM event`).Scan(&id)
	return id.String, err
}
