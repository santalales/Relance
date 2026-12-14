package main

import (
	"fmt"
	"html/template"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"time"
)

// --- Progress: estimated 1RM and volume for one exercise, on one chart ---

// e1RM estimates a one-rep max from a set with the Epley equation,
// load × (1 + reps/30). Prediction equations are only valid up to about
// 10 reps (Reynolds et al. 2006, JSCR 20(3)), so longer sets give 0; a
// single is its own max. They assume the set went to failure, so a set
// stopped short gives a conservative estimate.
func e1RM(s SetRec) float64 {
	switch {
	case s.Kg <= 0 || s.Reps <= 0 || s.Reps > 10:
		return 0
	case s.Reps == 1:
		return s.Kg
	}
	return s.Kg * (1 + float64(s.Reps)/30)
}

// volumeLoad is the session's volume load, Σ kg × reps, the usual stand-in for
// resistance-training work (Scott et al. 2016, Sports Med 46(5);
// McBride et al. 2009, JSCR 23(1)). Bodyweight sets count reps instead.
func volumeLoad(sets []SetRec) (load float64, reps int) {
	for _, s := range sets {
		load += s.Kg * float64(s.Reps)
		reps += s.Reps
	}
	return load, reps
}

type progressOpt struct {
	ID       int64
	Name     string
	Selected bool
}

type progressRow struct {
	Date, Sets string
}

// lineChip is a toggle above the chart for one line.
type lineChip struct {
	Key, Name, Color string
	Dashed, On       bool
}

type progressData struct {
	Options  []progressOpt
	Name     string
	ExID     int64
	Chart    template.HTML
	Lines    []lineChip
	Notes    []string
	Logged   bool
	NoneOn   bool
	Sessions []progressRow
}

// The two lines of the Progress chart.
var progressLines = []struct{ Key, Name, Color string }{
	{"e1rm", "Estimated 1RM", "blue"},
	{"volume", "Volume", "orange"},
}

// lineOn reports whether the user shows a line (both are on by default).
func (a *App) lineOn(u int64, key string) bool { return getSetting(a.db, u, "line_off_"+key) == "" }

// lineColor is the user's colour for a line.
func (a *App) lineColor(u int64, key string) string {
	if c := getSetting(a.db, u, "line_color_"+key); validColor(c) {
		return c
	}
	for _, l := range progressLines {
		if l.Key == key {
			return l.Color
		}
	}
	return chartColors[0]
}

func round1(v float64) float64 { return math.Round(v*10) / 10 }

func (a *App) handleProgress(w http.ResponseWriter, r *http.Request) {
	u := uid(r)
	list, err := progressList(a.db, u)
	if err != nil {
		a.fail(w, err)
		return
	}
	data := progressData{}
	if len(list) == 0 {
		a.render(w, r, "progress", page{Title: "Progress", Tab: "progress", Data: data})
		return
	}
	sel := list[0]
	if id, err := strconv.ParseInt(r.FormValue("ex"), 10, 64); err == nil {
		for _, e := range list {
			if e.ID == id {
				sel = e
			}
		}
	}
	data.Name, data.ExID = sel.Name, sel.ID
	for _, e := range list {
		data.Options = append(data.Options, progressOpt{ID: e.ID, Name: e.Name, Selected: e.ID == sel.ID})
	}
	h, err := history(a.db, u, sel.ID, "")
	if err != nil {
		a.fail(w, err)
		return
	}
	data.Logged = len(h) > 0
	weighted := false
	for _, l := range h {
		for _, s := range l.Sets {
			weighted = weighted || s.Kg > 0
		}
	}
	var strength, volume []point
	for _, l := range h {
		d, _ := time.ParseInLocation(dateFmt, l.Date, a.loc)
		best, from := 0.0, SetRec{}
		for _, s := range l.Sets {
			if v := e1RM(s); v > best {
				best, from = v, s
			}
		}
		if best > 0 {
			strength = append(strength, point{Date: d, Y: round1(best), Label: kg(math.Round(best)),
				Title: fmt.Sprintf("%s × %d", kg(from.Kg), from.Reps)})
		}
		load, reps := volumeLoad(l.Sets)
		sets := fmt.Sprintf("%d sets, %d reps", len(l.Sets), reps)
		if weighted {
			volume = append(volume, point{Date: d, Y: math.Round(load), Label: kg(math.Round(load)), Title: sets})
		} else {
			volume = append(volume, point{Date: d, Y: float64(reps), Label: strconv.Itoa(reps), Title: sets})
		}
	}
	pts := map[string][]point{"e1rm": strength, "volume": volume}
	unitOf := map[string]string{"e1rm": "kg", "volume": "kg"}
	if !weighted { // bodyweight: no 1RM, volume is reps
		delete(pts, "e1rm")
		unitOf["volume"] = "reps"
	}
	var lines []series
	for i, l := range progressLines {
		if _, ok := pts[l.Key]; !ok {
			continue
		}
		name := l.Name
		if l.Key == "volume" && !weighted {
			name = "Total reps"
		}
		chip := lineChip{Key: l.Key, Name: name, Color: a.lineColor(u, l.Key), Dashed: i == 1, On: a.lineOn(u, l.Key)}
		data.Lines = append(data.Lines, chip)
		if !chip.On {
			continue
		}
		withUnit := make([]point, len(pts[l.Key]))
		for j, p := range pts[l.Key] {
			p.Label += " " + unitOf[l.Key]
			withUnit[j] = p
		}
		lines = append(lines, series{Key: l.Key, Name: name, Color: chip.Color, Dashed: chip.Dashed, Unit: unitOf[l.Key], Points: withUnit})
		switch {
		case l.Key == "e1rm":
			data.Notes = append(data.Notes, "1RM: Epley, best set of 1–10 reps")
		case weighted:
			data.Notes = append(data.Notes, "Volume: sets × reps × kg")
		default:
			data.Notes = append(data.Notes, "Total reps per session")
		}
	}
	data.Chart = progressChart(lines)
	data.NoneOn = len(lines) == 0
	if len(lines) > 1 {
		data.Notes = append([]string{"Change since the first session"}, data.Notes...)
	}
	for i := len(h) - 1; i >= 0 && len(data.Sessions) < 8; i-- {
		d, _ := time.ParseInLocation(dateFmt, h[i].Date, a.loc)
		data.Sessions = append(data.Sessions, progressRow{Date: d.Format("Mon 2 Jan"), Sets: setsText(h[i].Sets)})
	}
	a.render(w, r, "progress", page{Title: "Progress", Tab: "progress", Data: data})
}

func (a *App) progressRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /progress", a.handleProgress)
	// A chip above the chart shows or hides a line.
	mux.HandleFunc("POST /progress/line", func(w http.ResponseWriter, r *http.Request) {
		key := r.FormValue("line")
		for _, l := range progressLines {
			if l.Key == key {
				v := ""
				if a.lineOn(uid(r), key) {
					v = "1"
				}
				if err := setSetting(a.db, uid(r), "line_off_"+key, v); err != nil {
					a.fail(w, err)
					return
				}
			}
		}
		http.Redirect(w, r, "/progress?ex="+url.QueryEscape(r.FormValue("ex")), http.StatusSeeOther)
	})
	// A line's colour, from Settings. The other line never gets the same one.
	mux.HandleFunc("POST /settings/line-color", func(w http.ResponseWriter, r *http.Request) {
		u := uid(r)
		key, c := r.FormValue("line"), r.FormValue("color")
		var other string
		ok := false
		for _, l := range progressLines {
			if l.Key == key {
				ok = true
			} else {
				other = l.Key
			}
		}
		if !ok || !validColor(c) {
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		if a.lineColor(u, other) == c {
			if err := setSetting(a.db, u, "line_color_"+other, a.lineColor(u, key)); err != nil {
				a.fail(w, err)
				return
			}
		}
		if err := setSetting(a.db, u, "line_color_"+key, c); err != nil {
			a.fail(w, err)
			return
		}
		http.Redirect(w, r, "/settings#progress", http.StatusSeeOther)
	})
}
