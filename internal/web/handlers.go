package web

import (
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"skillpilot/internal/apperr"
	"skillpilot/internal/goals"
	"skillpilot/internal/llm"
	"skillpilot/internal/profile"
	"skillpilot/internal/roadmap"
	"skillpilot/internal/skillimport"
	"skillpilot/internal/skills"
	"skillpilot/internal/web/views"
)

func (s *Server) overview(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	c, err := s.chrome(r, "Overview", "overview")
	if err != nil {
		s.fail(w, r, err)
		return
	}
	d := views.OverviewData{Profile: c.User}
	if d.Skills, err = s.Profiles.Skills(ctx, c.User.ID); err != nil {
		s.fail(w, r, err)
		return
	}
	if an, err := s.Roadmaps.Analyze(ctx, c.User.ID); err == nil {
		d.Goal, d.Gaps = &an.Goal, an.Result
	} else if !errors.Is(err, apperr.ErrNotFound) {
		s.fail(w, r, err)
		return
	}
	if p, err := s.Roadmaps.Active(ctx, c.User.ID); err == nil {
		d.Path = &p
		d.Stale, _ = s.Roadmaps.Stale(ctx, c.User.ID, p)
	}
	msgs, _ := s.Mentor.History(ctx, c.User.ID, 4)
	d.Messages = msgs
	d.Events, _ = s.Roadmaps.Events(ctx, c.User.ID, 5)
	s.render(w, r, http.StatusOK, views.OverviewPage(c, d))
}

func (s *Server) skillsData(r *http.Request, errs map[string]string) (views.Chrome, views.SkillsData, error) {
	c, err := s.chrome(r, "My Skills", "skills")
	if err != nil {
		return c, views.SkillsData{}, err
	}
	list, err := s.Profiles.Skills(r.Context(), c.User.ID)
	return c, views.SkillsData{Profile: c.User, Skills: list, Graph: s.Graph, Errors: errs}, err
}

func (s *Server) skillsPage(w http.ResponseWriter, r *http.Request) {
	c, d, err := s.skillsData(r, nil)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.render(w, r, http.StatusOK, views.SkillsPage(c, d))
}

func (s *Server) saveSkill(w http.ResponseWriter, r *http.Request) {
	in := profile.SkillInput{}
	var err error
	if in.SkillID, err = s.skillByName(r); err == nil {
		var p int
		if p, err = formInt(r, "proficiency", 0); err == nil {
			in.Proficiency = skills.Level(p)
			if in.Years, err = formFloat(r, "years"); err == nil {
				err = s.Profiles.UpsertSkill(r.Context(), uid(r), in)
			}
		}
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.afterSkillChange(w, r, s.Graph.Name(in.SkillID)+" saved")
}

// importPreview detects skills in pasted text and renders a review table. Nothing is saved.
func (s *Server) importPreview(w http.ResponseWriter, r *http.Request) {
	text := r.PostFormValue("text")
	if strings.TrimSpace(text) == "" {
		s.fail(w, r, apperr.Invalid("text", "paste a CV, a profile summary, a go.mod or a package.json"))
		return
	}
	if len(text) > skillimport.MaxInput {
		s.fail(w, r, apperr.Invalid("text", "at most 20,000 characters"))
		return
	}
	res := s.Importer.Detect(text)
	have, err := s.Profiles.Skills(r.Context(), uid(r))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	current := map[int]skills.Level{}
	for _, h := range have {
		current[h.SkillID] = h.Proficiency
	}
	d := views.ImportData{Kind: res.Kind}
	for _, m := range res.Matches {
		d.Rows = append(d.Rows, views.ImportRow{Match: m, Current: current[m.SkillID]})
	}
	s.render(w, r, http.StatusOK, views.ImportReview(d))
}

// importSkills saves the rows the user kept on the review screen, in one transaction.
func (s *Server) importSkills(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		s.fail(w, r, apperr.Invalid("form", "could not read the form"))
		return
	}
	var in []profile.SkillInput
	for _, raw := range r.PostForm["skill_id"] {
		id, err := strconv.Atoi(raw)
		if err != nil {
			s.fail(w, r, apperr.Invalid("skill_id", "unknown skill"))
			return
		}
		if r.PostFormValue("keep_"+raw) != "on" {
			continue
		}
		lv, err := strconv.Atoi(r.PostFormValue("level_" + raw))
		if err != nil {
			s.fail(w, r, apperr.Invalid("proficiency", "choose a level"))
			return
		}
		years, _ := strconv.ParseFloat(r.PostFormValue("years_"+raw), 64)
		in = append(in, profile.SkillInput{SkillID: id, Proficiency: skills.Level(lv), Years: years})
	}
	if len(in) == 0 {
		s.fail(w, r, apperr.Invalid("skill_id", "select at least one skill to import"))
		return
	}
	if len(in) > 60 {
		s.fail(w, r, apperr.Invalid("skill_id", "import at most 60 skills at once"))
		return
	}
	if err := s.Profiles.UpsertSkills(r.Context(), uid(r), in); err != nil {
		s.fail(w, r, err)
		return
	}
	s.afterSkillChange(w, r, fmt.Sprintf("Imported %d skills", len(in)))
}

func (s *Server) deleteSkill(w http.ResponseWriter, r *http.Request) {
	id, err := pathInt64(r, "skillID")
	if err == nil {
		err = s.Profiles.RemoveSkill(r.Context(), uid(r), int(id))
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.afterSkillChange(w, r, s.Graph.Name(int(id))+" removed")
}

func (s *Server) afterSkillChange(w http.ResponseWriter, r *http.Request, msg string) {
	if !isHTMX(r) {
		back(w, r, "/skills", msg)
		return
	}
	list, err := s.Profiles.Skills(r.Context(), uid(r))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	toast(w, msg)
	s.render(w, r, http.StatusOK, views.SkillTable(list))
}

func (s *Server) saveProfile(w http.ResponseWriter, r *http.Request) {
	in := profile.Input{
		DisplayName:   r.PostFormValue("display_name"),
		JobTitle:      r.PostFormValue("job_title"),
		CareerGoal:    r.PostFormValue("career_goal"),
		LearningStyle: r.PostFormValue("learning_style"),
	}
	var err error
	if in.ExperienceYears, err = formFloat(r, "experience_years"); err == nil {
		if in.HoursPerWeek, err = formInt(r, "hours_per_week", 0); err == nil {
			_, err = s.Profiles.Update(r.Context(), uid(r), in)
		}
	}
	var ve *apperr.ValidationError
	if errors.As(err, &ve) && isHTMX(r) {
		p, _ := s.Profiles.Get(r.Context(), uid(r))
		s.render(w, r, http.StatusUnprocessableEntity, views.ProfileForm(p, ve.Fields))
		return
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if !isHTMX(r) {
		back(w, r, "/skills", "Profile saved")
		return
	}
	p, _ := s.Profiles.Get(r.Context(), uid(r))
	toast(w, "Profile saved")
	s.render(w, r, http.StatusOK, views.ProfileForm(p, nil))
}

// deleteProfile deletes the signed-in user's own profile and everything that belongs to it,
// including the identity link and sessions (ON DELETE CASCADE), then signs out.
func (s *Server) deleteProfile(w http.ResponseWriter, r *http.Request) {
	if r.PostFormValue("confirm") != "DELETE" {
		s.fail(w, r, apperr.Invalid("confirm", "type DELETE to confirm"))
		return
	}
	if err := s.Profiles.Delete(r.Context(), uid(r)); err != nil {
		s.fail(w, r, err)
		return
	}
	s.sessions.clear(w)
	s.redirectAfterSignOut(w, r, "deleted")
}

func (s *Server) intelData(r *http.Request) (views.Chrome, views.IntelData, error) {
	ctx := r.Context()
	c, err := s.chrome(r, "Skill Intelligence", "intel")
	if err != nil {
		return c, views.IntelData{}, err
	}
	d := views.IntelData{Graph: s.Graph}
	if d.Templates, err = s.Goals.Templates(ctx); err != nil {
		return c, d, err
	}
	if d.Goals, err = s.Goals.List(ctx, c.User.ID); err != nil {
		return c, d, err
	}
	an, err := s.Roadmaps.Analyze(ctx, c.User.ID)
	switch {
	case err == nil:
		d.Goal, d.Gaps = &an.Goal, an.Result
	case !errors.Is(err, apperr.ErrNotFound):
		return c, d, err
	}
	if p, err := s.Roadmaps.Active(ctx, c.User.ID); err == nil {
		d.HasPath = true
		d.Stale, _ = s.Roadmaps.Stale(ctx, c.User.ID, p)
	}
	return c, d, nil
}

func (s *Server) intelPage(w http.ResponseWriter, r *http.Request) {
	c, d, err := s.intelData(r)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.render(w, r, http.StatusOK, views.IntelPage(c, d))
}

// afterIntelChange re-renders the intel page so gaps recalculate immediately.
func (s *Server) afterIntelChange(w http.ResponseWriter, r *http.Request, msg string) {
	if !isHTMX(r) {
		back(w, r, "/intel", msg)
		return
	}
	c, d, err := s.intelData(r)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	toast(w, msg)
	s.render(w, r, http.StatusOK, views.IntelPage(c, d))
}

func (s *Server) activateTemplate(w http.ResponseWriter, r *http.Request) {
	key := strings.TrimSpace(r.PostFormValue("template"))
	if _, err := s.Goals.ActivateTemplate(r.Context(), uid(r), key); err != nil {
		s.fail(w, r, err)
		return
	}
	s.afterIntelChange(w, r, "Goal changed — gaps recalculated")
}

func (s *Server) switchGoal(w http.ResponseWriter, r *http.Request) {
	id, err := formInt(r, "goal_id", 0)
	if err == nil {
		err = s.Goals.SetActive(r.Context(), s.Pool, uid(r), int64(id))
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.afterIntelChange(w, r, "Goal switched — gaps recalculated")
}

func (s *Server) createGoal(w http.ResponseWriter, r *http.Request) {
	in := goals.Input{Kind: r.PostFormValue("kind"), Title: r.PostFormValue("title"), Description: r.PostFormValue("description")}
	if _, err := s.Goals.CreateAndActivate(r.Context(), uid(r), in, nil); err != nil {
		s.fail(w, r, err)
		return
	}
	s.afterIntelChange(w, r, "Custom goal created — add required skills")
}

func (s *Server) setRequirement(w http.ResponseWriter, r *http.Request) {
	goalID, err := pathInt64(r, "goalID")
	var skillID, target int
	if err == nil {
		if skillID, err = s.skillByName(r); err == nil {
			if target, err = formInt(r, "target_level", 0); err == nil {
				err = s.Goals.SetRequirement(r.Context(), uid(r), goalID, skillID, skills.Level(target))
			}
		}
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.afterIntelChange(w, r, s.Graph.Name(skillID)+" requirement saved — gaps recalculated")
}

func (s *Server) deleteRequirement(w http.ResponseWriter, r *http.Request) {
	goalID, err := pathInt64(r, "goalID")
	var skillID int64
	if err == nil {
		if skillID, err = pathInt64(r, "skillID"); err == nil {
			err = s.Goals.RemoveRequirement(r.Context(), uid(r), goalID, int(skillID))
		}
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.afterIntelChange(w, r, s.Graph.Name(int(skillID))+" requirement removed — gaps recalculated")
}

func (s *Server) roadmapData(r *http.Request) (views.Chrome, views.RoadmapData, error) {
	ctx := r.Context()
	c, err := s.chrome(r, "Learning Roadmap", "roadmap")
	if err != nil {
		return c, views.RoadmapData{}, err
	}
	d := views.RoadmapData{Graph: s.Graph}
	if g, err := s.Goals.Active(ctx, c.User.ID); err == nil {
		d.Goal = &g
	} else if !errors.Is(err, apperr.ErrNotFound) {
		return c, d, err
	}
	p, err := s.Roadmaps.Active(ctx, c.User.ID)
	switch {
	case err == nil:
		d.Path = &p
		d.Stale, _ = s.Roadmaps.Stale(ctx, c.User.ID, p)
	case !errors.Is(err, apperr.ErrNotFound):
		return c, d, err
	}
	if d.Evals, err = s.Assignments.LatestByStep(ctx, c.User.ID); err != nil {
		return c, d, err
	}
	if d.Share, err = s.Shares.Get(ctx, c.User.ID); err != nil {
		return c, d, err
	}
	d.Levels, err = s.Profiles.Levels(ctx, c.User.ID)
	return c, d, err
}

func (s *Server) roadmapPage(w http.ResponseWriter, r *http.Request) {
	c, d, err := s.roadmapData(r)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.render(w, r, http.StatusOK, views.RoadmapPage(c, d))
}

func (s *Server) afterRoadmapChange(w http.ResponseWriter, r *http.Request, msg string) {
	if !isHTMX(r) {
		back(w, r, "/roadmap", msg)
		return
	}
	c, d, err := s.roadmapData(r)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	toast(w, msg)
	// Builds may come from other pages; push the roadmap URL so the swap matches the address bar.
	if !strings.HasSuffix(r.Header.Get("HX-Current-URL"), "/roadmap") {
		w.Header().Set("HX-Push-Url", "/roadmap")
	}
	s.render(w, r, http.StatusOK, views.RoadmapPage(c, d))
}

func (s *Server) buildRoadmap(w http.ResponseWriter, r *http.Request) {
	reason := strings.TrimSpace(r.PostFormValue("reason"))
	if reason == "" {
		reason = "generated from the UI"
	}
	p, err := s.Roadmaps.Build(r.Context(), uid(r), truncate(reason, 200))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	msg := "Roadmap v" + itoa(p.Version) + " created"
	if p.Version > 1 {
		msg += " — completed work carried over"
	}
	s.afterRoadmapChange(w, r, msg)
}

func (s *Server) stepStatus(w http.ResponseWriter, r *http.Request) {
	id, err := pathInt64(r, "stepID")
	if err != nil {
		s.fail(w, r, err)
		return
	}
	in := roadmap.TransitionInput{StepID: id, To: roadmap.Status(r.PostFormValue("status")), Origin: "manual"}
	if exp := r.PostFormValue("expected"); exp != "" {
		st := roadmap.Status(exp)
		in.Expected = &st
	}
	if r.PostFormValue("origin") == "assignment" {
		in.Origin = "assignment"
	}
	res, err := s.Roadmaps.Transition(r.Context(), uid(r), in)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	msg := res.Step.Title + ": " + res.Step.Status.Label()
	if !res.Changed {
		msg = "No change: already " + res.Step.Status.Label()
	} else if p, err := s.Roadmaps.Active(r.Context(), uid(r)); err == nil && res.Step.Status == roadmap.Completed {
		if n, ok := p.Next(); ok {
			msg += " · Next: " + n.Title
		} else {
			msg += " · No more open milestones"
		}
	}
	s.afterRoadmapChange(w, r, msg)
}

func (s *Server) moveStep(w http.ResponseWriter, r *http.Request) {
	id, err := pathInt64(r, "stepID")
	if err == nil {
		delta := 1
		if r.PostFormValue("dir") == "up" {
			delta = -1
		}
		err = s.Roadmaps.Move(r.Context(), uid(r), id, delta)
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.afterRoadmapChange(w, r, "Step moved")
}

func (s *Server) acceptLevel(w http.ResponseWriter, r *http.Request) {
	id, err := pathInt64(r, "stepID")
	var st roadmap.Step
	if err == nil {
		st, err = s.Roadmaps.AcceptLevel(r.Context(), uid(r), id)
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.afterRoadmapChange(w, r, st.SkillName+" is now "+st.TargetLevel.String()+" in your profile")
}

func (s *Server) submitAssignment(w http.ResponseWriter, r *http.Request) {
	id, err := pathInt64(r, "stepID")
	if err != nil {
		s.fail(w, r, err)
		return
	}
	ev, err := s.Assignments.Submit(r.Context(), uid(r), id, r.PostFormValue("content"))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if !isHTMX(r) {
		back(w, r, "/roadmap", "Evaluated: "+itoa(ev.Score)+"/100")
		return
	}
	p, err := s.Roadmaps.Active(r.Context(), uid(r))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	st, _ := p.Step(id)
	toast(w, "Evaluated: "+itoa(ev.Score)+"/100")
	s.render(w, r, http.StatusOK, views.EvaluationView(ev, st))
}

func (s *Server) progressPage(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	c, err := s.chrome(r, "Progress", "progress")
	if err != nil {
		s.fail(w, r, err)
		return
	}
	d := views.ProgressData{Steps: map[int64]string{}}
	if p, err := s.Roadmaps.Active(ctx, c.User.ID); err == nil {
		d.Path = &p
	} else if !errors.Is(err, apperr.ErrNotFound) {
		s.fail(w, r, err)
		return
	}
	d.Events, _ = s.Roadmaps.Events(ctx, c.User.ID, 30)
	d.Evals, _ = s.Assignments.History(ctx, c.User.ID, 30)
	d.History, _ = s.Roadmaps.History(ctx, c.User.ID)
	for _, e := range d.Events {
		d.Steps[e.StepID] = e.StepTitle
	}
	if d.Path != nil {
		for _, st := range d.Path.Steps {
			d.Steps[st.ID] = st.Title
		}
	}
	s.render(w, r, http.StatusOK, views.ProgressPage(c, d))
}

func (s *Server) settingsPage(w http.ResponseWriter, r *http.Request) {
	c, err := s.chrome(r, "Settings", "settings")
	if err != nil {
		s.fail(w, r, err)
		return
	}
	stats, _ := s.Mentor.Stats(r.Context(), c.User.ID)
	s.render(w, r, http.StatusOK, views.SettingsPage(c, views.SettingsData{Profile: c.User, AI: c.AI, Stats: stats, Config: s.LiveSummary(r.Context()), FailureModes: failureOptions()}))
}

func failureOptions() []views.Option {
	out := make([]views.Option, 0, len(llm.FailureModes))
	for _, m := range llm.FailureModes {
		out = append(out, views.Option{Value: string(m), Label: m.Label()})
	}
	return out
}

// setFailureMode switches the per-user failure lab. It accepts mode=<llm.FailureMode>, or the
// original on=true|false switch (true = provider unavailable).
func (s *Server) setFailureMode(w http.ResponseWriter, r *http.Request) {
	mode := llm.FailureMode(r.PostFormValue("mode"))
	if mode == "" {
		mode = llm.FailNone
		if r.PostFormValue("on") == "true" {
			mode = llm.FailUnavailable
		}
	}
	if !mode.Valid() {
		s.fail(w, r, apperr.Invalid("mode", "unknown failure mode"))
		return
	}
	if err := s.Profiles.SetFailureMode(r.Context(), uid(r), string(mode)); err != nil {
		s.fail(w, r, err)
		return
	}
	msg := "LLM failure simulation off"
	if mode != llm.FailNone {
		msg = "Simulating: " + mode.Label() + " — mentor and evaluator will fall back"
	}
	if !isHTMX(r) {
		back(w, r, "/settings", msg)
		return
	}
	toast(w, msg)
	s.settingsPage(w, r)
}
