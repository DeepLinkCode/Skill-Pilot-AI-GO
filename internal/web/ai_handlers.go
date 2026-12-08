package web

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"skillpilot/internal/aisettings"
	"skillpilot/internal/apperr"
	"skillpilot/internal/auth"
	"skillpilot/internal/config"
	"skillpilot/internal/llm"
	"skillpilot/internal/web/views"
)

// errAdminOnly is returned for AI settings changes by non-admins.
var errAdminOnly = fmt.Errorf("%w: only administrators can change the AI provider", apperr.ErrConflict)

// isAdmin reports whether the signed-in user may manage AI providers: everyone in local
// development (no identity provider), otherwise identities listed in ADMIN_ACCOUNTS by verified
// email or exact subject.
func (s *Server) isAdmin(ctx context.Context, userID int64) bool {
	if s.Config.Auth.Mode != config.AuthAuth0 {
		return true
	}
	id, err := s.Auth.IdentityOf(ctx, userID)
	if err != nil {
		return false
	}
	return matchAccount(s.Config.AdminAccounts, id)
}

// matchAccount matches a verified email or an exact "provider|id" subject.
func matchAccount(list []string, id auth.Identity) bool {
	for _, e := range list {
		if strings.Contains(e, "|") {
			if e == strings.ToLower(id.Subject) {
				return true
			}
		} else if id.EmailVerified && id.Email != "" && e == id.Email {
			return true
		}
	}
	return false
}

func (s *Server) aiSettingsData(r *http.Request, c views.Chrome) (views.AISettingsData, error) {
	ctx := r.Context()
	d := views.AISettingsData{Admin: s.isAdmin(ctx, c.User.ID), Stored: s.AI.Configured(ctx), Env: s.ConfigSummary()}
	var err error
	if d.Providers, err = s.AI.Providers(ctx); err != nil {
		return d, err
	}
	if d.Chain, err = s.AI.Chain(ctx); err != nil {
		return d, err
	}
	return d, nil
}

func (s *Server) aiSettingsPage(w http.ResponseWriter, r *http.Request) {
	c, err := s.chrome(r, "AI providers", "settings")
	if err != nil {
		s.fail(w, r, err)
		return
	}
	d, err := s.aiSettingsData(r, c)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.render(w, r, http.StatusOK, views.AISettingsPage(c, d))
}

// adminOnly wraps AI settings mutations.
func (s *Server) adminOnly(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !s.isAdmin(r.Context(), uid(r)) {
			s.fail(w, r, errAdminOnly)
			return
		}
		next(w, r)
	}
}

func (s *Server) afterAIChange(w http.ResponseWriter, r *http.Request, msg string) {
	if !isHTMX(r) {
		back(w, r, "/settings/ai", msg)
		return
	}
	toast(w, msg)
	s.aiSettingsPage(w, r)
}

func (s *Server) saveAIProvider(w http.ResponseWriter, r *http.Request) {
	id, _ := strconv.ParseInt(r.PostFormValue("id"), 10, 64)
	in := aisettings.ProviderInput{Name: r.PostFormValue("name"), API: r.PostFormValue("api"), BaseURL: r.PostFormValue("base_url"),
		APIKey: r.PostFormValue("api_key"), ClearKey: r.PostFormValue("clear_key") == "on"}
	if err := in.Validate(s.Config.Production()); err != nil {
		s.fail(w, r, err)
		return
	}
	if _, err := s.AI.SaveProvider(r.Context(), id, in); err != nil {
		s.fail(w, r, err)
		return
	}
	s.Log.Info("ai provider saved", "provider", in.Name, "api", in.API, "by", uid(r))
	s.afterAIChange(w, r, "Provider "+in.Name+" saved")
}

func (s *Server) deleteAIProvider(w http.ResponseWriter, r *http.Request) {
	id, err := pathInt64(r, "providerID")
	if err == nil {
		err = s.AI.DeleteProvider(r.Context(), id)
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.afterAIChange(w, r, "Provider removed")
}

// aiModels fetches the provider's model list and renders a <datalist> for the chain inputs.
func (s *Server) aiModels(w http.ResponseWriter, r *http.Request) {
	id, err := pathInt64(r, "providerID")
	if err != nil {
		s.fail(w, r, apperr.ErrNotFound)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 25*time.Second)
	defer cancel()
	models, err := s.AI.Models(ctx, id)
	if err != nil {
		if errors.Is(err, apperr.ErrNotFound) {
			s.fail(w, r, err)
			return
		}
		toast(w, "Could not fetch models: "+llm.UserMessage(err))
		s.render(w, r, http.StatusOK, views.ModelList(id, nil, llm.UserMessage(err)))
		return
	}
	toast(w, fmt.Sprintf("%d models found", len(models)))
	s.render(w, r, http.StatusOK, views.ModelList(id, models, ""))
}

func (s *Server) saveAIChain(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		s.fail(w, r, apperr.Invalid("form", "could not read the form"))
		return
	}
	var items []aisettings.ChainItem
	for i := range aisettings.MaxChain {
		pid, _ := strconv.ParseInt(r.PostFormValue(fmt.Sprintf("provider_%d", i)), 10, 64)
		items = append(items, aisettings.ChainItem{ProviderID: pid, Model: r.PostFormValue(fmt.Sprintf("model_%d", i))})
	}
	if err := s.AI.SetChain(r.Context(), items); err != nil {
		s.fail(w, r, err)
		return
	}
	s.Log.Info("ai model chain saved", "by", uid(r))
	s.afterAIChange(w, r, "Model chain saved; it applies to the next request")
}

func (s *Server) testAIModel(w http.ResponseWriter, r *http.Request) {
	id, _ := strconv.ParseInt(r.PostFormValue("provider_id"), 10, 64)
	model := strings.TrimSpace(r.PostFormValue("model"))
	if id == 0 || model == "" {
		s.fail(w, r, apperr.Invalid("model", "choose a provider and a model"))
		return
	}
	resp, took, err := s.AI.Test(r.Context(), id, model)
	res := views.TestResult{Model: model, Took: took.Round(time.Millisecond).String()}
	if err != nil {
		if errors.Is(err, apperr.ErrNotFound) {
			s.fail(w, r, err)
			return
		}
		res.Error = llm.UserMessage(err) + " (" + string(llm.KindOf(err)) + ")"
	} else {
		res.Reply = truncate(resp.Content, 120)
		res.Model = cmpOr(resp.Model, model)
	}
	s.render(w, r, http.StatusOK, views.TestPanel(res))
}
