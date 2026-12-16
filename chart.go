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
	Title string // more detail on hover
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

// progressChart draws the lines on one axis. One line is drawn in its own
// unit. Two lines of different units are each indexed to their first
// session (% change), never on two y-scales; their real values stay in the
// end labels and on hover.
func progressChart(lines []series) template.HTML {
	var shown []series
	for _, s := range lines {
		if len(s.Points) > 0 {
			shown = append(shown, s)
		}
	}
	if len(shown) == 0 {
		return ""
	}
	const W, H = 360.0, 220.0
	const ml, mr, mt, mb = 40.0, 58.0, 14.0, 24.0
	indexed := len(shown) > 1
	val := func(s series, p point) float64 {
		if indexed && s.Points[0].Y != 0 {
			return (p.Y/s.Points[0].Y - 1) * 100
		}
		return p.Y
	}

	lo, hi := math.Inf(1), math.Inf(-1)
	t0, t1 := shown[0].Points[0].Date, shown[0].Points[0].Date
	for _, s := range shown {
		for _, p := range s.Points {
			v := val(s, p)
			lo, hi = math.Min(lo, v), math.Max(hi, v)
			if p.Date.Before(t0) {
				t0 = p.Date
			}
			if p.Date.After(t1) {
				t1 = p.Date
			}
		}
	}
	minPad := 2.5
	if indexed {
		minPad = 5
	}
	pad := math.Max((hi-lo)*0.2, math.Max(math.Abs(hi)*0.03, minPad))
	bottom := lo - pad
	if !indexed {
		bottom = math.Max(0, bottom)
	}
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

	unit := shown[0].Unit
	names := shown[0].Name
	if indexed {
		unit = "% vs first"
		names += " and " + shown[1].Name
	}
	var b strings.Builder
	fmt.Fprintf(&b, `<svg class="chart" viewBox="0 0 %g %g" role="img" aria-label="%s">`, W, H, html.EscapeString(names+", "+unit))
	for _, t := range ticks {
		label := kg(t)
		if indexed {
			label = fmt.Sprintf("%+.0f%%", t)
			if t == 0 {
				label = "0%"
			}
		}
		cls := "grid"
		if indexed && t == 0 {
			cls = "grid zero"
		}
		fmt.Fprintf(&b, `<line class="%s" x1="%g" x2="%g" y1="%.1f" y2="%.1f"/>`, cls, ml, W-mr, y(t), y(t))
		fmt.Fprintf(&b, `<text class="tick" x="%g" y="%.1f" text-anchor="end" dy="0.32em">%s</text>`, ml-6, y(t), label)
	}
	fmt.Fprintf(&b, `<text class="tick" x="%g" y="9">%s</text>`, ml-6, html.EscapeString(unit))

	// Dates along the bottom: first, last and up to two between.
	var dates []time.Time
	seen := map[string]bool{}
	for _, s := range shown {
		for _, p := range s.Points {
			if k := p.Date.Format(dateFmt); !seen[k] {
				seen[k] = true
				dates = append(dates, p.Date)
			}
		}
	}
	sortTimes(dates)
	// Labels at least 48 units apart, always the last one.
	var keep []time.Time
	for i, d := range dates {
		if i == len(dates)-1 {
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

	// End labels: the latest real value of each line, pushed apart if they collide.
	ends := make([]float64, len(shown))
	for i, s := range shown {
		ends[i] = y(val(s, s.Points[len(s.Points)-1]))
	}
	if len(ends) == 2 && math.Abs(ends[0]-ends[1]) < 13 {
		mid := (ends[0] + ends[1]) / 2
		if ends[0] <= ends[1] {
			ends[0], ends[1] = mid-6.5, mid+6.5
		} else {
			ends[0], ends[1] = mid+6.5, mid-6.5
		}
	}

	fmt.Fprintf(&b, `<line class="guide" x1="0" x2="0" y1="%g" y2="%g"/>`, mt, H-mb)
	for i, s := range shown {
		fmt.Fprintf(&b, `<g class="series c-%s%s">`, s.Color, map[bool]string{true: " dashed"}[s.Dashed])
		var path strings.Builder
		for j, p := range s.Points {
			cmd := "L"
			if j == 0 {
				cmd = "M"
			}
			fmt.Fprintf(&path, "%s%.1f %.1f", cmd, x(p.Date), y(val(s, p)))
		}
		fmt.Fprintf(&b, `<path class="line" d="%s"/>`, path.String())
		// Each point carries its values for the hover/tap tip (app.js); the
		// <title> is the fallback without JS.
		for _, p := range s.Points {
			title := html.EscapeString(strings.TrimSuffix(p.Date.Format("Mon 2 Jan")+" · "+s.Name+": "+p.Label+" · "+p.Title, " · "))
			cx, cy := x(p.Date), y(val(s, p))
			data := fmt.Sprintf(`data-x="%.1f" data-day="%s" data-name="%s" data-v="%s" data-t="%s"`, cx, p.Date.Format("Mon 2 Jan"),
				html.EscapeString(s.Name), html.EscapeString(p.Label), html.EscapeString(p.Title))
			if s.Dashed {
				fmt.Fprintf(&b, `<rect class="mark" x="%.1f" y="%.1f" width="8" height="8" rx="1.5" %s><title>%s</title></rect>`, cx-4, cy-4, data, title)
			} else {
				fmt.Fprintf(&b, `<circle class="mark" cx="%.1f" cy="%.1f" r="4.5" %s><title>%s</title></circle>`, cx, cy, data, title)
			}
		}
		last := s.Points[len(s.Points)-1]
		fmt.Fprintf(&b, `<text class="end" x="%.1f" y="%.1f" dy="0.32em">%s</text>`, x(last.Date)+8, ends[i], html.EscapeString(last.Label))
		b.WriteString(`</g>`)
	}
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
