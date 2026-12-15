package engine

import (
	"errors"
	"strings"
	"time"

	"github.com/kylegrover/boredroom/core/exercise"
	"github.com/kylegrover/boredroom/core/ledger"
	"github.com/kylegrover/boredroom/core/model"
)

var ErrGameAction = errors.New("invalid game or move")
var ErrIncompleteGuess = errors.New("not an automatic match")
var ErrGameTurn = errors.New("this turn has already been played")

// The start pins the rules and items. Subsequent events record actual moves
// and the resulting cursor, so resuming never re-rolls or re-grades history.
type Game struct {
	ID       string     `json:"-"`
	Deck     Deck       `json:"deck"`
	Mode     string     `json:"mode"`
	Target   int        `json:"target"`
	Matcher  string     `json:"matcher"`
	Items    []GameItem `json:"items"`
	Deadline int64      `json:"deadline,omitempty"`
	GameProgress
}

type GameProgress struct {
	// NextNew is the first unseen slot. Zero preserves the original lap
	// schedule for games saved before staggered introductions.
	NextNew int         `json:"next_new,omitempty"`
	Turn    string      `json:"-"`
	Scores  []GameScore `json:"scores"`
	Queue   []int       `json:"queue,omitempty"`
	Streak  int         `json:"streak"`
	Best    int         `json:"best"`
	Message string      `json:"message,omitempty"`
	End     string      `json:"end,omitempty"`
}

type GameScore struct {
	Attempts int  `json:"attempts"`
	Hits     int  `json:"hits"`
	Copied   bool `json:"copied,omitempty"`
}

func (g *Game) Solved(i int) bool {
	return g.Scores[i].Hits >= g.Target
}

// missMessage names the item as well as its answer: by the time it shows,
// the next prompt is already on screen. "In Spanish: beer" becomes "beer".
func missMessage(it GameItem) string {
	p := it.Prompt.Text
	if k := strings.LastIndex(p, ": "); k >= 0 {
		p = p[k+2:]
	}
	if p = strings.TrimSpace(p); p == "" {
		return "That one was “" + it.Answers[0] + "”. It’ll come back for another look."
	}
	return "Not quite: " + p + " → " + it.Answers[0] + ". It’ll come back for another look."
}

// FirstOpen is the first unsolved slot, where a sprint starts typing.
func (g *Game) FirstOpen() int {
	for i := range g.Items {
		if !g.Solved(i) {
			return i
		}
	}
	return -1
}

func (g *Game) Count() int {
	n := 0
	for i := range g.Items {
		if g.Solved(i) {
			n++
		}
	}
	return n
}

func (g *Game) Current() int {
	if len(g.Queue) == 0 {
		return -1
	}
	return g.Queue[0]
}

func (g *Game) Copying() bool { return g.Current() >= 0 && !g.Scores[g.Current()].Copied }

// GameShown is exposure, never an answer. Record only the items actually
// sent: one at a time for batches, the full prompt grid for sprints.
func (g *Game) show(tx *model.Tx, at int64, index int, what string) error {
	item := g.Items[index]
	ev := &ledger.Event{Actor: "me", TS: at, Verb: ledger.GameShown, SessionID: g.ID, RefID: g.Turn, CardID: item.Card, NoteID: item.Note}
	ev.SetData(map[string]any{"mode": g.Mode, "index": index, "display": what})
	return tx.Emit(ev)
}

func (e *Engine) StartGame(deck, mode string) (string, error) {
	if mode != "batch" && mode != "sprint" {
		return "", ErrGameAction
	}
	id := ledger.NewID()
	err := e.Runner.Write(func(tx *model.Tx) error {
		d, items, err := e.drawGame(tx, deck, mode)
		if err != nil {
			return err
		}
		now := e.Now()
		g := Game{ID: id, Deck: d, Mode: mode, Items: items, Target: 2, Matcher: "fold/v1"}
		g.Turn = id
		g.Scores = make([]GameScore, len(items))
		if mode == "sprint" {
			g.Target = 1
			g.Deadline = now.Add(3 * time.Minute).UnixMilli()
		} else {
			g.NextNew = min(2, len(items))
			for i := range g.NextNew {
				g.Queue = append(g.Queue, i)
			}
		}
		ev := &ledger.Event{ID: id, Actor: "me", TS: now.UnixMilli(), Verb: ledger.GameStarted, SessionID: id}
		ev.SetData(g)
		if err := tx.Emit(ev); err != nil {
			return err
		}
		if mode == "batch" {
			return g.show(tx, ev.TS, 0, "copy")
		}
		for i := range items {
			if err := g.show(tx, ev.TS, i, "prompt"); err != nil {
				return err
			}
		}
		return nil
	})
	return id, err
}

type gameMove struct {
	Automatic bool   `json:"automatic,omitempty"`
	Index     int    `json:"index"`
	Phase     string `json:"phase"`
	Hit       bool   `json:"hit"`
	GameProgress
}

func loadGame(x ledger.Execer, id string) (*Game, error) {
	ev, err := ledger.Get(x, id)
	if err != nil {
		return nil, err
	}
	if ev.Verb != ledger.GameStarted {
		return nil, ErrGameAction
	}
	var g Game
	if err := ev.DataInto(&g); err != nil {
		return nil, err
	}
	if g.Matcher != "fold/v1" || g.Target < 1 {
		return nil, errors.New("unsupported game rules")
	}
	g.ID = id
	g.Turn = id
	rows, err := x.Query(`SELECT id,data FROM event WHERE session_id=? AND verb IN (?,?) ORDER BY rowid DESC LIMIT 1`, id, ledger.GameTurn, ledger.GameEnded)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	if rows.Next() {
		var last ledger.Event
		var data []byte
		if err := rows.Scan(&last.ID, &data); err != nil {
			return nil, err
		}
		g.GameProgress = GameProgress{}
		last.Data = data
		if err := last.DataInto(&g.GameProgress); err != nil {
			return nil, err
		}
		g.Turn = last.ID
	}
	return &g, rows.Err()
}

func (e *Engine) Game(id string) (*Game, error) { return loadGame(e.DB, id) }

// Keep a rotation of familiar items. A successful recall makes room for
// a new one; a miss brings the same item back with the answer visible.
func (e *Engine) batchStep(g *Game, hit bool) {
	i := g.Current()
	s := &g.Scores[i]
	copying := !s.Copied
	if copying {
		if !hit {
			g.Message = "Try copying the answer again."
			return
		}
		s.Copied = true
		g.Message = "Copied."
	} else if hit {
		g.Message = "Right!"
	} else {
		s.Copied = false
		g.Message = missMessage(g.Items[i])
	}
	g.Queue = g.Queue[1:]
	if g.NextNew > 0 {
		if !g.Solved(i) {
			g.Queue = append(g.Queue, i)
		}
		if hit && !copying && g.NextNew < len(g.Items) {
			g.Queue = append([]int{g.NextNew}, g.Queue...)
			g.NextNew++
		}
		return
	}
	if len(g.Queue) > 0 {
		return
	}
	for j := range g.Items {
		if !g.Solved(j) {
			g.Queue = append(g.Queue, j)
		}
	}
	e.Rand.Shuffle(len(g.Queue), func(a, b int) { g.Queue[a], g.Queue[b] = g.Queue[b], g.Queue[a] })
	if len(g.Queue) > 1 && g.Queue[0] == i {
		g.Queue[0], g.Queue[1] = g.Queue[1], g.Queue[0]
	}
}

// PlayGame is the only write path for a running game. The expected turn,
// server clock, grading and terminal transition share a single transaction.
func (e *Engine) PlayGame(id, turn, action string, index int, value string) error {
	return e.Runner.Write(func(tx *model.Tx) error {
		g, err := loadGame(tx, id)
		if err != nil {
			return err
		}
		if g.Turn != turn || g.End != "" {
			return ErrGameTurn
		}
		at := e.Now().UnixMilli()
		g.Message = ""
		if g.Deadline != 0 && at >= g.Deadline {
			g.End = "Time’s up"
		} else if action == "finish" {
			g.End = "Stopped"
		} else {
			automatic := action == "auto" && g.Mode == "sprint"
			if (!automatic && action != "guess") || index < 0 || index >= len(g.Items) || g.Solved(index) || g.Mode == "batch" && g.Current() != index || strings.TrimSpace(value) == "" || len(value) > 512 {
				return ErrGameAction
			}
			item := g.Items[index]
			s := &g.Scores[index]
			accepted := item.Answers
			phase := "recall"
			if g.Copying() {
				phase = "copy"
				accepted = accepted[:1]
			} else if g.Mode == "sprint" {
				phase = "unlimited"
			}
			match := exercise.FuzzyMatch(value, accepted)
			hit := match == exercise.Exact || match == exercise.AccentsOnly
			// Pausing mid-word is not a failed attempt or evidence of a guess.
			if automatic && !hit {
				return ErrIncompleteGuess
			}
			if phase != "copy" {
				s.Attempts++
				if hit {
					s.Hits++
					g.Streak++
					g.Best = max(g.Best, g.Streak)
				} else {
					s.Hits = 0
					g.Streak = 0
				}
			}
			if g.Mode == "batch" {
				e.batchStep(g, hit)
			} else if !hit {
				g.Message = "Not quite. Try again or pick another."
			}
			ev := &ledger.Event{Actor: "me", TS: at, Verb: ledger.GameTurn, SessionID: id, RefID: turn, CardID: item.Card, NoteID: item.Note, Response: value}
			ev.SetData(gameMove{Automatic: automatic, Index: index, Phase: phase, Hit: hit, GameProgress: g.GameProgress})
			if err := tx.Emit(ev); err != nil {
				return err
			}
			g.Turn = ev.ID
			if g.Count() == len(g.Items) {
				g.End = "Complete"
			} else if g.Mode == "batch" {
				what := "prompt"
				if g.Copying() {
					what = "copy"
				}
				return g.show(tx, at, g.Current(), what)
			} else {
				return nil
			}
		}
		ev := &ledger.Event{Actor: "me", TS: at, Verb: ledger.GameEnded, SessionID: id, RefID: g.Turn}
		ev.SetData(g.GameProgress)
		if err := tx.Emit(ev); err != nil {
			return err
		}
		g.Turn = ev.ID
		for i := range g.Items {
			if err := g.show(tx, at, i, "results"); err != nil {
				return err
			}
		}
		return nil
	})
}
