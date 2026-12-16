package main

import (
	"fmt"
	"html"
	"html/template"
	"math"
	"strings"
	"time"
)

type point struct {
	Date  time.Time
	Y     float64
	Label string // the value in its own unit, e.g. "82 kg"
}

// series is one line of the Progress chart.
type series struct {
	Key, Name string
	Color     string // one of chartColors
	Dashed    bool   // second line: dashed, square markers (identity never by colour alone)
	Unit      string
	Points    []point
}

// chartColors are the hues a line can take, from the validated categorical
// palette (light and dark steps live in app.css as .c-<name>). Identity is
// also carried by line style, marker shape and end labels, so any two
// different hues stay readable.
var chartColors = []string{"blue", "orange", "aqua", "magenta", "green", "violet"}

func validColor(c string) bool {
	for _, x := range chartColors {
		if x == c {
			return true
		}
	}
	return false
}

// niceTicks returns about n round tick values covering lo..hi.
func niceTicks(lo, hi float64, n int) []float64 {
	if hi <= lo {
		hi = lo + 1
	}
	raw := (hi - lo) / float64(n)
	mag := math.Pow(10, math.Floor(math.Log10(raw)))
	step := mag
	for _, m := range []float64{1, 2, 2.5, 5, 10} {
		if m*mag >= raw {
			step = m * mag
			break
		}
	}
	var out []float64
	for v := math.Floor(lo/step) * step; v <= hi+step/2; v += step {
		out = append(out, math.Round(v*100)/100)
	}
	return out
}

// progressChart draws one line in its own unit (the user picks which).
func progressChart(s series) template.HTML {
	if len(s.Points) == 0 {
		return ""
	}
	const W, H = 360.0, 220.0
	const ml, mr, mt, mb = 40.0, 58.0, 14.0, 24.0
	lo, hi := math.Inf(1), math.Inf(-1)
	t0, t1 := s.Points[0].Date, s.Points[0].Date
	for _, p := range s.Points {
		lo, hi = math.Min(lo, p.Y), math.Max(hi, p.Y)
		if p.Date.Before(t0) {
			t0 = p.Date
		}
		if p.Date.After(t1) {
			t1 = p.Date
		}
	}
	pad := math.Max((hi-lo)*0.2, math.Max(math.Abs(hi)*0.03, 2.5))
	bottom := math.Max(0, lo-pad)
	ticks := niceTicks(bottom, hi+pad, 4)
	y0, y1 := ticks[0], ticks[len(ticks)-1]
	span := t1.Sub(t0)
	if span < 14*24*time.Hour {
		mid := t0.Add(span / 2)
		t0, t1 = mid.Add(-7*24*time.Hour), mid.Add(7*24*time.Hour)
		span = t1.Sub(t0)
	}
	x := func(t time.Time) float64 { return ml + (W-ml-mr)*float64(t.Sub(t0))/float64(span) }
	y := func(v float64) float64 { return mt + (H-mt-mb)*(1-(v-y0)/(y1-y0)) }

	unit := s.Unit
	var b strings.Builder
	fmt.Fprintf(&b, `<svg class="chart" viewBox="0 0 %g %g" role="img" aria-label="%s">`, W, H, html.EscapeString(s.Name+", "+unit))
	for _, t := range ticks {
		fmt.Fprintf(&b, `<line class="grid" x1="%g" x2="%g" y1="%.1f" y2="%.1f"/>`, ml, W-mr, y(t), y(t))
		fmt.Fprintf(&b, `<text class="tick" x="%g" y="%.1f" text-anchor="end" dy="0.32em">%s</text>`, ml-6, y(t), kg(t))
	}
	fmt.Fprintf(&b, `<text class="tick" x="%g" y="9">%s</text>`, ml-6, html.EscapeString(unit))

	// Dates along the bottom: first, last and some between, at least 48 units
	// apart (points are in date order, one per session).
	var keep []time.Time
	for i, p := range s.Points {
		d := p.Date
		if i == len(s.Points)-1 {
			for len(keep) > 0 && x(d)-x(keep[len(keep)-1]) < 48 {
				keep = keep[:len(keep)-1]
			}
			keep = append(keep, d)
		} else if len(keep) == 0 || x(d)-x(keep[len(keep)-1]) >= 48 {
			keep = append(keep, d)
		}
	}
	for i, d := range keep {
		anchor := "middle"
		if len(keep) > 1 && i == 0 {
			anchor = "start"
		} else if len(keep) > 1 && i == len(keep)-1 {
			anchor = "end"
		}
		fmt.Fprintf(&b, `<text class="tick" x="%.1f" y="%g" text-anchor="%s">%s</text>`, x(d), H-6, anchor, d.Format("2 Jan"))
	}

	fmt.Fprintf(&b, `<line class="guide" x1="0" x2="0" y1="%g" y2="%g"/>`, mt, H-mb)
	fmt.Fprintf(&b, `<g class="series c-%s%s">`, s.Color, map[bool]string{true: " dashed"}[s.Dashed])
	var path strings.Builder
	for j, p := range s.Points {
		cmd := "L"
		if j == 0 {
			cmd = "M"
		}
		fmt.Fprintf(&path, "%s%.1f %.1f", cmd, x(p.Date), y(p.Y))
	}
	fmt.Fprintf(&b, `<path class="line" d="%s"/>`, path.String())
	// Each point carries its date and value for the hover tip, and its day for
	// the card under the chart (app.js); the <title> is the fallback without JS.
	for _, p := range s.Points {
		title := html.EscapeString(p.Date.Format("Mon 2 Jan") + " · " + s.Name + ": " + p.Label)
		cx, cy := x(p.Date), y(p.Y)
		data := fmt.Sprintf(`data-x="%.1f" data-key="%s" data-day="%s" data-name="%s" data-v="%s"`, cx, p.Date.Format(dateFmt), p.Date.Format("Mon 2 Jan"),
			html.EscapeString(s.Name), html.EscapeString(p.Label))
		if s.Dashed {
			fmt.Fprintf(&b, `<rect class="mark" x="%.1f" y="%.1f" width="8" height="8" rx="1.5" %s><title>%s</title></rect>`, cx-4, cy-4, data, title)
		} else {
			fmt.Fprintf(&b, `<circle class="mark" cx="%.1f" cy="%.1f" r="4.5" %s><title>%s</title></circle>`, cx, cy, data, title)
		}
	}
	last := s.Points[len(s.Points)-1]
	fmt.Fprintf(&b, `<text class="end" x="%.1f" y="%.1f" dy="0.32em">%s</text>`, x(last.Date)+8, y(last.Y), html.EscapeString(last.Label))
	b.WriteString(`</g>`)
	b.WriteString(`</svg>`)
	return template.HTML(b.String())
}

func sortTimes(ts []time.Time) {
	for i := 1; i < len(ts); i++ {
		for j := i; j > 0 && ts[j].Before(ts[j-1]); j-- {
			ts[j], ts[j-1] = ts[j-1], ts[j]
		}
	}
}
