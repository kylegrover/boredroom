package server

import (
	"bytes"
	"fmt"
	"html/template"
	"log"
	"net/http"
	"sort"
	"sync"

	"github.com/kylegrover/boredroom/core/catalog"
	"github.com/kylegrover/boredroom/core/config"
	"github.com/kylegrover/boredroom/core/engine"
)

// The home page is a list of panels. Each panel is a name, a function that
// gathers what it shows, and a template named "panel-<name>". The setting
// home.panels picks which panels appear and in what order, so trying a new
// layout is a settings change, and adding a panel is one RegisterPanel call
// and one template. Names the setting lists but nothing registered are
// skipped, so a setting written for a newer build still loads.

// Panel is one block on the home page.
type Panel struct {
	Name string
	// Data returns what the panel's template is given, or nil to leave
	// the panel out this time (nothing to show).
	Data func(s *Server, h *HomeCtx) (any, error)
}

var (
	panelsMu sync.RWMutex
	panels   = map[string]Panel{}
)

// RegisterPanel adds a panel. Its template "panel-<name>" must be defined.
func RegisterPanel(p Panel) {
	panelsMu.Lock()
	defer panelsMu.Unlock()
	panels[p.Name] = p
}

// PanelNames lists the registered panels, sorted.
func PanelNames() []string {
	panelsMu.RLock()
	defer panelsMu.RUnlock()
	out := make([]string, 0, len(panels))
	for n := range panels {
		out = append(out, n)
	}
	sort.Strings(out)
	return out
}

// HomeCtx is shared by the panels of one page, so the learner summary is
// computed at most once.
type HomeCtx struct {
	E       *engine.Engine
	summary *engine.Summary
	err     error
	done    bool
}

func (h *HomeCtx) Summary() (*engine.Summary, error) {
	if !h.done {
		h.summary, h.err = h.E.LearnerSummary()
		h.done = true
	}
	return h.summary, h.err
}

func (s *Server) handleHome(w http.ResponseWriter, r *http.Request) error {
	if !s.E.HasContent() {
		return s.render(w, "layout", s.base("empty"))
	}
	d := s.base("home")
	d.Compact = r.URL.Query().Get("view") == "list"
	h := &HomeCtx{E: s.E}
	names := config.Strings(s.E.DB, "home.panels")
	panelsMu.RLock()
	defer panelsMu.RUnlock()
	for _, name := range names {
		p, ok := panels[name]
		if !ok {
			continue
		}
		html, err := s.renderPanel(p, h)
		if err != nil {
			// One broken panel shouldn't take the page down.
			log.Printf("home panel %s: %v", name, err)
			continue
		}
		if html != "" {
			d.Panels = append(d.Panels, html)
		}
	}
	return s.render(w, "layout", d)
}

// panelsNamed renders the given built-in panels in order, skipping any that
// are empty or broken, for pages other than home that reuse them.
func (s *Server) panelsNamed(names ...string) []template.HTML {
	h := &HomeCtx{E: s.E}
	panelsMu.RLock()
	defer panelsMu.RUnlock()
	var out []template.HTML
	for _, name := range names {
		p, ok := panels[name]
		if !ok {
			continue
		}
		html, err := s.renderPanel(p, h)
		if err != nil {
			log.Printf("panel %s: %v", name, err)
			continue
		}
		if html != "" {
			out = append(out, html)
		}
	}
	return out
}

func (s *Server) renderPanel(p Panel, h *HomeCtx) (template.HTML, error) {
	data, err := p.Data(s, h)
	if err != nil || data == nil {
		return "", err
	}
	var buf bytes.Buffer
	if err := s.tmpl.ExecuteTemplate(&buf, "panel-"+p.Name, data); err != nil {
		return "", err
	}
	return template.HTML(buf.String()), nil
}

// ---- built-in panels ----

func init() {
	RegisterPanel(Panel{Name: "continue", Data: panelContinue})
	RegisterPanel(Panel{Name: "daily", Data: func(s *Server, _ *HomeCtx) (any, error) {
		p, err := s.E.TodayOutline()
		if p == nil {
			return nil, err
		}
		return p, err
	}})
	RegisterPanel(Panel{Name: "start", Data: panelStart})
	RegisterPanel(Panel{Name: "topics", Data: panelTopics})
	RegisterPanel(Panel{Name: "today", Data: panelToday})
	RegisterPanel(Panel{Name: "fact", Data: panelFact})
	RegisterPanel(Panel{Name: "browse", Data: panelBrowse})
	RegisterPanel(Panel{Name: "saved", Data: panelSaved})
}

// continue: a round that was started and not finished.
func panelContinue(s *Server, h *HomeCtx) (any, error) {
	st, err := s.E.OpenSession()
	if err != nil || st == nil || st.Shown == 0 {
		return nil, nil
	}
	title := ""
	if st.Topic != "" {
		title = s.topicTitle(st.Topic)
	}
	return map[string]any{"S": st, "Topic": title}, nil
}

// start: the plain mixed rounds.
func panelStart(s *Server, h *HomeCtx) (any, error) {
	sum, err := h.Summary()
	if err != nil {
		return nil, err
	}
	return sum.Limits, nil
}

// topics: one button per subject with cards, for a round on just that.
func panelTopics(s *Server, h *HomeCtx) (any, error) {
	sum, err := h.Summary()
	if err != nil {
		return nil, err
	}
	var out []engine.Subject
	for _, x := range sum.Subjects {
		if x.Cards > 0 && !x.Off {
			out = append(out, x)
		}
	}
	if len(out) == 0 {
		return nil, nil
	}
	// Give the three largest topics a cover; all others stay available below.
	sort.SliceStable(out, func(i, j int) bool { return out[i].Cards > out[j].Cards })
	n := min(len(out), 3)
	return struct{ Covers, More []engine.Subject }{out[:n], out[n:]}, nil
}

// today: the day's numbers.
func panelToday(s *Server, h *HomeCtx) (any, error) {
	return h.Summary()
}

// fact: one of your facts to read.
func panelFact(s *Server, h *HomeCtx) (any, error) {
	f, err := s.E.RandomFact()
	if err != nil || f == nil {
		return nil, err
	}
	return f, nil
}

// browse: links into reading mode, one per subject.
func panelBrowse(s *Server, h *HomeCtx) (any, error) {
	sum, err := h.Summary()
	if err != nil {
		return nil, err
	}
	var out []engine.Subject
	for _, x := range sum.Subjects {
		if x.Cards > 0 {
			out = append(out, x)
		}
	}
	if len(out) == 0 {
		return nil, nil
	}
	return out, nil
}

// saved: the latest few bookmarks.
func panelSaved(s *Server, h *HomeCtx) (any, error) {
	items, err := s.E.Saved(3)
	if err != nil || len(items) == 0 {
		return nil, err
	}
	return items, nil
}

func (s *Server) topicTitle(id string) string {
	if c, err := s.E.Cat.Concept(s.E.DB, id); err == nil && c.Title != "" {
		return c.Title
	}
	return catalog.Humanize(id)
}

// ---- browse ----

type browseData struct {
	Topic, Title string
	Subjects     []engine.Subject
	Notes        []engine.NoteView
	More         bool
	// Grid lays short notes out in columns instead of one long list.
	Grid bool
}

const browseLimit = 200

func (s *Server) handleBrowse(w http.ResponseWriter, r *http.Request) error {
	d := s.base("browse")
	b := &browseData{Topic: r.PathValue("topic")}
	d.Browse = b
	if b.Topic == "" {
		sum, err := s.E.LearnerSummary()
		if err != nil {
			return err
		}
		for _, x := range sum.Subjects {
			if x.Cards > 0 {
				b.Subjects = append(b.Subjects, x)
			}
		}
		return s.render(w, "layout", d)
	}
	if !catalog.ValidConceptID(b.Topic) {
		return userError{fmt.Errorf("unknown topic %q", b.Topic)}
	}
	b.Title = s.topicTitle(b.Topic)
	var err error
	if b.Notes, b.More, err = s.E.Browse(b.Topic, browseLimit); err != nil {
		return err
	}
	b.Grid = true
	for _, n := range b.Notes {
		if len(n.Title) > 60 || len(n.Fields) > 3 {
			b.Grid = false
			break
		}
	}
	return s.render(w, "layout", d)
}

func pageTitle() string { return title() }
