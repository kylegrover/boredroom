package engine

import (
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/kylegrover/boredroom/core/exercise"
	"github.com/kylegrover/boredroom/core/ledger"
	"github.com/kylegrover/boredroom/core/model"
)

const pairLimit = 5

var ErrNoPairs = errors.New("this deck needs at least two distinct prompts with unambiguous answers to play Match pairs")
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
	// Order maps visible answer positions to item indices, pinned at start.
	Order []int `json:"order,omitempty"`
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
// sent: one at a time for batches, the full grid for sprints and pairs.
func (g *Game) show(tx *model.Tx, at int64, index int, what string) error {
	item := g.Items[index]
	ev := &ledger.Event{Actor: "me", TS: at, Verb: ledger.GameShown, SessionID: g.ID, RefID: g.Turn, CardID: item.Card, NoteID: item.Note}
	ev.SetData(map[string]any{"mode": g.Mode, "index": index, "display": what})
	return tx.Emit(ev)
}

func (e *Engine) StartGame(deck, mode string) (string, error) {
	if mode != "batch" && mode != "sprint" && mode != "pairs" {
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
		display := "prompt"
		switch mode {
		case "pairs":
			g.Target, g.Matcher = 1, "pairs/v1"
			g.Order = e.Rand.Perm(len(items))
			display = "pair-board"
		case "sprint":
			g.Target = 1
			g.Deadline = now.Add(3 * time.Minute).UnixMilli()
		case "batch":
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
			if err := g.show(tx, ev.TS, i, display); err != nil {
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
	if g.Mode == "pairs" {
		if g.Matcher != "pairs/v1" || g.Target != 1 || len(g.Order) != len(g.Items) || len(g.Items) < 2 || len(g.Items) > pairLimit {
			return nil, errors.New("unsupported pair board")
		}
		seen := make([]bool, len(g.Items))
		for _, i := range g.Order {
			if i < 0 || i >= len(seen) || seen[i] {
				return nil, errors.New("invalid pair order")
			}
			seen[i] = true
		}
	} else if g.Matcher != "fold/v1" || g.Target < 1 {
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

// Shared by typed turns and pair selection: never put a visible answer
// on a board where it would also be accepted for a different prompt.
func gameMatch(value string, accepted []string) bool {
	match := exercise.FuzzyMatch(value, accepted)
	return match == exercise.Exact || match == exercise.AccentsOnly
}

func compatiblePair(a, b GameItem) bool {
	visible := func(it GameItem) exercise.Content {
		p := it.Prompt
		if p.Image == "" && p.Text == "" {
			p.Text = it.Title
		}
		p.Text = strings.Join(strings.Fields(strings.ToLower(p.Text)), " ")
		return p
	}
	return visible(a) != visible(b) && !gameMatch(a.Answers[0], b.Answers) && !gameMatch(b.Answers[0], a.Answers)
}

// checkMove validates only against the frozen board. A pair response is a
// position in the answer column, never a client-supplied answer or hit.
func (g *Game) checkMove(action string, index int, value string) (string, bool, error) {
	if index < 0 || index >= len(g.Items) || g.Solved(index) || strings.TrimSpace(value) == "" || len(value) > 512 {
		return "", false, ErrGameAction
	}
	if g.Mode == "pairs" {
		pos, err := strconv.Atoi(value)
		if action != "pair" || err != nil || pos < 0 || pos >= len(g.Order) || g.Solved(g.Order[pos]) {
			return "", false, ErrGameAction
		}
		return "pair", g.Order[pos] == index, nil
	}
	if action != "guess" && !(action == "auto" && g.Mode == "sprint") || g.Mode == "batch" && g.Current() != index {
		return "", false, ErrGameAction
	}
	accepted := g.Items[index].Answers
	phase := "recall"
	if g.Copying() {
		phase = "copy"
		accepted = accepted[:1]
	} else if g.Mode == "sprint" {
		phase = "unlimited"
	}
	hit := gameMatch(value, accepted)
	// Pausing mid-word is not a failed attempt or evidence of a guess.
	if action == "auto" && !hit {
		return "", false, ErrIncompleteGuess
	}
	return phase, hit, nil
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
			phase, hit, err := g.checkMove(action, index, value)
			if err != nil {
				return err
			}
			item := g.Items[index]
			s := &g.Scores[index]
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
			} else if g.Mode == "pairs" {
				g.Message = "Not a match. Try another pair."
				if hit {
					g.Message = "Right! Find another pair."
				}
			} else if !hit {
				g.Message = "Not quite. Try again or pick another."
			}
			ev := &ledger.Event{Actor: "me", TS: at, Verb: ledger.GameTurn, SessionID: id, RefID: turn, CardID: item.Card, NoteID: item.Note, Response: value}
			ev.SetData(gameMove{Automatic: action == "auto", Index: index, Phase: phase, Hit: hit, GameProgress: g.GameProgress})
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
