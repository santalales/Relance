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
	Label string
	Title string // more detail on hover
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

// lineChart draws a small responsive SVG: one line, labelled points.
func lineChart(pts []point, unit, title string) template.HTML {
	const W, H = 360.0, 210.0
	const ml, mr, mt, mb = 36.0, 18.0, 22.0, 24.0
	if len(pts) == 0 {
		return ""
	}
	lo, hi := pts[0].Y, pts[0].Y
	for _, p := range pts {
		lo, hi = math.Min(lo, p.Y), math.Max(hi, p.Y)
	}
	pad := math.Max((hi-lo)*0.25, math.Max(hi*0.03, 2.5))
	ticks := niceTicks(math.Max(0, lo-pad), hi+pad, 4)
	y0, y1 := ticks[0], ticks[len(ticks)-1]
	t0, t1 := pts[0].Date, pts[len(pts)-1].Date
	span := t1.Sub(t0)
	if span < 14*24*time.Hour {
		mid := t0.Add(span / 2)
		t0, t1 = mid.Add(-7*24*time.Hour), mid.Add(7*24*time.Hour)
		span = t1.Sub(t0)
	}
	x := func(t time.Time) float64 { return ml + (W-ml-mr)*float64(t.Sub(t0))/float64(span) }
	y := func(v float64) float64 { return mt + (H-mt-mb)*(1-(v-y0)/(y1-y0)) }

	var b strings.Builder
	fmt.Fprintf(&b, `<svg class="chart" viewBox="0 0 %g %g" role="img" aria-label="%s">`, W, H, html.EscapeString(title+", "+unit))
	for _, t := range ticks {
		fmt.Fprintf(&b, `<line class="grid" x1="%g" x2="%g" y1="%.1f" y2="%.1f"/>`, ml, W-mr, y(t), y(t))
		fmt.Fprintf(&b, `<text class="tick" x="%g" y="%.1f" text-anchor="end" dy="0.32em">%s</text>`, ml-6, y(t), kg(t))
	}
	fmt.Fprintf(&b, `<text class="tick" x="%g" y="12">%s</text>`, ml-6, html.EscapeString(unit))
	// Up to four date labels along the bottom.
	nl := len(pts)
	if nl > 4 {
		nl = 4
	}
	for i := 0; i < nl; i++ {
		idx := 0
		if nl > 1 {
			idx = i * (len(pts) - 1) / (nl - 1)
		}
		anchor := "middle"
		if nl > 1 && i == 0 {
			anchor = "start"
		} else if nl > 1 && i == nl-1 {
			anchor = "end"
		}
		fmt.Fprintf(&b, `<text class="tick" x="%.1f" y="%g" text-anchor="%s">%s</text>`, x(pts[idx].Date), H-6, anchor, pts[idx].Date.Format("2 Jan"))
	}
	var path strings.Builder
	for i, p := range pts {
		cmd := "L"
		if i == 0 {
			cmd = "M"
		}
		fmt.Fprintf(&path, "%s%.1f %.1f", cmd, x(p.Date), y(p.Y))
	}
	fmt.Fprintf(&b, `<path class="line" d="%s"/>`, path.String())
	labelEvery := 1
	if len(pts) > 10 {
		labelEvery = int(math.Ceil(float64(len(pts)) / 8))
	}
	for i, p := range pts {
		fmt.Fprintf(&b, `<circle class="dot" cx="%.1f" cy="%.1f" r="3.5"><title>%s</title></circle>`, x(p.Date), y(p.Y), html.EscapeString(strings.TrimSuffix(p.Date.Format("Mon 2 Jan")+": "+p.Label+" · "+p.Title, " · ")))
		if i%labelEvery == 0 || i == len(pts)-1 {
			fmt.Fprintf(&b, `<text class="val" x="%.1f" y="%.1f" text-anchor="middle">%s</text>`, x(p.Date), y(p.Y)-9, html.EscapeString(p.Label))
		}
	}
	b.WriteString(`</svg>`)
	return template.HTML(b.String())
}
