// Package session composes finite visits: a handful of cards chosen from
// what is due, what is at the edge of your skill, and what you are
// interested in, then a closing screen.
package session

import (
	"database/sql"

	"github.com/kylegrover/boredroom/core/ledger"
	"github.com/kylegrover/boredroom/core/model"
)

// Model projects session events into d_session.
type Model struct{}

func (Model) ID() string   { return "session" }
func (Model) Version() int { return 4 }

func (Model) Reset(tx *sql.Tx) error {
	_, err := tx.Exec(`DROP TABLE IF EXISTS d_session;
	CREATE TABLE d_session (
		session_id TEXT PRIMARY KEY,
		started INTEGER NOT NULL, ended INTEGER,
		size INTEGER NOT NULL, extra INTEGER NOT NULL DEFAULT 0,
		shown INTEGER NOT NULL DEFAULT 0, answered INTEGER NOT NULL DEFAULT 0,
		correct INTEGER NOT NULL DEFAULT 0, skipped INTEGER NOT NULL DEFAULT 0,
		last_at INTEGER NOT NULL, current_card TEXT, current_attempt TEXT, reason TEXT,
		topic TEXT
	);
	CREATE INDEX d_session_started ON d_session(started);`)
	return err
}

// StartData is the payload of session_started.
type StartData struct {
	Size  int    `json:"size"`
	Extra bool   `json:"extra,omitempty"` // past the daily new-card limit, on request
	Via   string `json:"via,omitempty"`   // page | api
	Topic string `json:"topic,omitempty"` // only cards under this concept prefix
}

// EndData is the payload of session_ended.
type EndData struct {
	Reason string `json:"reason"` // done | enough | empty | idle
}

func (Model) Apply(tx *sql.Tx, ev *ledger.Event) error {
	if ev.SessionID == "" {
		return nil
	}
	var err error
	switch ev.Verb {
	case ledger.SessionStart:
		var d StartData
		ev.DataInto(&d)
		extra := 0
		if d.Extra {
			extra = 1
		}
		_, err = tx.Exec(`INSERT INTO d_session(session_id, started, size, extra, last_at, topic) VALUES (?,?,?,?,?,?)
			ON CONFLICT(session_id) DO NOTHING`, ev.SessionID, ev.TS, d.Size, extra, ev.TS, nullIfEmpty(d.Topic))
	case ledger.Presented:
		_, err = tx.Exec(`UPDATE d_session SET shown=shown+1, current_card=?, current_attempt=?, last_at=? WHERE session_id=?`, ev.CardID, ev.ID, ev.TS, ev.SessionID)
	case ledger.Invalidated, ledger.Asserted, ledger.Answered, ledger.Finished, ledger.Revealed, ledger.Skipped:
		answered, hit, skipped := 0, 0, 0
		switch ev.Verb {
		case ledger.Answered, ledger.Finished, ledger.Revealed:
			d, err := model.EvidenceFor(ev)
			if err != nil {
				return err
			}
			if d.Kind == "independent" {
				answered = 1
				if *ev.Correct {
					hit = 1
				}
			}
		case ledger.Skipped:
			skipped = 1
		}
		_, err = tx.Exec(`UPDATE d_session SET answered=answered+?, correct=correct+?, skipped=skipped+?,
    current_card=NULL,current_attempt=NULL,last_at=? WHERE session_id=? AND ended IS NULL AND current_attempt=?`,
			answered, hit, skipped, ev.TS, ev.SessionID, ev.RefID)
	case ledger.Commented:
		return nil // a retrospective note does not extend or reopen the session
	case ledger.SessionEnd:
		var d EndData
		ev.DataInto(&d)
		_, err = tx.Exec(`UPDATE d_session SET ended=?, reason=?, current_card=NULL,current_attempt=NULL, last_at=? WHERE session_id=?`, ev.TS, d.Reason, ev.TS, ev.SessionID)
	default:
		_, err = tx.Exec(`UPDATE d_session SET last_at=? WHERE session_id=? AND ended IS NULL`, ev.TS, ev.SessionID)
	}
	return err
}

// State is one session's row.
type State struct {
	ID          string `json:"id"`
	Started     int64  `json:"started"`
	Ended       int64  `json:"ended"`
	Size        int    `json:"size"`
	Extra       bool   `json:"extra"`
	Shown       int    `json:"shown"`
	Answered    int    `json:"answered"`
	Correct     int    `json:"correct"`
	Skipped     int    `json:"skipped"`
	LastAt      int64  `json:"last_at"`
	CurrentCard string `json:"-"`
	AttemptID   string `json:"attempt_id,omitempty"`
	Reason      string `json:"reason"`
	Topic       string `json:"topic,omitempty"`
}

func nullIfEmpty(s string) any {
	if s == "" {
		return nil
	}
	return s
}

const stateCols = `session_id, started, coalesce(ended,0), size, extra, shown, answered, correct, skipped,
		last_at, coalesce(current_card,''), coalesce(current_attempt,''), coalesce(reason,''), coalesce(topic,'')`

// Get loads a session.
func Get(x ledger.Execer, id string) (*State, error) {
	return scan(x.QueryRow(`SELECT `+stateCols+` FROM d_session WHERE session_id=?`, id))
}

// Latest returns the most recent session, or nil.
func Latest(x ledger.Execer) (*State, error) {
	s, err := scan(x.QueryRow(`SELECT ` + stateCols + ` FROM d_session ORDER BY started DESC, rowid DESC LIMIT 1`))
	if err == sql.ErrNoRows {
		return nil, nil
	}
	return s, err
}

// Recent returns the newest sessions.
func Recent(x ledger.Execer, n int) ([]*State, error) {
	rows, err := x.Query(`SELECT `+stateCols+` FROM d_session ORDER BY started DESC LIMIT ?`, n)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*State
	for rows.Next() {
		s, err := scan(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

func scan(r interface{ Scan(...any) error }) (*State, error) {
	var s State
	var extra int
	if err := r.Scan(&s.ID, &s.Started, &s.Ended, &s.Size, &extra, &s.Shown, &s.Answered, &s.Correct, &s.Skipped,
		&s.LastAt, &s.CurrentCard, &s.AttemptID, &s.Reason, &s.Topic); err != nil {
		return nil, err
	}
	s.Extra = extra == 1
	return &s, nil
}
