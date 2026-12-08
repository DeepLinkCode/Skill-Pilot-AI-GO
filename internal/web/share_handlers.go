package web

import (
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"skillpilot/internal/apperr"
	"skillpilot/internal/export"
	"skillpilot/internal/web/views"
)

func (s *Server) exportMarkdown(w http.ResponseWriter, r *http.Request) {
	p, err := s.Roadmaps.Active(r.Context(), uid(r))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	prof, err := s.Profiles.Get(r.Context(), uid(r))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	download(w, "text/markdown; charset=utf-8", fmt.Sprintf("skillpilot-roadmap-v%d.md", p.Version))
	_, _ = w.Write([]byte(export.Markdown(p, prof.DisplayName, time.Now())))
}

func (s *Server) exportICS(w http.ResponseWriter, r *http.Request) {
	p, err := s.Roadmaps.Active(r.Context(), uid(r))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	prof, err := s.Profiles.Get(r.Context(), uid(r))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	host := strings.TrimPrefix(strings.TrimPrefix(s.Config.CanonicalOrigin(), "https://"), "http://")
	download(w, "text/calendar; charset=utf-8", fmt.Sprintf("skillpilot-roadmap-v%d.ics", p.Version))
	_, _ = w.Write([]byte(export.ICS(p, prof.HoursPerWeek, time.Now(), host)))
}

func download(w http.ResponseWriter, contentType, name string) {
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Content-Disposition", `attachment; filename="`+name+`"`)
	w.Header().Set("X-Content-Type-Options", "nosniff")
}

// createShare issues a new read-only link (replacing any previous one) and shows it once.
func (s *Server) createShare(w http.ResponseWriter, r *http.Request) {
	if _, err := s.Roadmaps.Active(r.Context(), uid(r)); err != nil {
		s.fail(w, r, err)
		return
	}
	token, err := s.Shares.Create(r.Context(), uid(r), r.PostFormValue("show_name") == "on")
	if err != nil {
		s.fail(w, r, err)
		return
	}
	link := s.Config.CanonicalOrigin() + "/share/" + token
	if !isHTMX(r) {
		back(w, r, "/roadmap", "Share link created: "+link)
		return
	}
	toast(w, "Share link created; anyone with it can view your milestones")
	sh, _ := s.Shares.Get(r.Context(), uid(r))
	s.render(w, r, http.StatusOK, views.ShareCard(sh, link))
}

func (s *Server) revokeShare(w http.ResponseWriter, r *http.Request) {
	if err := s.Shares.Revoke(r.Context(), uid(r)); err != nil {
		s.fail(w, r, err)
		return
	}
	if !isHTMX(r) {
		back(w, r, "/roadmap", "Share link revoked")
		return
	}
	toast(w, "Share link revoked")
	s.render(w, r, http.StatusOK, views.ShareCard(export.Share{}, ""))
}

// sharedRoadmap is the public view behind a share token. It shows only the goal title, the
// milestones and their status (plus the display name if the owner opted in).
func (s *Server) sharedRoadmap(w http.ResponseWriter, r *http.Request) {
	ownerID, showName, err := s.Shares.Resolve(r.Context(), chi.URLParam(r, "token"))
	if err != nil {
		s.errorPage(w, r, http.StatusNotFound, "This share link does not exist or was revoked.")
		return
	}
	p, err := s.Roadmaps.Active(r.Context(), ownerID)
	if err != nil {
		if errors.Is(err, apperr.ErrNotFound) {
			s.errorPage(w, r, http.StatusNotFound, "This learner has no active roadmap right now.")
			return
		}
		s.fail(w, r, err)
		return
	}
	d := views.SharedData{Path: p}
	if showName {
		if prof, err := s.Profiles.Get(r.Context(), ownerID); err == nil {
			d.Owner = prof.DisplayName
		}
	}
	s.render(w, r, http.StatusOK, views.SharedRoadmap(s.theme(r), d))
}

// noIndex keeps shared pages out of search engines and referrer logs.
func noIndex(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Robots-Tag", "noindex, nofollow")
		w.Header().Set("Referrer-Policy", "no-referrer")
		next.ServeHTTP(w, r)
	})
}
