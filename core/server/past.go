package server

import (
	"net/http"
	"net/url"
	"time"

	"github.com/kylegrover/boredroom/core/config"
	"github.com/kylegrover/boredroom/core/engine"
)

const pastPage = 50

type pastDay struct {
	Title   string
	Answers []engine.PastAnswer
}

type pastPageData struct {
	Days   []pastDay
	Before string // this page's starting point
	Older  string // the next page's, if there is one
}

func (s *Server) handlePast(w http.ResponseWriter, r *http.Request) error {
	p := &pastPageData{Before: r.URL.Query().Get("before")}
	list, more, err := s.E.PastAnswers(p.Before, pastPage)
	if err != nil {
		return err
	}
	loc := config.Location(s.E.DB)
	for _, a := range list {
		day := time.UnixMilli(a.TS).In(loc).Format("Monday 2 January 2006")
		if n := len(p.Days); n == 0 || p.Days[n-1].Title != day {
			p.Days = append(p.Days, pastDay{Title: day})
		}
		d := &p.Days[len(p.Days)-1]
		d.Answers = append(d.Answers, a)
	}
	if more {
		p.Older = list[len(list)-1].ID
	}
	d := s.base("past")
	d.Past, d.Notice = p, r.URL.Query().Get("notice")
	return s.render(w, "layout", d)
}

func (s *Server) handleUndo(w http.ResponseWriter, r *http.Request) error {
	if err := s.E.UndoAnswer(r.FormValue("id")); err != nil {
		return userError{err}
	}
	q := url.Values{"notice": {"Undone. That answer no longer counts."}}
	if b := r.FormValue("before"); b != "" {
		q.Set("before", b)
	}
	http.Redirect(w, r, "/history?"+q.Encode(), http.StatusSeeOther)
	return nil
}
