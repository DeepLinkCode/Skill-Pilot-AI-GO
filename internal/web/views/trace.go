package views

import (
	"fmt"

	"skillpilot/internal/llm"
)

// traceRow is one bar of the server-rendered trace timeline. Geometry is emitted as SVG
// attributes (allowed by the CSP), never as inline styles.
type traceRow struct {
	Y, TextY  int
	X, W      float64
	Label     string
	Duration  string
	Class     string
	TitleText string
}

const (
	traceRowH   = 22
	traceLabelW = 220.0
	traceBarW   = 300.0
	traceWidth  = 600
)

// traceRows lays out spans on a shared time axis.
func traceRows(spans []llm.Span) []traceRow {
	var total int64 = 1
	for _, s := range spans {
		total = max(total, s.StartMs+s.DurationMs)
	}
	rows := make([]traceRow, 0, len(spans))
	for i, s := range spans {
		x := traceLabelW + traceBarW*float64(s.StartMs)/float64(total)
		w := max(traceBarW*float64(s.DurationMs)/float64(total), 2)
		class := "span-" + s.Kind
		if !s.OK {
			class += " span-fail"
		}
		label := s.Kind + " · " + s.Name
		if s.Kind == "attempt" {
			label = "  ↳ " + s.Detail + " · " + s.Name
		}
		title := fmt.Sprintf("%s %s: %d ms", s.Kind, s.Name, s.DurationMs)
		if s.Error != "" {
			title += " — " + s.Error
		} else if s.Detail != "" {
			title += " — " + s.Detail
		}
		rows = append(rows, traceRow{Y: i*traceRowH + 4, TextY: i*traceRowH + 17, X: x, W: w,
			Label: truncateRunes(label, 34), Duration: fmt.Sprintf("%d ms", s.DurationMs), Class: class, TitleText: title})
	}
	return rows
}

func traceHeight(spans []llm.Span) string { return fmt.Sprint(len(spans)*traceRowH + 8) }

func traceViewBox(spans []llm.Span) string {
	return fmt.Sprintf("0 0 %d %s", traceWidth, traceHeight(spans))
}

func traceTotal(spans []llm.Span) string {
	var total int64
	for _, s := range spans {
		total = max(total, s.StartMs+s.DurationMs)
	}
	return fmt.Sprintf("%d ms", total)
}

func ftoa(f float64) string { return fmt.Sprintf("%.1f", f) }

func truncateRunes(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n-1]) + "…"
	}
	return s
}
