package web

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"sync"

	"skillpilot/internal/agent"
	"skillpilot/internal/apperr"
	"skillpilot/internal/llm"
	"skillpilot/internal/web/views"
)

func itoa(i int) string { return strconv.Itoa(i) }

func (s *Server) mentorPage(w http.ResponseWriter, r *http.Request) {
	c, err := s.chrome(r, "AI Mentor", "mentor")
	if err != nil {
		s.fail(w, r, err)
		return
	}
	msgs, err := s.Mentor.History(r.Context(), c.User.ID, 40)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	d := views.MentorData{Messages: msgs, AI: c.AI}
	if p, err := s.Roadmaps.Active(r.Context(), c.User.ID); err == nil {
		if n, ok := p.Next(); ok {
			d.Next = &n
		}
	}
	s.render(w, r, http.StatusOK, views.MentorPage(c, d))
}

func (s *Server) sendMentor(w http.ResponseWriter, r *http.Request) {
	text := r.PostFormValue("message")
	reply, err := s.Mentor.Respond(r.Context(), uid(r), text)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if !isHTMX(r) {
		back(w, r, "/mentor", "")
		return
	}
	user := agent.Message{Role: "user", Content: text, CreatedAt: reply.CreatedAt}
	bot := agent.Message{ID: reply.MessageID, Role: "assistant", Content: reply.Content, Mode: reply.Mode,
		Tools: reply.Tools, Notice: reply.Notice, Trace: reply.Trace, Actions: reply.Actions, CreatedAt: reply.CreatedAt}
	w.Header().Set("HX-Trigger", `{"chatSent":true}`)
	s.render(w, r, http.StatusOK, views.ChatExchange(user, bot))
}

// streamMentor runs one mentor turn and streams its real progress as Server-Sent Events:
// "progress" events carry short status lines (model calls, retries, model switches, tools,
// fallback); a final "done" event carries the rendered exchange, or "error" a safe message.
// app.js uses it via fetch (CSP connect-src 'self'); without JS the form posts to /mentor.
func (s *Server) streamMentor(w http.ResponseWriter, r *http.Request) {
	rc := http.NewResponseController(w)
	w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Accel-Buffering", "no") // ask nginx not to buffer the stream
	w.WriteHeader(http.StatusOK)
	var mu sync.Mutex
	send := func(event string, data any) {
		b, _ := json.Marshal(data)
		mu.Lock()
		defer mu.Unlock()
		fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event, b)
		_ = rc.Flush()
	}

	text := r.PostFormValue("message")
	ctx := llm.WithProgress(r.Context(), func(msg string) { send("progress", msg) })
	reply, err := s.Mentor.Respond(ctx, uid(r), text)
	if err != nil {
		_, msg := s.statusFor(r, err)
		send("error", msg)
		return
	}
	user := agent.Message{Role: "user", Content: text, CreatedAt: reply.CreatedAt}
	bot := agent.Message{ID: reply.MessageID, Role: "assistant", Content: reply.Content, Mode: reply.Mode,
		Tools: reply.Tools, Notice: reply.Notice, Trace: reply.Trace, Actions: reply.Actions, CreatedAt: reply.CreatedAt}
	var buf bytes.Buffer
	if err := views.ChatExchange(user, bot).Render(r.Context(), &buf); err != nil {
		send("error", "Could not render the reply.")
		return
	}
	send("done", buf.String())
}

// decideAction approves or rejects a change the mentor proposed. Approval runs the tool through
// the same registry and domain rules; the action row is single-use and owner-scoped.
func (s *Server) decideAction(approve bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id, err := pathInt64(r, "actionID")
		if err != nil {
			s.fail(w, r, apperr.ErrNotFound)
			return
		}
		a, err := s.Mentor.Decide(r.Context(), uid(r), id, approve)
		if err != nil {
			s.fail(w, r, err)
			return
		}
		msg := "Change rejected; nothing was modified"
		switch a.Status {
		case agent.ActionApproved:
			msg = "Approved: " + a.Summary
		case agent.ActionFailed:
			msg = "Could not apply the change: " + a.Error
		}
		if !isHTMX(r) {
			back(w, r, "/mentor", msg)
			return
		}
		toast(w, msg)
		s.render(w, r, http.StatusOK, views.ActionCard(a))
	}
}

func (s *Server) clearMentor(w http.ResponseWriter, r *http.Request) {
	if err := s.Mentor.Clear(r.Context(), uid(r)); err != nil {
		s.fail(w, r, err)
		return
	}
	if !isHTMX(r) {
		back(w, r, "/mentor", "Conversation cleared")
		return
	}
	toast(w, "Conversation cleared")
	w.WriteHeader(http.StatusOK)
}

// JSON API: a thin, read-mostly surface for scripts and tests.

func (s *Server) apiProfile(w http.ResponseWriter, r *http.Request) {
	p, err := s.Profiles.Get(r.Context(), uid(r))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	list, err := s.Profiles.Skills(r.Context(), p.ID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	type skillJSON struct {
		ID          int     `json:"id"`
		Name        string  `json:"name"`
		Proficiency int     `json:"proficiency"`
		Level       string  `json:"level"`
		Years       float64 `json:"years"`
		Source      string  `json:"source"`
	}
	out := struct {
		DisplayName     string      `json:"display_name"`
		JobTitle        string      `json:"job_title"`
		ExperienceYears float64     `json:"experience_years"`
		CareerGoal      string      `json:"career_goal"`
		Skills          []skillJSON `json:"skills"`
	}{p.DisplayName, p.JobTitle, p.ExperienceYears, p.CareerGoal, []skillJSON{}}
	for _, s := range list {
		out.Skills = append(out.Skills, skillJSON{s.SkillID, s.Name, int(s.Proficiency), s.Proficiency.String(), s.Years, s.Source})
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) apiGaps(w http.ResponseWriter, r *http.Request) {
	out, err := s.Mentor.Tools().Execute(r.Context(), uid(r), "analyze_skill_gaps", nil)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) apiRoadmap(w http.ResponseWriter, r *http.Request) {
	out, err := s.Mentor.Tools().Execute(r.Context(), uid(r), "get_progress", []byte(`{"include_steps":true}`))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) apiMentor(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Message string `json:"message"`
	}
	if err := decodeJSON(r, &in); err != nil {
		s.fail(w, r, err)
		return
	}
	reply, err := s.Mentor.Respond(r.Context(), uid(r), in.Message)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"mode": reply.Mode, "provider": reply.Provider, "model": reply.Model,
		"content": reply.Content, "notice": reply.Notice, "tool_calls": reply.Tools, "trace": reply.Trace, "pending_actions": reply.Actions,
	})
}

func decodeJSON(r *http.Request, v any) error {
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		var mbe *http.MaxBytesError
		if errors.As(err, &mbe) {
			return apperr.Invalid("body", "request body too large")
		}
		return apperr.Invalid("body", "invalid JSON: "+err.Error())
	}
	return nil
}
