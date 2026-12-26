// Package exercise prepares, renders and grades the core exercise types:
// choice, reveal, typed, cloze, order, map, read and fact. Grading lives in
// the core so every answer in the ledger was graded the same way.
package exercise

import (
	"errors"
	"fmt"
	"math"
	"math/rand/v2"
	"net/url"
	"strconv"
	"strings"

	"github.com/kylegrover/boredroom/core/catalog"
	"github.com/kylegrover/boredroom/core/ledger"
)

// Presented is what was shown, stored in the presented event so grading and
// re-rendering use exactly the options the learner saw.
type Presented struct {
	Exercise string   `json:"exercise"`
	Options  []string `json:"options,omitempty"` // choice and identify: note ids in display order
	Items    []string `json:"items,omitempty"`   // order: items in display order
	Expect   string   `json:"expect,omitempty"`  // expected value (note id or text)
	Mode     string   `json:"mode,omitempty"`    // map: identify | locate
	Kind     int      `json:"kind_version,omitempty"`
}

// Content is a prompt or option: text, an image, or both.
type Content struct {
	Text  string `json:"text"`
	Image string `json:"image"`
}

// Option is one choice or order item.
type Option struct {
	Value string `json:"value"`
	Content
}

// MapShape is one country (or other shape) drawn on a map.
type MapShape struct {
	Value string  `json:"value"`
	Title string  `json:"title"`
	D     string  `json:"d"`
	Class string  `json:"class"`
	Dot   bool    `json:"dot"`
	CX    float64 `json:"cx"`
	CY    float64 `json:"cy"`
	R     float64 `json:"r"`
}

// MapView is an SVG map in lon/-lat coordinates, scaled in x by ScaleX.
type MapView struct {
	ViewBox   string     `json:"view_box"`
	ScaleX    float64    `json:"scale_x"`
	Shapes    []MapShape `json:"shapes,omitempty"`
	Clickable bool       `json:"clickable"`
}

// View is everything a page needs to draw a card.
type View struct {
	CanRemind   bool     `json:"can_remind,omitempty"`
	CardID      string   `json:"card_id,omitempty"`
	Exercise    string   `json:"exercise"`
	Title       string   `json:"title"`
	Prompt      Content  `json:"prompt"`
	Options     []Option `json:"options,omitempty"`
	Map         *MapView `json:"map,omitempty"`
	ClozeBefore string   `json:"cloze_before"`
	ClozeAfter  string   `json:"cloze_after"`
	ClozeHint   string   `json:"cloze_hint"`
	Items       []Option `json:"items,omitempty"`
	Answer      string   `json:"answer"` // reveal and fact: the back of the card
	Extra       string   `json:"extra"`
	Hint        string   `json:"hint"`
	LinkURL     string   `json:"link_url"`
	LinkTitle   string   `json:"link_title"`
	Numeric     bool     `json:"numeric"`
}

// Question is the pre-answer view shared by the page and learn API. Note
// IDs often spell out the answer. Only send positions in this presentation,
// never the mapping used to grade them or the post-answer explanation.
func (v *View) Question() *View {
	q := *v
	q.CardID = ""
	if v.Exercise != "fact" && v.Exercise != "reveal" {
		q.Extra = ""
	}
	q.Options = append([]Option(nil), v.Options...)
	for i := range q.Options {
		q.Options[i].Value = strconv.Itoa(i)
	}
	if v.Map != nil {
		m := *v.Map
		m.Shapes = append([]MapShape(nil), v.Map.Shapes...)
		for i := range m.Shapes {
			m.Shapes[i].Title = ""
			if m.Shapes[i].Value != "" {
				m.Shapes[i].Value = strconv.Itoa(i)
			}
		}
		q.Map = &m
	}
	return &q
}

// Selection resolves only a handle that Question actually offered.
func (v *View) Selection(value string) (string, error) {
	i, err := strconv.Atoi(value)
	if err == nil && i >= 0 && strconv.Itoa(i) == value {
		if i < len(v.Options) {
			return v.Options[i].Value, nil
		}
		if v.Map != nil && v.Map.Clickable && i < len(v.Map.Shapes) && v.Map.Shapes[i].Value != "" {
			return v.Map.Shapes[i].Value, nil
		}
	}
	return "", errors.New("invalid selection")
}

// OptionCount includes actual clickable shapes, not background geography.
func (v *View) OptionCount() int {
	if v.Map == nil || !v.Map.Clickable {
		return len(v.Options)
	}
	n := 0
	for _, s := range v.Map.Shapes {
		if s.Value != "" {
			n++
		}
	}
	return n
}

// Response is what the learner sent back.
type Response struct {
	Value  string   // choice value, typed text, clicked shape
	Values []string // order
	Self   int      // reveal: 1 again, 2 hard, 3 good, 4 easy
	// Judged is set by the engine, never by a client: an AI judge said a
	// typed answer that fuzzy matching rejected is still right.
	Judged bool `json:"-"`
}

// Result is a graded response.
type Result struct {
	Map      *MapView `json:"map,omitempty"` // non-interactive correction for a miss or reveal
	Correct  *bool    `json:"correct,omitempty"`
	Grade    int      `json:"grade"`    // FSRS rating 1..4; 0 means no rating
	Expected string   `json:"expected"` // the right answer, for feedback
	Given    string   `json:"given"`
	Note     string   `json:"note"` // e.g. "Close: watch the accents"
	Extra    string   `json:"extra"`
	Judged   string   `json:"judged,omitempty"` // "ai" when an AI judge accepted it
}

// Loaded bundles a card with its note and kind.
type Loaded struct {
	Card *catalog.Card
	Note *catalog.Note
	Kind *catalog.KindSpec
	T    catalog.TemplateSpec
}

// ErrMissingTemplate means an edit removed the template of an existing card.
var ErrMissingTemplate = errors.New("missing card template")

// Load reads a card, its note and its template.
func Load(x ledger.Execer, cat *catalog.Catalog, cardID string) (*Loaded, error) {
	c, err := cat.Card(x, cardID)
	if err != nil {
		return nil, fmt.Errorf("card %s: %w", cardID, err)
	}
	n, err := cat.Note(x, c.NoteID)
	if err != nil {
		return nil, fmt.Errorf("note %s: %w", c.NoteID, err)
	}
	k, err := cat.Kind(x, n.KindID)
	if err != nil {
		return nil, fmt.Errorf("kind %s: %w", n.KindID, err)
	}
	t, ok := k.Templates[c.Template]
	if !ok {
		return nil, fmt.Errorf("%w: kind %s has no template %s", ErrMissingTemplate, k.ID, c.Template)
	}
	return &Loaded{Card: c, Note: n, Kind: k, T: t}, nil
}

// Teach presents a card with its answer showing, to be read, not answered.
func Teach(l *Loaded) *Presented { return &Presented{Exercise: "fact", Kind: l.Kind.Version} }

func (l *Loaded) field(name string) string { return catalog.FieldString(l.Note.Fields[name]) }

// Prepare decides the random parts of a presentation: which format, which
// distractors, in which order. format is a preference; a format the template
// doesn't offer falls back to its default.
func Prepare(x ledger.Execer, cat *catalog.Catalog, l *Loaded, format string, rnd *rand.Rand) (*Presented, error) {
	if format == "" || !l.T.Allows(format) {
		format = l.T.Exercise
	}
	p := &Presented{Exercise: format, Kind: l.Kind.Version}
	if l.T.Map != nil {
		p.Mode = l.T.Map.Mode
		if format == "choice" && p.Mode == "identify" {
			p.Exercise = "map" // pick a name beside the highlighted map
		}
	}
	switch p.Exercise {
	case "choice":
		opts, err := distractors(x, cat, l, l.T.Options, rnd)
		if err != nil {
			return nil, err
		}
		p.Options, p.Expect = opts, l.Note.ID
	case "map":
		p.Expect = l.Note.ID
		if p.Mode == "identify" {
			opts, err := distractors(x, cat, l, l.T.Options, rnd)
			if err != nil {
				return nil, err
			}
			p.Options = opts
		}
	case "order":
		items := listField(l.Note.Fields[l.T.Items])
		if len(items) < 2 {
			return nil, errors.New("order card needs at least two items")
		}
		shown := append([]string(nil), items...)
		for tries := 0; tries < 10; tries++ {
			rnd.Shuffle(len(shown), func(i, j int) { shown[i], shown[j] = shown[j], shown[i] })
			if !equal(shown, items) {
				break
			}
		}
		p.Items = shown
	case "typed":
		p.Expect = catalog.Expand(l.T.Answer, l.Note.Fields)
		if p.Expect == "" {
			return nil, errors.New("typed card has no answer")
		}
	case "cloze":
		_, gap, _, _ := splitCloze(catalog.Expand(l.T.Text, l.Note.Fields))
		p.Expect = gap
	}
	return p, nil
}

func listField(v any) []string {
	l, _ := v.([]any)
	out := make([]string, 0, len(l))
	for _, e := range l {
		out = append(out, catalog.FieldString(e))
	}
	return out
}

func equal(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func optionLabel(n *catalog.Note, t catalog.TemplateSpec) string {
	for _, field := range t.Requires {
		if catalog.FieldString(n.Fields[field]) == "" {
			return ""
		}
	}
	return catalog.First(catalog.FieldString(n.Fields[t.Options.From]))
}

func distractorCount(o *catalog.OptionsSpec) int {
	if o.N > 0 {
		return o.N
	}
	return 3
}

// OptionCount predicts the size of the choice set without randomizing every
// candidate. The composer caches this per kind and template for one pick.
func OptionCount(notes []*catalog.Note, t catalog.TemplateSpec) int {
	labels := map[string]bool{}
	limit := 1 + distractorCount(t.Options)
	for _, n := range notes {
		if label := optionLabel(n, t); label != "" {
			labels[label] = true
		}
		if len(labels) >= limit {
			break
		}
	}
	return len(labels)
}

// distractors picks the answer plus n other notes of the same kind,
// preferring notes that share the near field (same region, same letter type).
func distractors(x ledger.Execer, cat *catalog.Catalog, l *Loaded, o *catalog.OptionsSpec, rnd *rand.Rand) ([]string, error) {
	n := distractorCount(o)
	all, err := cat.NotesOfKind(x, l.Note.KindID)
	if err != nil {
		return nil, err
	}
	answerLabel := catalog.First(l.field(o.From))
	near := ""
	if o.Near != "" {
		near = l.field(o.Near)
	}
	var close, far []string
	labels := map[string]bool{answerLabel: true}
	for _, c := range rnd.Perm(len(all)) {
		cand := all[c]
		lbl := optionLabel(cand, l.T)
		if cand.ID == l.Note.ID || lbl == "" || labels[lbl] {
			continue
		}
		labels[lbl] = true
		if near != "" && catalog.FieldString(cand.Fields[o.Near]) == near {
			close = append(close, cand.ID)
		} else {
			far = append(far, cand.ID)
		}
	}
	picked := append(close, far...)
	if len(picked) > n {
		picked = picked[:n]
	}
	opts := append(picked, l.Note.ID)
	rnd.Shuffle(len(opts), func(i, j int) { opts[i], opts[j] = opts[j], opts[i] })
	return opts, nil
}

// AssetURL turns an image field into a URL the page can load.
func AssetURL(n *catalog.Note, v string) string {
	name, relative := catalog.PackImagePath(v)
	if !relative {
		return v
	}
	if pack, ok := strings.CutPrefix(n.SourceID, "pack:"); ok && n.PackRevision != "" {
		return "/packs/" + url.PathEscape(pack) + "/" + name + "?rev=" + n.PackRevision
	}
	return ""
}

// content renders a template string, as an image when it is exactly one
// image field.
func content(l *Loaded, n *catalog.Note, k *catalog.KindSpec, tmpl string) Content {
	if f, ok := catalog.SoleField(tmpl); ok && k.Fields[f].Type == "image" {
		return Content{Image: AssetURL(n, catalog.FieldString(n.Fields[f]))}
	}
	return Content{Text: catalog.Expand(tmpl, n.Fields)}
}

// Render draws a card exactly as it was presented.
func Render(x ledger.Execer, cat *catalog.Catalog, l *Loaded, p *Presented) (*View, error) {
	t := l.T
	ex := p.exercise(t)
	v := &View{
		CanRemind: ex == "reveal" && l.Card.Exercise == "reveal" && l.Card.Schedule == "srs",
		CardID:    l.Card.ID,
		Exercise:  ex,
		Title:     catalog.Expand(t.Title, l.Note.Fields),
		Hint:      catalog.Expand(t.Hint, l.Note.Fields),
		Extra:     catalog.ExpandText(t.Extra, l.Note.Fields),
	}
	if t.Prompt != "" {
		v.Prompt = content(l, l.Note, l.Kind, t.Prompt)
	}
	if t.Map != nil && ex != "map" && p.Mode == "identify" {
		mv, err := mapView(x, cat, l, p) // the highlighted country beside a typed answer
		if err != nil {
			return nil, err
		}
		v.Map = mv
	}
	switch ex {
	case "choice":
		opts, err := optionViews(x, cat, l, t.Options.From, p.Options)
		if err != nil {
			return nil, err
		}
		v.Options = opts
	case "reveal", "fact":
		v.Answer = strings.Join(catalog.Alternatives(catalog.Expand(t.Answer, l.Note.Fields)), " / ")
		if ex == "fact" && t.Exercise != "fact" { // a lesson: one answer, said once
			v.Answer = catalog.First(catalog.Expand(t.Answer, l.Note.Fields))
			if strings.EqualFold(strings.TrimSpace(v.Extra), strings.TrimSpace(v.Answer)) {
				v.Extra = ""
			}
		}
		if ex == "fact" && v.Answer == "" {
			v.Answer = v.Prompt.Text
		}
	case "typed":
		v.Numeric = t.GradingFor(ex) == "numeric"
	case "cloze":
		before, _, hint, after := splitCloze(catalog.Expand(t.Text, l.Note.Fields))
		v.ClozeBefore, v.ClozeHint, v.ClozeAfter = before, hint, after
	case "order":
		for _, it := range p.Items {
			v.Items = append(v.Items, Option{Value: it, Content: Content{Text: it}})
		}
	case "read":
		v.LinkURL = catalog.Expand(t.URL, l.Note.Fields)
		v.LinkTitle = v.Title
		if v.LinkTitle == "" {
			v.LinkTitle = v.LinkURL
		}
	case "map":
		mv, err := mapView(x, cat, l, p)
		if err != nil {
			return nil, err
		}
		v.Map = mv
		if p.Mode == "identify" {
			opts, err := optionViews(x, cat, l, t.Options.From, p.Options)
			if err != nil {
				return nil, err
			}
			v.Options = opts
		}
	}
	return v, nil
}

// exercise is the format this card was shown in; events written before
// formats existed carry the template's exercise.
func (p *Presented) exercise(t catalog.TemplateSpec) string {
	if p.Exercise != "" {
		return p.Exercise
	}
	return t.Exercise
}

// ExerciseFor returns the format a presentation used.
func (p *Presented) ExerciseFor(t catalog.TemplateSpec) string { return p.exercise(t) }

func optionViews(x ledger.Execer, cat *catalog.Catalog, l *Loaded, from string, ids []string) ([]Option, error) {
	var out []Option
	for _, id := range ids {
		n, err := cat.Note(x, id)
		if err != nil {
			return nil, err
		}
		var c Content
		if l.Kind.Fields[from].Type == "image" {
			c.Image = AssetURL(n, catalog.FieldString(n.Fields[from]))
		} else {
			c.Text = catalog.First(catalog.FieldString(n.Fields[from]))
		}
		out = append(out, Option{Value: id, Content: c})
	}
	return out, nil
}

// splitCloze splits "Yo [[fui::ir, past]] al cine" into before, gap, hint, after.
func splitCloze(s string) (before, gap, hint, after string) {
	i := strings.Index(s, "[[")
	j := strings.Index(s, "]]")
	if i < 0 || j < i {
		return s, "", "", ""
	}
	gap = s[i+2 : j]
	if g, h, ok := strings.Cut(gap, "::"); ok {
		gap, hint = g, h
	}
	rest := strings.ReplaceAll(strings.ReplaceAll(s[j+2:], "[[", ""), "]]", "")
	return s[:i], gap, hint, rest
}

// namesAnother reports whether a typed answer spells another note's answer to
// the same question, so "Cerium" isn't taken as a typo for "Cesium".
func namesAnother(x ledger.Execer, cat *catalog.Catalog, l *Loaded, given string) (bool, error) {
	notes, err := cat.NotesOfKind(x, l.Note.KindID)
	if err != nil {
		return false, err
	}
	for _, n := range notes {
		if n.ID == l.Note.ID {
			continue
		}
		if m := FuzzyMatch(given, catalog.Alternatives(catalog.Expand(l.T.Answer, n.Fields))); m == Exact || m == AccentsOnly {
			return true, nil
		}
	}
	return false, nil
}

// Grade grades a response against what was presented.
func Grade(x ledger.Execer, cat *catalog.Catalog, l *Loaded, p *Presented, r Response) (Result, error) {
	t := l.T
	res := Result{Given: r.Value, Extra: catalog.ExpandText(t.Extra, l.Note.Fields)}
	ex := p.exercise(t)
	if t.GradingFor(ex) == "none" {
		return res, nil
	}
	switch ex {
	case "choice", "map":
		valid := p.Mode == "locate"
		for _, o := range p.Options {
			if o == r.Value {
				valid = true
			}
		}
		if !valid {
			return res, fmt.Errorf("%q was not one of the options", r.Value)
		}
		from := ""
		if t.Options != nil {
			from = t.Options.From
		} else if t.Map != nil {
			from = t.Map.Label
		}
		if from == "" {
			from = l.Kind.PrimaryField()
		}
		res.Expected = catalog.First(l.field(from))
		if n, err := cat.Note(x, r.Value); err == nil {
			if l.Kind.Fields[from].Type != "image" {
				res.Given = catalog.First(catalog.FieldString(n.Fields[from]))
			} else {
				res.Given = catalog.First(catalog.FieldString(n.Fields[l.Kind.PrimaryField()]))
				res.Expected = catalog.First(l.field(l.Kind.PrimaryField()))
			}
		}
		ok := r.Value == p.Expect
		res.Correct = &ok
		res.Grade = gradeFor(ok)
	case "typed", "cloze":
		expect := p.Expect
		res.Expected = catalog.First(expect)
		g := t.GradingFor(ex)
		switch g {
		case "numeric":
			ok := numericMatch(r.Value, expect, t.Tolerance)
			res.Correct = &ok
			res.Grade = gradeFor(ok)
		case "exact":
			ok := false
			for _, a := range catalog.Alternatives(expect) {
				if normSpace(r.Value) == normSpace(a) {
					ok = true
				}
			}
			res.Correct = &ok
			res.Grade = gradeFor(ok)
		case "form":
			m := FuzzyMatch(r.Value, catalog.Alternatives(expect))
			ok := m == Exact || m == AccentsOnly
			res.Correct = &ok
			res.Grade = gradeFor(ok)
			switch m {
			case AccentsOnly:
				res.Note = "Right, but watch the accents."
			case Typo:
				res.Note = "Close: check the ending and spelling."
			}
		default: // fuzzy
			m := FuzzyMatch(r.Value, catalog.Alternatives(expect))
			if m == Typo && ex == "typed" {
				other, err := namesAnother(x, cat, l, r.Value)
				if err != nil {
					return res, err
				}
				if other {
					m = NoMatch
				}
			}
			ok := m != NoMatch
			res.Correct = &ok
			switch m {
			case Exact:
				res.Grade = 3
			case AccentsOnly:
				res.Grade = 3
				res.Note = "Right, but watch the accents."
			case Typo:
				res.Grade = 2
				res.Note = "Close enough: check the spelling."
			default:
				if r.Judged {
					ok = true
					res.Grade = 3
					res.Note = "Accepted as another name or spelling."
					res.Judged = "ai"
				} else {
					res.Grade = 1
				}
			}
		}
	case "reveal":
		if r.Self < 1 || r.Self > 4 {
			return res, errors.New("reveal needs a self-grade from 1 to 4")
		}
		ok := r.Self >= 2
		res.Correct = &ok
		res.Grade = r.Self
		res.Expected = catalog.Expand(t.Answer, l.Note.Fields)
	case "order":
		items := listField(l.Note.Fields[t.Items])
		ok := equal(r.Values, items)
		res.Correct = &ok
		res.Grade = gradeFor(ok)
		res.Expected = strings.Join(items, " → ")
		res.Given = strings.Join(r.Values, " → ")
	case "fact", "read":
		res.Grade = 0 // acknowledged, not graded
	}
	return res, nil
}

// ChooseFormat picks how to ask a card from the learner's preferences:
// concept prefix to formats in order of preference. The longest prefix that
// matches one of the card's concepts wins; "mix" picks any format the
// template offers. With no preference, the template's default is used.
func ChooseFormat(prefs map[string][]string, c *catalog.Card, t catalog.TemplateSpec, rnd *rand.Rand) string {
	best, bestLen := []string(nil), -1
	for prefix, formats := range prefs {
		for _, ref := range c.Concepts {
			if (ref.ID == prefix || strings.HasPrefix(ref.ID, prefix+".") || prefix == "*") && len(prefix) > bestLen {
				best, bestLen = formats, len(prefix)
			}
		}
	}
	for _, f := range best {
		if f == "mix" {
			all := t.FormatList()
			return all[rnd.IntN(len(all))]
		}
		if t.Allows(f) {
			return f
		}
	}
	return t.Exercise
}

func gradeFor(ok bool) int {
	if ok {
		return 3
	}
	return 1
}

func numericMatch(given, expect string, tol float64) bool {
	g, err := strconv.ParseFloat(strings.ReplaceAll(strings.TrimSpace(given), ",", ""), 64)
	if err != nil {
		return false
	}
	for _, a := range catalog.Alternatives(expect) {
		e, err := strconv.ParseFloat(strings.ReplaceAll(a, ",", ""), 64)
		if err == nil && math.Abs(g-e) <= tol+1e-9 {
			return true
		}
	}
	return false
}
