// Package server serves the card page (htmx), the JSON API and the
// installable app files.
package server

import (
	"bytes"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"io/fs"
	"log"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/kylegrover/boredroom/core/app"
	"github.com/kylegrover/boredroom/core/catalog"
	"github.com/kylegrover/boredroom/core/config"
	"github.com/kylegrover/boredroom/core/engine"
	"github.com/kylegrover/boredroom/core/exercise"
	"github.com/kylegrover/boredroom/core/ledger"
	"github.com/kylegrover/boredroom/core/session"
)

//go:embed templates/*.html
var templateFS embed.FS

//go:embed static
var staticFS embed.FS

// Server is the HTTP front of one engine.
type Server struct {
	E    *engine.Engine
	Log  *log.Logger
	tmpl *template.Template
	mux  *http.ServeMux
}

// NewAPIOnly exposes only scoped endpoints, never the trusted page routes.
func NewAPIOnly(e *engine.Engine, logger *log.Logger) *Server {
	if logger == nil {
		logger = log.Default()
	}
	s := &Server{E: e, Log: logger, mux: http.NewServeMux()}
	s.apiRoutes()
	return s
}

// New serves the trusted personal page as well as the API.
func New(e *engine.Engine, logger *log.Logger) (*Server, error) {
	s := NewAPIOnly(e, logger)
	t, err := template.New("").Funcs(template.FuncMap{
		"demo":    func() bool { return app.EnvLabel() == "demo" },
		"inc":     func(i int) int { return i + 1 },
		"pct":     func(a, b int) int { return int(float64(a)/float64(max(b, 1))*100 + 0.5) },
		"pct1":    func(f float64) int { return int(f*100 + 0.5) },
		"clock":   clock,
		"roughly": roughly,
		"gapsize": func(h string) int { return max(8, len([]rune(h))+2) },
		"when":    func(ms int64) string { return humanTime(e.Now(), time.UnixMilli(ms)) },
		"linkify": linkify,
		// asked tidies a recorded "Title?: prompt" for display only.
		"asked": func(s string) string { return strings.Replace(s, "?: ", "? ", 1) },
		// tone colours a game's feedback line without the engine knowing about CSS.
		"tone": func(msg string) string {
			switch {
			case strings.HasPrefix(msg, "Right"):
				return "hit"
			case strings.HasPrefix(msg, "Copied"):
				return "copied"
			default:
				return "miss"
			}
		},
	}).ParseFS(templateFS, "templates/*.html")
	if err != nil {
		return nil, err
	}
	s.tmpl = t
	s.routes()
	return s, nil
}

// ServeHTTP implements http.Handler.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("X-Content-Type-Options", "nosniff")
	// same-origin, not no-referrer: over plain HTTP (a mesh address) browsers send no
	// Sec-Fetch-Site, and no-referrer turns a form's Origin into "null", which sameOrigin refuses.
	w.Header().Set("Referrer-Policy", "same-origin")
	w.Header().Set("X-Frame-Options", "DENY")
	w.Header().Set("Content-Security-Policy", "default-src 'self'; img-src 'self' data:; style-src 'self'; script-src 'self'; connect-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'self'")
	s.mux.ServeHTTP(w, r)
}

func (s *Server) routes() {
	m := s.mux
	m.HandleFunc("GET /{$}", s.page(s.handleHome))
	s.threadPages(m)
	m.HandleFunc("GET /intake", s.page(s.handleIntake))
	m.HandleFunc("GET /intake/{id}", s.page(s.handleIntake))
	m.HandleFunc("POST /intake/{id}", s.page(s.saveIntake))
	m.HandleFunc("GET /play", s.page(s.handlePlay))
	m.HandleFunc("POST /surprise", s.page(s.handleSurprise))
	m.HandleFunc("GET /browse", s.page(s.handleBrowse))
	m.HandleFunc("GET /browse/{topic}", s.page(s.handleBrowse))
	m.HandleFunc("POST /session", s.page(s.handleNewSession))
	m.HandleFunc("POST /s/{sid}/answer", s.page(s.handleAnswer))
	m.HandleFunc("POST /s/{sid}/comment", s.page(s.handleComment))
	m.HandleFunc("GET /comments.json", s.page(s.downloadComments))
	m.HandleFunc("POST /s/{sid}/next", s.page(s.handleNext))
	m.HandleFunc("GET /me", s.page(s.handleMe))
	m.HandleFunc("POST /steer", s.page(s.handleSteer))
	m.HandleFunc("POST /assert", s.page(s.handleAssert))
	m.HandleFunc("POST /add", s.page(s.handleAdd))
	m.HandleFunc("GET /saved", s.page(s.handleSaved))
	m.HandleFunc("GET /history", s.page(s.handlePast))
	m.HandleFunc("POST /history/undo", s.page(s.handleUndo))
	m.HandleFunc("POST /chain", s.page(s.startChain))
	m.HandleFunc("GET /chain/{id}", s.page(s.chainPage))
	m.HandleFunc("POST /chain/{id}", s.page(s.chainPage))
	m.HandleFunc("POST /higher", s.page(s.startHigher))
	m.HandleFunc("GET /higher/{id}", s.page(s.higherPage))
	m.HandleFunc("POST /higher/{id}", s.page(s.higherPage))
	m.HandleFunc("POST /daily", s.page(s.startOutline))
	m.HandleFunc("GET /daily/{id}", s.page(s.outlinePage))
	m.HandleFunc("GET /daily/{id}/picture", s.outlinePicture)
	m.HandleFunc("POST /daily/{id}", s.page(s.outlinePage))
	m.HandleFunc("GET /games", s.page(s.handleGames))
	m.HandleFunc("GET /games/{id}", s.page(s.handleGames))
	m.HandleFunc("POST /games", s.page(s.playGame))
	m.HandleFunc("POST /games/{id}", s.page(s.playGame))
	m.HandleFunc("GET /world", s.page(s.handleWorld))
	m.HandleFunc("GET /world/{id}", s.page(s.handlePlace))
	m.HandleFunc("GET /maps", s.page(s.handleBoards))
	m.HandleFunc("GET /maps/{slug}", s.page(s.handleBoard))
	m.HandleFunc("GET /maps/{slug}/erase", s.page(s.handleErase))
	m.HandleFunc("POST /maps/{slug}", s.page(s.handleBoardFinish))
	m.HandleFunc("GET /settings", s.page(s.handleSettings))
	m.HandleFunc("GET /data/copy.db", s.page(s.downloadCopy))
	m.HandleFunc("GET /data/history.jsonl", s.page(s.downloadHistory))
	m.HandleFunc("POST /settings", s.page(s.handleSettingsSave))
	m.HandleFunc("POST /settings/quick", s.page(s.handleQuickSettings))
	m.HandleFunc("GET /packs/{pack}/{file...}", s.handlePackAsset)
	m.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		if err := s.E.DB.Ping(); err != nil {
			http.Error(w, "database unavailable", http.StatusServiceUnavailable)
			return
		}
		w.Write([]byte("ok\n"))
	})
	static, _ := fs.Sub(staticFS, "static")
	m.Handle("GET /static/", cacheFor(24*time.Hour, http.StripPrefix("/static/", http.FileServerFS(static))))
	m.HandleFunc("GET /sw.js", func(w http.ResponseWriter, r *http.Request) {
		b, _ := fs.ReadFile(static, "sw.js")
		w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
		w.Header().Set("Cache-Control", "no-cache")
		w.Write(b)
	})
	m.HandleFunc("GET /manifest.webmanifest", s.handleManifest)
	m.HandleFunc("GET /icon-192.png", iconHandler(192, false))
	m.HandleFunc("GET /icon-512.png", iconHandler(512, false))
	m.HandleFunc("GET /icon-maskable-512.png", iconHandler(512, true))
	m.HandleFunc("GET /apple-touch-icon.png", iconHandler(180, true))
}

func cacheFor(d time.Duration, h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", fmt.Sprintf("public, max-age=%d", int(d.Seconds())))
		h.ServeHTTP(w, r)
	})
}

// page wraps a page handler: it refuses cross-site form posts, since the
// page acts as you without a token, and turns errors into a message.
func (s *Server) page(h func(http.ResponseWriter, *http.Request) error) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && !sameOrigin(r) {
			http.Error(w, "cross-site request refused", http.StatusForbidden)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		if err := h(w, r); err != nil {
			s.Log.Printf("%s %s: %v", r.Method, r.URL.Path, err)
			status := http.StatusInternalServerError
			msg := "Something went wrong. The details are in the server log."
			var ue userError
			if errors.As(err, &ue) {
				status, msg = http.StatusBadRequest, ue.Error()
			}
			if r.Header.Get("HX-Request") != "" {
				w.Header().Set("HX-Retarget", "#stage")
				w.Header().Set("HX-Reswap", "innerHTML")
				w.WriteHeader(http.StatusOK)
				fmt.Fprintf(w, `<div class="card"><p class="flash bad">%s</p><div class="row"><a class="button primary" href="/">Reload</a></div></div>`, template.HTMLEscapeString(msg))
				return
			}
			http.Error(w, msg, status)
		}
	}
}

type userError struct{ error }

// sameOrigin accepts a POST from this site: Sec-Fetch-Site says so, or the
// Origin matches the host, or neither header is present (curl, old browsers).
func sameOrigin(r *http.Request) bool {
	switch r.Header.Get("Sec-Fetch-Site") {
	case "same-origin", "none":
		return true
	case "cross-site", "same-site":
		return false
	}
	o := r.Header.Get("Origin")
	if o == "" || o == "null" {
		return o == ""
	}
	u, err := url.Parse(o)
	return err == nil && u.Host == r.Host
}

// assetVersion changes whenever any embedded static file does. The app
// version alone stays the same across deploys, and both the browser and the
// service worker cache /static/ by URL, so they would keep the old files.
var assetVersion = func() string {
	h := sha256.New()
	fs.WalkDir(staticFS, "static", func(p string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			b, _ := staticFS.ReadFile(p)
			h.Write([]byte(p))
			h.Write(b)
		}
		return nil
	})
	return hex.EncodeToString(h.Sum(nil))[:10]
}()

// ---- rendering ----

type pageData struct {
	Compact                bool
	Thread                 *engine.Thread
	Pending                []engine.Thread
	AppName, Version, Page string
	Asset                  string // static files' content hash, so a deploy reaches every cache
	Env                    string // instance label, e.g. dev
	Title                  string // page title, with the label
	Panels                 []template.HTML
	Browse                 *browseData
	Stage                  *stageData
	Summary                *engine.Summary
	Focus                  map[string][]engine.Focus
	Discoveries            []session.Discovery
	Intakes                map[string]engine.Intake
	Intake                 *engine.Intake
	Outline                *engine.Outline
	OutlineNames           []string
	OutlineTrend           string
	OutlineMap             *outlineMap
	RecentOutlines         []*engine.Outline
	Games                  *gamesData
	Chain                  *chainPage
	Higher                 *higherPage
	World                  *worldPage
	Place                  *placePage
	Boards                 *boardsData
	Topics                 []string
	Saved                  []engine.SavedItem
	Past                   *pastPageData
	ConfigYAML             string
	Defaults               []defaultRow
	Quick                  quickSettings
	Sources                []catalog.Source
	Notice, Error          string
}

type defaultRow struct{ Key, Value, Help string }

// quickSettings are the few settings worth a plain control.
type quickSettings struct{ Size, NewPerDay int }

type stageData struct {
	AttemptID string
	SessionID string
	Topic     string // concept id of a topic session
	Position  int
	Size      int
	Dots      []string
	Card      *exercise.View
	Flash     *flash
	Feedback  *feedback
	Closing   *closing
	Subject   string
	CanKnow   bool
	Pool      string // learn and recall say so on the card
}

type flash struct {
	OK   bool
	Text string
}

type feedback struct {
	Map               *exercise.MapView
	Correct, Revealed bool
	Title, Image      string
	Expected, Given   string
	Note, Extra       string
}

type closing struct {
	Topic             string
	Headline, Message string
	Answered, Correct int
	Streak            int
	// Misses are this round's wrong answers and reveals, for a quick look back.
	Misses  []engine.RoundMiss
	More    int
	Lessons []engine.RoundLesson // what this round taught
	Learn   *engine.Deck         // a deck with something new to teach first
}

func (s *Server) render(w http.ResponseWriter, name string, data any) error {
	var buf bytes.Buffer
	if err := s.tmpl.ExecuteTemplate(&buf, name, data); err != nil {
		return err
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, err := buf.WriteTo(w)
	return err
}

func (s *Server) base(page string) *pageData {
	return &pageData{AppName: app.Name, Version: app.Version, Asset: assetVersion, Page: page, Env: app.EnvLabel(), Title: pageTitle()}
}

func dots(st *session.State, position int) []string {
	size := max(st.Size, position)
	out := make([]string, size)
	for i := range out {
		switch {
		case i+1 < position:
			out[i] = "done"
		case i+1 == position:
			out[i] = "now"
		}
	}
	return out
}

func (s *Server) stageFor(sid string, fl *flash) (*stageData, error) {
	shown, done, err := s.E.Peek(sid)
	if err != nil {
		return nil, err
	}
	if done {
		return s.closingFor(sid)
	}
	if shown == nil {
		return &stageData{SessionID: sid}, nil
	}
	return s.cardStage(sid, shown, fl), nil
}

func (s *Server) advanceStage(sid string, fl *flash) (*stageData, error) {
	shown, err := s.E.Advance("me", sid)
	if err != nil {
		return nil, err
	}
	if shown == nil {
		return s.closingFor(sid)
	}
	return s.cardStage(sid, shown, fl), nil
}

func (s *Server) cardStage(sid string, shown *engine.Shown, fl *flash) *stageData {
	st := &stageData{SessionID: sid, AttemptID: shown.Session.AttemptID, Topic: shown.Session.Topic, Position: shown.Position, Size: shown.Session.Size,
		Dots: dots(shown.Session, shown.Position), Card: shown.View.Question(), Flash: fl, Pool: shown.Pool}
	if c, err := s.E.Cat.Card(s.E.DB, shown.View.CardID); err == nil && len(c.Concepts) > 0 {
		sub := catalog.Subject(c.Concepts[0].ID)
		st.Subject = sub
		if cn, err := s.E.Cat.Concept(s.E.DB, sub); err == nil {
			st.Subject = cn.Title
		}
		// "I know this" makes sense for cards you'd otherwise be taught.
		st.CanKnow = shown.Pool == "learn" || shown.Pool == "new" && c.Exercise != "read" && c.Exercise != "fact"
	}
	return st
}

func (s *Server) closingFor(sid string) (*stageData, error) {
	st, err := session.Get(s.E.DB, sid)
	if err != nil {
		return nil, err
	}
	c := &closing{Answered: st.Answered, Correct: st.Correct, Topic: st.Topic}
	if sum, err := s.E.LearnerSummary(); err == nil {
		c.Streak = sum.Streak
		if sum.Limits.DueNow == 0 && sum.Limits.NewLeft == 0 {
			c.Message = "You're caught up for today. Anything more would be ahead of schedule."
		}
	}
	if c.Learn, err = s.E.LearnNext(st.Topic); err != nil {
		return nil, err
	}
	if c.Learn != nil && c.Answered == 0 && (st.Reason == "empty" || st.Reason == "caught-up") {
		c.Message = "Nothing to check yet. Meet a few first, and a later round will ask what stuck."
	}
	if c.Lessons, err = s.E.RoundLessons(sid); err != nil {
		return nil, err
	}
	switch st.Reason {
	case "empty":
		c.Headline = "Nothing due right now"
		if c.Message == "" {
			c.Message = "Check back later, or start an extra round."
		}
	case "caught-up":
		c.Headline = "That's everything for now"
	default:
		switch {
		case c.Answered == 0 && len(c.Lessons) > 0:
			c.Headline = "Something new"
		case c.Answered == 0:
			c.Headline = "Round over"
		case c.Correct == c.Answered:
			c.Headline = "Clean sweep!"
		case c.Correct*4 >= c.Answered*3:
			c.Headline = "Done. Nice work."
		case c.Correct*2 >= c.Answered:
			c.Headline = "Done. Good round."
		default:
			c.Headline = "Done. Tough round."
		}
	}
	if m, err := s.E.RoundMisses(sid); err == nil {
		if len(m) > 8 {
			c.More, m = len(m)-8, m[:8]
		}
		c.Misses = m
	}
	if c.Message == "" {
		c.Message = "Close the tab, or take another round if you have the time."
	}
	return &stageData{SessionID: sid, Closing: c}, nil
}

// ---- learn ----

func (s *Server) handlePlay(w http.ResponseWriter, r *http.Request) error {
	if !s.E.HasContent() {
		return s.render(w, "layout", s.base("empty"))
	}
	st, err := s.E.OpenSession()
	if err != nil {
		return err
	}
	d := s.base("learn")
	d.Stage = &stageData{}
	if st != nil {
		d.Stage, err = s.stageFor(st.ID, nil)
		if err != nil {
			return err
		}
	} else {
		// No round open: Play is a launcher, so offer real choices.
		d.Panels = s.panelsNamed("daily", "start", "arcade", "topics")
	}
	return s.render(w, "layout", d)
}

func (s *Server) handleNewSession(w http.ResponseWriter, r *http.Request) error {
	topic := r.FormValue("topic")
	if topic != "" && !catalog.ValidConceptID(topic) {
		return userError{fmt.Errorf("unknown topic %q", topic)}
	}
	st, err := s.E.StartSessionWith("me", engine.StartOptions{ReplaceOpen: true, Extra: r.FormValue("extra") == "1", Via: "page", Topic: topic})
	if err != nil {
		return err
	}
	stage, err := s.advanceStage(st.ID, nil)
	if err != nil {
		return err
	}
	if r.Header.Get("HX-Request") == "" && stage.Closing == nil {
		http.Redirect(w, r, "/play", http.StatusSeeOther)
		return nil
	}
	if r.Header.Get("HX-Request") == "" {
		d := s.base("learn")
		d.Stage = stage
		return s.render(w, "layout", d)
	}
	return s.render(w, "stage", stage)
}

func (s *Server) handleNext(w http.ResponseWriter, r *http.Request) error {
	stage, err := s.advanceStage(r.PathValue("sid"), nil)
	if err != nil {
		return err
	}
	return s.render(w, "stage", stage)
}

func (s *Server) handleComment(w http.ResponseWriter, r *http.Request) error {
	r.Body = http.MaxBytesReader(w, r.Body, 16384)
	if err := r.ParseForm(); err != nil {
		return userError{err}
	}
	if err := s.E.Comment("me", r.PathValue("sid"), r.PostForm.Get("attempt_id"), r.PostForm.Get("comment")); err != nil {
		return userError{err}
	}
	return nil
}

func (s *Server) downloadComments(w http.ResponseWriter, r *http.Request) error {
	notes, err := ledger.List(s.E.DB, ledger.Filter{Verb: ledger.Commented})
	if err != nil {
		return err
	}
	if notes == nil {
		notes = []*ledger.Event{}
	}
	w.Header().Set("Content-Disposition", `attachment; filename="card-notes.json"`)
	w.Header().Set("Content-Type", "application/json")
	return json.NewEncoder(w).Encode(notes)
}

func (s *Server) handleAnswer(w http.ResponseWriter, r *http.Request) error {
	if err := r.ParseForm(); err != nil {
		return userError{err}
	}
	sid := r.PathValue("sid")
	act := engine.Action{Kind: "answer"}
	if v := r.Form["action"]; len(v) > 0 {
		act.Kind = v[len(v)-1]
	}
	if d := r.FormValue("steer"); d != "" {
		act.Kind, act.Direction = "steer", d
	}
	if rt := r.FormValue("rate"); rt != "" {
		act.Kind, act.Rating = "rate", rt
	}
	act.Response = exercise.Response{Value: r.FormValue("value"), Values: r.Form["values"]}
	if self := r.FormValue("self"); self != "" {
		fmt.Sscan(self, &act.Response.Self)
		if days := r.FormValue("remind_days"); days != "" {
			d, err := strconv.Atoi(days)
			if err != nil {
				return userError{err}
			}
			act.RemindDays = d
		}
	}

	switch act.Kind {
	case "answer", "reveal":
		if act.Kind == "answer" && act.Response.Value == "" && len(act.Response.Values) == 0 && act.Response.Self == 0 {
			if v, err := s.currentView(sid); err == nil && v != nil && (v.Exercise == "choice" || v.Exercise == "map" || v.Exercise == "order") {
				stage, err := s.stageFor(sid, &flash{Text: "Pick an answer first."})
				if err != nil {
					return err
				}
				return s.render(w, "stage", stage)
			}
		}
	}

	view, _ := s.currentView(sid)
	out, err := s.E.Respond("me", sid, r.FormValue("attempt_id"), act)
	if errors.Is(err, engine.ErrStaleCard) || errors.Is(err, engine.ErrSessionEnded) {
		stage, err := s.stageFor(sid, nil)
		if err != nil {
			return err
		}
		return s.render(w, "stage", stage)
	}
	if err != nil {
		return userError{err}
	}
	if !out.Resolved {
		stage, err := s.stageFor(sid, &flash{OK: true, Text: out.Message})
		if err != nil {
			return err
		}
		return s.render(w, "stage", stage)
	}
	res := out.Result
	// A correct answer moves straight on; a wrong one, or a revealed
	// typed answer, stops on feedback so it can sink in.
	selfGraded := view != nil && view.Exercise == "reveal"
	if res != nil && res.Correct != nil && !selfGraded && (!*res.Correct || res.Note != "") {
		st, err := session.Get(s.E.DB, sid)
		if err != nil {
			return err
		}
		fb := &feedback{Map: res.Map, Correct: *res.Correct, Revealed: act.Kind == "reveal", Expected: res.Expected,
			Given: res.Given, Note: res.Note, Extra: res.Extra}
		if strings.EqualFold(strings.TrimSpace(fb.Extra), strings.TrimSpace(fb.Expected)) {
			fb.Extra = "" // the answer line already says it
		}
		if view != nil {
			fb.Title = view.Title
			fb.Image = view.Prompt.Image
			switch view.Exercise {
			case "choice", "map":
				var img string
				fb.Expected, fb.Given, img = s.choiceFeedback(view, res)
				if img != "" {
					fb.Image = img
				}
			case "cloze":
				fb.Expected = view.ClozeBefore + res.Expected + view.ClozeAfter
			}
		}
		return s.render(w, "stage", &stageData{SessionID: sid, AttemptID: r.FormValue("attempt_id"), Position: st.Shown, Size: st.Size,
			Dots: dots(st, st.Shown+1), Feedback: fb})
	}
	var fl *flash
	if res != nil && res.Correct != nil && *res.Correct && !selfGraded {
		text := "Right."
		if res.Extra != "" {
			text = "Right. " + res.Extra
		}
		fl = &flash{OK: true, Text: text}
	} else if out.Message != "" {
		fl = &flash{OK: true, Text: out.Message}
	}
	stage, err := s.advanceStage(sid, fl)
	if err != nil {
		return err
	}
	return s.render(w, "stage", stage)
}

func (s *Server) currentView(sid string) (*exercise.View, error) {
	shown, _, err := s.E.Peek(sid)
	if err != nil || shown == nil {
		return nil, err
	}
	return shown.View, nil
}

// choiceFeedback adds the right option's picture when the options were
// pictures (name to picture), since its name alone doesn't show it.
func (s *Server) choiceFeedback(v *exercise.View, res *exercise.Result) (expected, given, image string) {
	expected, given = res.Expected, res.Given
	c, err := s.E.Cat.Card(s.E.DB, v.CardID)
	if err != nil {
		return
	}
	for _, o := range v.Options {
		if o.Value == c.NoteID && o.Image != "" {
			image = o.Image
		}
	}
	return
}

// ---- you ----

func (s *Server) mePage(notice, errText string) (*pageData, error) {
	sum, err := s.E.LearnerSummary()
	if err != nil {
		return nil, err
	}
	d := s.base("me")
	d.Focus, err = s.E.FocusTopics()
	if err != nil {
		return nil, err
	}
	d.Summary, d.Notice, d.Error = sum, notice, errText
	if cs, err := s.E.Cat.Concepts(s.E.DB, "me."); err == nil {
		for _, c := range cs {
			d.Topics = append(d.Topics, strings.TrimPrefix(c.ID, "me."))
		}
	}
	return d, nil
}

func (s *Server) handleMe(w http.ResponseWriter, r *http.Request) error {
	d, err := s.mePage(r.URL.Query().Get("notice"), "")
	if err != nil {
		return err
	}
	return s.render(w, "layout", d)
}

func redirectNotice(w http.ResponseWriter, r *http.Request, to, notice string) error {
	http.Redirect(w, r, to+"?notice="+url.QueryEscape(notice), http.StatusSeeOther)
	return nil
}

func (s *Server) handleSteer(w http.ResponseWriter, r *http.Request) error {
	c, d := r.FormValue("concept"), r.FormValue("direction")
	if err := s.E.Steer("me", c, d); err != nil {
		return userError{err}
	}
	title := c
	if cn, err := s.E.Cat.Concept(s.E.DB, c); err == nil {
		title = cn.Title
	}
	msg := map[string]string{"more": "More of %s.", "less": "Less of %s.", "off": "%s is off.", "on": "%s is back on."}[d]
	return redirectNotice(w, r, "/me", fmt.Sprintf(msg, title))
}

func (s *Server) handleAssert(w http.ResponseWriter, r *http.Request) error {
	c, l := r.FormValue("concept"), r.FormValue("level")
	if err := s.E.Assert("me", c, l); err != nil {
		return userError{err}
	}
	return redirectNotice(w, r, "/me", "Noted. Cards will start at that level.")
}

func (s *Server) handleAdd(w http.ResponseWriter, r *http.Request) error {
	if err := r.ParseForm(); err != nil {
		return userError{err}
	}
	fields := map[string]any{}
	for _, k := range []string{"question", "answer", "text", "title", "url", "why", "topic"} {
		if v := strings.TrimSpace(r.FormValue(k)); v != "" {
			fields[k] = v
		}
	}
	kind := r.FormValue("kind")
	switch kind {
	case "qa", "fact", "link":
	case "term":
		fields["prompt"] = fields["question"]
		delete(fields, "question")
		var aliases []any
		for _, a := range strings.Split(r.FormValue("aliases"), ",") {
			if a = strings.TrimSpace(a); a != "" {
				aliases = append(aliases, a)
			}
		}
		if len(aliases) > 0 {
			fields["aliases"] = aliases
		}
	default:
		return userError{errors.New("unknown kind")}
	}
	if u, ok := fields["url"].(string); ok && !strings.HasPrefix(u, "https://") && !strings.HasPrefix(u, "http://") {
		d, _ := s.mePage("", "Links need to start with https:// or http://")
		return s.render(w, "layout", d)
	}
	if _, err := s.E.QuickAdd("me", kind, fields); err != nil {
		d, derr := s.mePage("", err.Error())
		if derr != nil {
			return derr
		}
		return s.render(w, "layout", d)
	}
	return redirectNotice(w, r, "/me", "Added. It will turn up in a coming round.")
}

func (s *Server) handleSaved(w http.ResponseWriter, r *http.Request) error {
	items, err := s.E.Saved(200)
	if err != nil {
		return err
	}
	d := s.base("saved")
	d.Saved = items
	d.Pending, err = s.E.PendingThreads()
	if err != nil {
		return err
	}
	return s.render(w, "layout", d)
}

// ---- settings ----

// handleQuickSettings saves the plain controls one key at a time, through
// the same validation and history as the YAML editor.
func (s *Server) handleQuickSettings(w http.ResponseWriter, r *http.Request) error {
	n := 0
	for form, key := range map[string]string{"size": "session.size", "new_per_day": "session.new_per_day"} {
		v := strings.TrimSpace(r.FormValue(form))
		if v == "" {
			continue
		}
		ch, err := s.E.SetConfigValue("me", key, v)
		if err != nil {
			return userError{err}
		}
		n += len(ch)
	}
	msg := "No changes."
	if n > 0 {
		msg = "Saved."
	}
	return redirectNotice(w, r, "/settings", msg)
}

func (s *Server) settingsPage(yamlText, notice, errText string) (*pageData, error) {
	d := s.base("settings")
	if yamlText == "" {
		b, err := s.E.ExportConfig()
		if err != nil {
			return nil, err
		}
		yamlText = string(b)
	}
	d.ConfigYAML, d.Notice, d.Error = yamlText, notice, errText
	d.Quick = quickSettings{Size: int(config.Float(s.E.DB, "session.size")), NewPerDay: int(config.Float(s.E.DB, "session.new_per_day"))}
	keys := make([]string, 0, len(config.Defaults))
	for k := range config.Defaults {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		b, _ := config.ToYAML(map[string]any{"v": config.Defaults[k]}, "")
		v := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(string(b)), "v:"))
		d.Defaults = append(d.Defaults, defaultRow{Key: k, Value: v, Help: config.Help[k]})
	}
	srcs, err := s.E.Cat.Sources(s.E.DB)
	if err != nil {
		return nil, err
	}
	d.Sources = srcs
	return d, nil
}

func (s *Server) handleSettings(w http.ResponseWriter, r *http.Request) error {
	d, err := s.settingsPage("", r.URL.Query().Get("notice"), "")
	if err != nil {
		return err
	}
	return s.render(w, "layout", d)
}

func (s *Server) handleSettingsSave(w http.ResponseWriter, r *http.Request) error {
	text := r.FormValue("yaml")
	changes, err := s.E.ImportConfig("me", []byte(text))
	if err != nil {
		d, derr := s.settingsPage(text, "", err.Error())
		if derr != nil {
			return derr
		}
		return s.render(w, "layout", d)
	}
	msg := "No changes."
	if n := len(changes); n == 1 {
		msg = "Saved 1 change."
	} else if n > 1 {
		msg = fmt.Sprintf("Saved %d changes.", n)
	}
	return redirectNotice(w, r, "/settings", msg)
}

// ---- pack assets ----

func (s *Server) handlePackAsset(w http.ResponseWriter, r *http.Request) {
	id, file := r.PathValue("pack"), r.PathValue("file")
	s.packPicture(w, r, id, r.URL.Query().Get("rev"), file)
}

func (s *Server) packPicture(w http.ResponseWriter, r *http.Request, id, rev, file string) {
	b, err := s.E.PackImage(id, rev, file)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	switch path.Ext(file) {
	case ".svg":
		w.Header().Set("Content-Type", "image/svg+xml")
		w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; sandbox")
	case ".png":
		w.Header().Set("Content-Type", "image/png")
	case ".jpg", ".jpeg":
		w.Header().Set("Content-Type", "image/jpeg")
	case ".webp":
		w.Header().Set("Content-Type", "image/webp")
	default:
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Cache-Control", "public, max-age=604800, immutable")
	w.Write(b)
}

// ---- helpers ----

func humanTime(now, t time.Time) string {
	d := now.Sub(t)
	switch {
	case d < time.Minute:
		return "just now"
	case d < time.Hour:
		return fmt.Sprintf("%d min ago", int(d.Minutes()))
	case d < 24*time.Hour && now.Day() == t.Day():
		return "today " + t.Format("15:04")
	case d < 48*time.Hour:
		return "yesterday " + t.Format("15:04")
	default:
		return t.Format("Jan 2")
	}
}

var urlRE = regexp.MustCompile(`https?://[^\s<>"]+`)

// linkify escapes text and turns bare http(s) links into links.
func linkify(s string) template.HTML {
	var b strings.Builder
	last := 0
	for _, m := range urlRE.FindAllStringIndex(s, -1) {
		b.WriteString(template.HTMLEscapeString(s[last:m[0]]))
		u := s[m[0]:m[1]]
		fmt.Fprintf(&b, `<a href="%s" target="_blank" rel="noopener noreferrer">%s</a>`,
			template.HTMLEscapeString(u), template.HTMLEscapeString(u))
		last = m[1]
	}
	b.WriteString(template.HTMLEscapeString(s[last:]))
	return template.HTML(b.String())
}
