// Package views holds the Templ components that render SkillPilot's HTML.
package views

import (
	"encoding/json"
	"fmt"
	"net/url"
	"skillpilot/internal/aisettings"
	"skillpilot/internal/llm"
	"strconv"
	"strings"
	"time"

	"skillpilot/internal/agent"
	"skillpilot/internal/assignments"
	"skillpilot/internal/gaps"
	"skillpilot/internal/goals"
	"skillpilot/internal/profile"
	"skillpilot/internal/roadmap"
	"skillpilot/internal/skills"
)

// Chrome is the data every authenticated page needs.
type Chrome struct {
	Title  string
	Active string
	User   profile.Profile
	AI     AIStatus
	Flash  string
	Theme  string
	Path   string
	Email  string
	// Avatar is the profile picture URL, or "" to show initials.
	Avatar string
}

// Notice is a message shown on the sign-in page; Level is "info" or "error".
type Notice struct {
	Level string
	Text  string
}

// LoginData feeds the public sign-in page.
type LoginData struct {
	Theme    string
	Local    bool
	Next     string
	Notice   Notice
	Provider string
}

// AssetVersion is appended to static asset URLs so browsers fetch new CSS/JS after a deploy.
// It is set once at startup from a hash of the embedded files.
var AssetVersion = "dev"

func asset(path string) string { return path + "?v=" + AssetVersion }

// themeAttr normalises a stored theme for the data-theme attribute.
func themeAttr(t string) string {
	if profile.ValidTheme(t) {
		return t
	}
	return profile.ThemeSystem
}

var themeOptions = []struct{ Value, Label, Icon string }{
	{profile.ThemeLight, "Light", "\u2600"},
	{profile.ThemeDark, "Dark", "\u263E"},
	{profile.ThemeSystem, "System", "\u25D0"},
}

// AIStatus describes the mentor's LLM configuration for display.
type AIStatus struct {
	Configured bool
	Name       string
	Simulated  bool
	// FailureMode and FailureLabel describe the active failure lab mode when Simulated.
	FailureMode, FailureLabel string
}

type navItem struct{ Key, Label, Href, Icon string }

var nav = []navItem{
	{"overview", "Overview", "/", "◎"},
	{"skills", "My Skills", "/skills", "◆"},
	{"intel", "Skill Intelligence", "/intel", "⬡"},
	{"roadmap", "Learning Roadmap", "/roadmap", "➜"},
	{"mentor", "AI Mentor", "/mentor", "✦"},
	{"library", "Learning Library", "/library", "❖"},
	{"progress", "Progress", "/progress", "▤"},
	{"settings", "Settings", "/settings", "⚙"},
}

const htmxConfig = `{"includeIndicatorStyles":false,"allowEval":false,"allowScriptTags":false,"selfRequestsOnly":true,` +
	`"responseHandling":[{"code":"204","swap":false},{"code":"...","swap":true}]}`

func itoa(i int) string         { return strconv.Itoa(i) }
func i64(i int64) string        { return strconv.FormatInt(i, 10) }
func pct(i int) string          { return strconv.Itoa(i) + "%" }
func lvl(l skills.Level) string { return strconv.Itoa(int(l)) }

// meterClass maps a percentage to a width class (w0…w20, 5% steps), because the
// Content-Security-Policy forbids inline style attributes.
func meterClass(v int) string { return "w" + strconv.Itoa(min(max(v, 0), 100)/5) }

func initials(name string) string {
	var out []rune
	for _, f := range strings.Fields(name) {
		if r := []rune(f); len(r) > 0 && (r[0] >= 'A' && r[0] <= 'Z' || r[0] >= 'a' && r[0] <= 'z') {
			out = append(out, r[0])
		}
		if len(out) == 2 {
			break
		}
	}
	if len(out) == 0 {
		return "?"
	}
	return strings.ToUpper(string(out))
}

func years(y float64) string {
	if y == float64(int(y)) {
		return strconv.Itoa(int(y))
	}
	return strconv.FormatFloat(y, 'f', 1, 64)
}

func when(t time.Time) string {
	d := time.Since(t)
	switch {
	case d < time.Minute:
		return "just now"
	case d < time.Hour:
		return fmt.Sprintf("%d min ago", int(d.Minutes()))
	case d < 24*time.Hour:
		return fmt.Sprintf("%d h ago", int(d.Hours()))
	}
	return t.Format("2 Jan 2006")
}

func whenPtr(t *time.Time) string {
	if t == nil {
		return ""
	}
	return when(*t)
}

func stepURL(id int64, action string) string { return "/steps/" + i64(id) + "/" + action }
func goalURL(id int64, action string) string { return "/goals/" + i64(id) + "/" + action }

func reqDeleteURL(goalID int64, skillID int) string {
	return "/goals/" + i64(goalID) + "/requirements/" + itoa(skillID) + "/delete"
}

func gapStatusLabel(s gaps.Status) string {
	switch s {
	case gaps.StatusMet:
		return "Met"
	case gaps.StatusPartial:
		return "Below target"
	}
	return "Missing"
}

func kindLabel(k string) string {
	switch k {
	case "role":
		return "Target role"
	case "stack":
		return "Technology stack"
	case "project":
		return "Project"
	case "transition":
		return "Career transition"
	}
	return k
}

func sourceLabel(s string) string {
	if s == "milestone" {
		return "from milestone"
	}
	return "self-reported"
}

// actionLabel is the button text for moving a step from one status to another.
func actionLabel(from, to roadmap.Status) string {
	switch to {
	case roadmap.InProgress:
		if from == roadmap.Completed {
			return "Reopen"
		}
		if from == roadmap.Blocked || from == roadmap.Skipped {
			return "Resume"
		}
		return "Start"
	case roadmap.Completed:
		return "Mark complete"
	case roadmap.Blocked:
		return "Blocked"
	case roadmap.Skipped:
		return "Skip"
	case roadmap.NotStarted:
		return "Reset"
	}
	return string(to)
}

func requiredByNames(r gaps.Result, ids []int) string {
	var names []string
	for _, id := range ids {
		for _, it := range r.Items {
			if it.SkillID == id {
				names = append(names, it.Name)
			}
		}
	}
	return strings.Join(names, ", ")
}

func prereqNames(g *skills.Graph, ids []int) string {
	names := make([]string, len(ids))
	for i, id := range ids {
		names[i] = g.Name(id)
	}
	return strings.Join(names, ", ")
}

func pendingNames(p roadmap.Path, st roadmap.Step) string {
	var names []string
	for _, s := range p.PendingPrereqs(st) {
		names = append(names, s.SkillName)
	}
	return strings.Join(names, ", ")
}

// depthColumns groups gap items by prerequisite depth for the dependency map.
func depthColumns(items []gaps.Item) [][]gaps.Item {
	var cols [][]gaps.Item
	for _, it := range items {
		for len(cols) <= it.Depth {
			cols = append(cols, nil)
		}
		cols[it.Depth] = append(cols[it.Depth], it)
	}
	out := cols[:0]
	for _, c := range cols {
		if len(c) > 0 {
			out = append(out, c)
		}
	}
	return out
}

func inPathPrereqs(items []gaps.Item, it gaps.Item) []string {
	var out []string
	for _, p := range it.Prerequisites {
		for _, o := range items {
			if o.SkillID == p {
				out = append(out, o.Name)
			}
		}
	}
	return out
}

func topGaps(r gaps.Result, n int) []gaps.Item {
	var out []gaps.Item
	for _, it := range r.Gaps() {
		if !it.Implied {
			out = append(out, it)
		}
	}
	// Largest delta first, keeping learning order for ties.
	for i := 1; i < len(out); i++ {
		for j := i; j > 0 && out[j].Delta() > out[j-1].Delta(); j-- {
			out[j], out[j-1] = out[j-1], out[j]
		}
	}
	if len(out) > n {
		out = out[:n]
	}
	return out
}

func prettyJSON(raw json.RawMessage) string {
	var v any
	if json.Unmarshal(raw, &v) != nil {
		return string(raw)
	}
	b, _ := json.MarshalIndent(v, "", "  ")
	s := string(b)
	if len(s) > 2500 {
		s = s[:2500] + "\n…"
	}
	return s
}

func evalSourceLabel(ev assignments.Evaluation) string {
	if ev.Source == assignments.SourceLLM {
		return "AI review · " + ev.Model
	}
	return "Heuristic rubric check · code not executed"
}

func eventText(e roadmap.Event) string {
	return fmt.Sprintf("%s → %s", e.FromStatus.Label(), e.ToStatus.Label())
}

func originLabel(o string) string {
	switch o {
	case "agent":
		return "by AI Mentor"
	case "assignment":
		return "via assignment"
	}
	return "manually"
}

func goalOptionTitle(g goals.Goal) string {
	return fmt.Sprintf("%s (%d skills)", g.Title, len(g.Requirements))
}

func toolOK(t agent.ToolExecution) string {
	if t.OK {
		return "ok"
	}
	return "error"
}

func summaryCount(s roadmap.Summary) string {
	return fmt.Sprintf("%d kept · %d added · %d dropped · %d preserved", len(s.Kept), len(s.Added), len(s.Dropped), len(s.Preserved))
}

func truncateText(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n]) + "…"
	}
	return s
}

func joinNames(xs []string) string { return strings.Join(xs, ", ") }

func boolStr(b bool) string { return strconv.FormatBool(b) }

func orNone(s string) string {
	if s == "" {
		return "none"
	}
	return s
}

func stepTitle(m map[int64]string, id int64) string {
	if t, ok := m[id]; ok {
		return t
	}
	return "step from an earlier roadmap version"
}

func toolNames(ts []agent.ToolExecution) string {
	names := make([]string, len(ts))
	for i, t := range ts {
		names[i] = t.Name
	}
	return strings.Join(names, ", ")
}

func suggestions(next *roadmap.Step) []string {
	out := []string{"What skills am I missing for my goal?", "What should I do next?", "Give me a coding challenge for my next step"}
	if next != nil {
		out = append(out, "Why does "+next.SkillName+" matter for my goal?")
	}
	return append(out, "Replan my roadmap")
}

// lastSubmission pre-fills the editor with the latest saved solution so it can be refined.
func lastSubmission(ev *assignments.Evaluation) string {
	if ev == nil {
		return ""
	}
	return ev.Content
}

func evalFor(m map[int64]assignments.Evaluation, id int64) *assignments.Evaluation {
	if ev, ok := m[id]; ok {
		return &ev
	}
	return nil
}

func currentFor(r gaps.Result, skillID int) skills.Level {
	for _, it := range r.Items {
		if it.SkillID == skillID {
			return it.Current
		}
	}
	return skills.None
}

func statusFor(r gaps.Result, skillID int) gaps.Status {
	for _, it := range r.Items {
		if it.SkillID == skillID {
			return it.Status
		}
	}
	return gaps.StatusMissing
}

func colorSchemeMeta(t string) string {
	switch themeAttr(t) {
	case profile.ThemeLight:
		return "light"
	case profile.ThemeDark:
		return "dark"
	}
	return "light dark"
}

func ariaCurrent(active bool) string {
	if active {
		return "page"
	}
	return "false"
}

func noticeRole(level string) string {
	if level == "error" {
		return "alert"
	}
	return "status"
}

func proposalLabel(status string) string {
	switch status {
	case "pending":
		return "Needs your approval"
	case "approved":
		return "Approved"
	case "rejected":
		return "Rejected"
	case "failed":
		return "Failed"
	}
	return "Expired"
}

// statusText is a step status for display ("in_progress" -> "in progress").
func statusText(s roadmap.Status) string { return strings.ReplaceAll(string(s), "_", " ") }

// hostOf returns a URL's host without "www." for display next to external links.
func hostOf(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	return strings.TrimPrefix(u.Hostname(), "www.")
}

func chainAt(chain []aisettings.ChainItem, i int) aisettings.ChainItem {
	if i < len(chain) {
		return chain[i]
	}
	return aisettings.ChainItem{}
}

// providerFor is the provider whose model list the slot autocompletes from.
func providerFor(ps []aisettings.ProviderRow, cur aisettings.ChainItem) int64 {
	if cur.ProviderID != 0 {
		return cur.ProviderID
	}
	if len(ps) > 0 {
		return ps[0].ID
	}
	return 0
}

func firstModel(chain []aisettings.ChainItem) string {
	if len(chain) > 0 {
		return chain[0].Model
	}
	return ""
}

func apiLabel(api string) string {
	if api == llm.APIAnthropic {
		return "Anthropic"
	}
	return "OpenAI-compatible"
}

func keyPlaceholder(p aisettings.ProviderRow, edit bool) string {
	if edit && p.HasKey {
		return "Leave empty to keep " + p.KeyHint
	}
	return "sk-…  (stored encrypted, never shown again)"
}

func modelLabel(m llm.ModelInfo) string {
	if m.Name != "" && m.Name != m.ID {
		return m.Name
	}
	return ""
}
