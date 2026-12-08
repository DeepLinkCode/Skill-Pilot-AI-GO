// Package export renders a roadmap as portable documents: Markdown (to paste into notes or a
// README) and iCalendar (one all-day block per milestone, paced by weekly hours). Pure functions.
package export

import (
	"fmt"
	"strings"
	"time"

	"skillpilot/internal/roadmap"
)

// Markdown renders p as a checklist with objectives, assignments and rubrics.
func Markdown(p roadmap.Path, owner string, now time.Time) string {
	var b strings.Builder
	st := p.Stats()
	fmt.Fprintf(&b, "# Learning roadmap: %s\n\n_", md(p.GoalTitle))
	if owner != "" {
		fmt.Fprintf(&b, "%s · ", md(owner))
	}
	fmt.Fprintf(&b, "version %d · %d%% complete (%d/%d milestones) · %d h remaining · exported %s from SkillPilot AI_\n\n",
		p.Version, st.Percent, st.Completed, st.Total, st.HoursTotal-st.HoursDone, now.Format("2 Jan 2006"))
	for _, s := range p.Steps {
		box := " "
		if s.Status == roadmap.Completed || s.Status == roadmap.Skipped {
			box = "x"
		}
		fmt.Fprintf(&b, "## %d. [%s] %s\n\n", s.Position, box, md(s.Title))
		fmt.Fprintf(&b, "- **Skill:** %s (%s → %s) · ~%d h · status: %s\n", md(s.SkillName), s.FromLevel, s.TargetLevel,
			s.EstimatedHours, strings.ReplaceAll(string(s.Status), "_", " "))
		if s.Description != "" {
			fmt.Fprintf(&b, "- %s\n", md(s.Description))
		}
		if len(s.Objectives) > 0 {
			b.WriteString("- **Objectives:**\n")
			for _, o := range s.Objectives {
				fmt.Fprintf(&b, "  - %s\n", md(o))
			}
		}
		if a := s.Assignment; a.Title != "" {
			fmt.Fprintf(&b, "- **Assignment: %s.** %s\n", md(a.Title), md(a.Brief))
			if a.Deliverable != "" {
				fmt.Fprintf(&b, "  - Deliverable: %s\n", md(a.Deliverable))
			}
			for _, c := range a.Rubric {
				fmt.Fprintf(&b, "  - [%d pts] %s\n", c.Weight, md(c.Description))
			}
		}
		b.WriteString("\n")
	}
	return b.String()
}

// md keeps user-influenced text on one line and stops it from opening links or HTML.
func md(s string) string {
	s = strings.ReplaceAll(strings.ReplaceAll(s, "\r", ""), "\n", " ")
	return strings.NewReplacer(`\`, `\\`, "<", "&lt;", ">", "&gt;", "[", `\[`, "]", `\]`).Replace(s)
}

// ICS schedules every unfinished milestone as an all-day event, back to back from start,
// at hoursPerWeek (at least 1) so the calendar reflects the learner's real pace.
func ICS(p roadmap.Path, hoursPerWeek int, start time.Time, domain string) string {
	hoursPerWeek = max(1, hoursPerWeek)
	day := time.Date(start.Year(), start.Month(), start.Day(), 0, 0, 0, 0, time.UTC)
	stamp := start.UTC().Format("20060102T150405Z")
	var b strings.Builder
	line := func(s string) { b.WriteString(fold(s)); b.WriteString("\r\n") }
	line("BEGIN:VCALENDAR")
	line("VERSION:2.0")
	line("PRODID:-//SkillPilot AI//Roadmap export//EN")
	line("CALSCALE:GREGORIAN")
	line("X-WR-CALNAME:" + text("SkillPilot: "+p.GoalTitle))
	for _, s := range p.Steps {
		if s.Status == roadmap.Completed || s.Status == roadmap.Skipped {
			continue
		}
		days := max(1, (max(1, s.EstimatedHours)*7+hoursPerWeek-1)/hoursPerWeek)
		end := day.AddDate(0, 0, days)
		desc := fmt.Sprintf("%s → %s, about %d h.", s.FromLevel, s.TargetLevel, s.EstimatedHours)
		if s.Assignment.Title != "" {
			desc += " Assignment: " + s.Assignment.Title + ". " + s.Assignment.Brief
		}
		line("BEGIN:VEVENT")
		line(fmt.Sprintf("UID:sp-path%d-step%d@%s", p.ID, s.ID, domain))
		line("DTSTAMP:" + stamp)
		line("DTSTART;VALUE=DATE:" + day.Format("20060102"))
		line("DTEND;VALUE=DATE:" + end.Format("20060102"))
		line("SUMMARY:" + text(fmt.Sprintf("%d. %s", s.Position, s.Title)))
		line("DESCRIPTION:" + text(desc))
		line("TRANSP:TRANSPARENT")
		line("END:VEVENT")
		day = end
	}
	line("END:VCALENDAR")
	return b.String()
}

// text escapes an iCalendar TEXT value (RFC 5545 §3.3.11).
func text(s string) string {
	return strings.NewReplacer(`\`, `\\`, ";", `\;`, ",", `\,`, "\r\n", `\n`, "\n", `\n`, "\r", "").Replace(s)
}

// fold splits content lines longer than 75 octets without breaking UTF-8 sequences (RFC 5545 §3.1).
func fold(s string) string {
	if len(s) <= 75 {
		return s
	}
	var b strings.Builder
	n, limit := 0, 75
	for i := 0; i < len(s); {
		size := 1
		for i+size < len(s) && s[i+size]&0xC0 == 0x80 {
			size++
		}
		if n+size > limit {
			b.WriteString("\r\n ")
			n, limit = 0, 74 // the leading space counts towards the 75 octets
		}
		b.WriteString(s[i : i+size])
		n += size
		i += size
	}
	return b.String()
}
