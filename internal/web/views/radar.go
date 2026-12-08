package views

import (
	"fmt"
	"math"
	"strings"

	"skillpilot/internal/gaps"
	"skillpilot/internal/skills"
)

// Radar geometry: a square viewBox with the chart centred and room for labels.
const (
	radarSize   = 360.0
	radarCenter = radarSize / 2
	radarRadius = 118.0
	radarMax    = float64(skills.Expert)
)

type radarAxis struct {
	X1, Y1, X2, Y2 string // spoke
	LX, LY         string // label position
	Anchor         string
	Label          string
	Title          string
}

type radarModel struct {
	Rings   []string // polygon points for levels 1..5
	Axes    []radarAxis
	Target  string
	Current string
	Dots    []radarDot
}

type radarDot struct {
	CX, CY, Class, Title string
}

// radar builds a spider chart of current vs target level for the goal's explicit requirements
// (implied prerequisites are listed separately on the page). It needs at least three axes.
func radar(r gaps.Result) (radarModel, bool) {
	var items []gaps.Item
	for _, it := range r.Items {
		if !it.Implied {
			items = append(items, it)
		}
	}
	n := len(items)
	if n < 3 {
		return radarModel{}, false
	}
	if n > 12 {
		items, n = items[:12], 12
	}
	pt := func(i int, level float64) (float64, float64) {
		a := -math.Pi/2 + 2*math.Pi*float64(i)/float64(n)
		d := radarRadius * level / radarMax
		return radarCenter + d*math.Cos(a), radarCenter + d*math.Sin(a)
	}
	poly := func(level func(i int) float64) string {
		var b strings.Builder
		for i := range n {
			x, y := pt(i, level(i))
			fmt.Fprintf(&b, "%.1f,%.1f ", x, y)
		}
		return strings.TrimSpace(b.String())
	}
	m := radarModel{}
	for l := 1; l <= int(radarMax); l++ {
		m.Rings = append(m.Rings, poly(func(int) float64 { return float64(l) }))
	}
	m.Target = poly(func(i int) float64 { return float64(items[i].Target) })
	m.Current = poly(func(i int) float64 { return float64(min(items[i].Current, items[i].Target+1)) })
	for i, it := range items {
		x, y := pt(i, radarMax)
		lx, ly := pt(i, radarMax+1.15)
		anchor := "middle"
		switch {
		case lx < radarCenter-8:
			anchor = "end"
		case lx > radarCenter+8:
			anchor = "start"
		}
		title := fmt.Sprintf("%s: %s of %s", it.Name, it.Current, it.Target)
		m.Axes = append(m.Axes, radarAxis{
			X1: f1(radarCenter), Y1: f1(radarCenter), X2: f1(x), Y2: f1(y),
			LX: f1(lx), LY: f1(ly + 4), Anchor: anchor, Label: truncateRunes(it.Name, 16), Title: title,
		})
		cx, cy := pt(i, float64(it.Current))
		m.Dots = append(m.Dots, radarDot{CX: f1(cx), CY: f1(cy), Class: "radar-dot " + string(it.Status), Title: title})
	}
	return m, true
}

func f1(v float64) string { return fmt.Sprintf("%.1f", v) }

func radarDescription(r gaps.Result) string {
	var parts []string
	for _, it := range r.Items {
		if !it.Implied {
			parts = append(parts, fmt.Sprintf("%s %s of %s", it.Name, it.Current, it.Target))
		}
	}
	return strings.Join(parts, "; ")
}
