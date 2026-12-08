package web

import (
	"errors"
	"net/http"
	"strconv"

	"skillpilot/internal/apperr"
	"skillpilot/internal/roadmap"
	"skillpilot/internal/web/views"
)

// libraryPage lists curated references for every milestone of the active roadmap, in roadmap
// order, and shows the selected milestone's study guide when one exists.
func (s *Server) libraryPage(w http.ResponseWriter, r *http.Request) {
	c, err := s.chrome(r, "Learning Library", "library")
	if err != nil {
		s.fail(w, r, err)
		return
	}
	d, err := s.libraryData(r, c.User.ID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.render(w, r, http.StatusOK, views.LibraryPage(c, d))
}

func (s *Server) libraryData(r *http.Request, userID int64) (views.LibraryData, error) {
	ctx := r.Context()
	d := views.LibraryData{}
	p, err := s.Roadmaps.Active(ctx, userID)
	if errors.Is(err, apperr.ErrNotFound) {
		return d, nil
	}
	if err != nil {
		return d, err
	}
	d.Path = &p
	want, _ := strconv.ParseInt(r.URL.Query().Get("step"), 10, 64)
	if want == 0 {
		if n, ok := p.Next(); ok {
			want = n.ID
		} else if len(p.Steps) > 0 {
			want = p.Steps[0].ID
		}
	}
	for _, st := range p.Steps {
		res, cat := s.Library.Catalog().For(s.Graph, st.SkillID)
		_, gerr := s.Library.Cached(ctx, userID, st)
		d.Items = append(d.Items, views.LibraryItem{Step: st, Resources: res, FromCategory: cat, HasGuide: gerr == nil})
	}
	for i := range d.Items {
		if d.Items[i].Step.ID == want {
			d.Selected = &d.Items[i]
			if g, err := s.Library.Cached(ctx, userID, d.Items[i].Step); err == nil {
				d.Guide = &g
			}
		}
	}
	return d, nil
}

// generateGuide writes the study guide for a milestone (LLM, or the labelled fallback).
func (s *Server) generateGuide(w http.ResponseWriter, r *http.Request) {
	id, err := pathInt64(r, "stepID")
	if err != nil {
		s.fail(w, r, apperr.ErrNotFound)
		return
	}
	g, err := s.Library.Generate(r.Context(), uid(r), id, s.Roadmaps, r.PostFormValue("refresh") == "true")
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if !isHTMX(r) {
		back(w, r, "/library?step="+strconv.FormatInt(id, 10), "Study guide ready")
		return
	}
	p, err := s.Roadmaps.Active(r.Context(), uid(r))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	st, _ := p.Step(id)
	s.render(w, r, http.StatusOK, views.GuidePanel(st, &g))
}

var _ = roadmap.Completed
