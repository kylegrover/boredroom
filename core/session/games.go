package session

import (
	"time"

	"github.com/kylegrover/boredroom/core/ledger"
)

// GameCooldown is a guard against checking a just-disclosed answer, not a
// change to memory. One small preference for a later check expires in a week.
const GameCooldown = 2 * time.Hour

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
