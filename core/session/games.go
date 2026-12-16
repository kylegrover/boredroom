package session

import (
	"time"

	"github.com/kylegrover/boredroom/core/ledger"
)

// GameCooldown is a guard against checking a just-disclosed answer, not a
// change to memory. One small preference for a later check expires in a week.
const GameCooldown = 2 * time.Hour

// gameMisses maps each card to its latest game miss in the past week. A
// miss only makes a learned card come back for a real graded check sooner
// (see Next); it never writes to memory, because in-game answers are massed
// and seen moments earlier. Copy turns, where the answer is on screen, are
// not misses.
func gameMisses(x ledger.Execer, now time.Time) (map[string]int64, error) {
	rows, err := x.Query(`SELECT c.id,max(e.ts) FROM event e JOIN card c ON e.note_id=c.note_id
 WHERE e.verb=? AND e.ts>=? AND json_extract(e.data,'$.hit')=0 AND coalesce(json_extract(e.data,'$.phase'),'')<>'copy'
 GROUP BY c.id`, ledger.GameTurn, now.AddDate(0, 0, -7).UnixMilli())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]int64{}
	for rows.Next() {
		var id string
		var at int64
		if err := rows.Scan(&id, &at); err != nil {
			return nil, err
		}
		out[id] = at
	}
	return out, rows.Err()
}

func gamePractice(x ledger.Execer, now time.Time) (map[string]int64, error) {
	rows, err := x.Query(`SELECT c.id,max(e.ts) FROM event e JOIN card c ON e.note_id=c.note_id
 WHERE e.verb IN (?,?) AND e.ts>=? GROUP BY c.id`, ledger.GameShown, ledger.GameTurn, now.AddDate(0, 0, -7).UnixMilli())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	played := map[string]int64{}
	for rows.Next() {
		var id string
		var at int64
		if err := rows.Scan(&id, &at); err != nil {
			return nil, err
		}
		played[id] = at
	}
	return played, rows.Err()
}
