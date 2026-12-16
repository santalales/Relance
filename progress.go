package main

import (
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

// bestSet is the session's heaviest single set by load × reps (the volume
// load of one set; Scott et al. 2016, Sports Med 46(5)), and the set it came
// from. Bodyweight sets compare by reps alone, and then load is the reps.
func bestSet(sets []SetRec, weighted bool) (load float64, from SetRec) {
	for _, s := range sets {
		v := float64(s.Reps)
		if weighted {
			v = s.Kg * float64(s.Reps)
		}
		if v > load {
			load, from = v, s
		}
	}
	return load, from
}

type progressOpt struct {
	ID       int64
	Name     string
	Selected bool
}

// dayInfo is one session's full data, shown under the chart: the latest one
// at first, the day of a tapped point after that.
type dayInfo struct {
	Key, Label string // YYYY-MM-DD and "Tue 1 Dec"
	Sets       []SetRec
	E1RM       string // "" when no set counts (bodyweight or over 10 reps)
	Volume     string
	VolName    string // "Volume", or "Reps" for bodyweight
	Latest     bool
}

// lineChip picks the line the chart shows (one at a time).
type lineChip struct {
	Key, Name, Color string
	Dashed, On       bool
}

type progressData struct {
	Options []progressOpt
	Name    string
	ExID    int64
	Chart   template.HTML
	Lines   []lineChip
	Logged  bool
	Days    []dayInfo // newest first
}

// The two lines of the Progress chart.
var progressLines = []struct{ Key, Name, Color string }{
	{"e1rm", "Estimated 1RM", "blue"},
	{"volume", "Volume", "orange"},
}

// shownLine is the line the user last picked: the chart shows one at a time,
// estimated 1RM unless they chose volume.
func (a *App) shownLine(u int64) string {
	if getSetting(a.db, u, "progress_line") == "volume" {
		return "volume"
	}
	return "e1rm"
}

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
		best := 0.0
		for _, s := range l.Sets {
			best = math.Max(best, e1RM(s))
		}
		if best > 0 {
			strength = append(strength, point{Date: d, Y: round1(best), Label: kg(math.Round(best))})
		}
		load, set := bestSet(l.Sets, weighted)
		day := dayInfo{Key: l.Date, Label: d.Format("Mon 2 Jan"), Sets: l.Sets, VolName: "Volume"}
		if best > 0 && weighted {
			day.E1RM = kg(math.Round(best)) + " kg"
		}
		if weighted {
			day.Volume = kg(math.Round(load)) + " kg"
		} else {
			day.Volume, day.VolName = strconv.Itoa(set.Reps)+" reps", "Reps"
		}
		data.Days = append([]dayInfo{day}, data.Days...)
		if load <= 0 {
			continue
		}
		if weighted {
			volume = append(volume, point{Date: d, Y: math.Round(load), Label: kg(math.Round(load))})
		} else {
			volume = append(volume, point{Date: d, Y: load, Label: strconv.Itoa(set.Reps)})
		}
	}
	pts := map[string][]point{"e1rm": strength, "volume": volume}
	unitOf := map[string]string{"e1rm": "kg", "volume": "kg"}
	if !weighted { // bodyweight: no 1RM, volume is reps
		delete(pts, "e1rm")
		unitOf["volume"] = "reps"
	}
	if len(data.Days) > 0 {
		data.Days[0].Latest = true
	}
	shown := a.shownLine(u)
	if _, ok := pts[shown]; !ok {
		shown = "volume"
	}
	var line series
	for i, l := range progressLines {
		if _, ok := pts[l.Key]; !ok {
			continue
		}
		name := l.Name
		if l.Key == "volume" && !weighted {
			name = "Reps"
		}
		chip := lineChip{Key: l.Key, Name: name, Color: a.lineColor(u, l.Key), Dashed: i == 1, On: l.Key == shown}
		data.Lines = append(data.Lines, chip)
		if !chip.On {
			continue
		}
		withUnit := make([]point, len(pts[l.Key]))
		for j, p := range pts[l.Key] {
			p.Label += " " + unitOf[l.Key]
			withUnit[j] = p
		}
		short := map[string]string{"e1rm": "e1RM"}[l.Key]
		if short == "" {
			short = name
		}
		line = series{Key: l.Key, Name: short, Color: chip.Color, Dashed: chip.Dashed, Unit: unitOf[l.Key], Points: withUnit}
	}
	data.Chart = progressChart(line)
	a.render(w, r, "progress", page{Title: "Progress", Tab: "progress", Data: data})
}

func (a *App) progressRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /progress", a.handleProgress)
	// A chip above the chart picks the line it shows.
	mux.HandleFunc("POST /progress/line", func(w http.ResponseWriter, r *http.Request) {
		key := r.FormValue("line")
		for _, l := range progressLines {
			if l.Key == key {
				if err := setSetting(a.db, uid(r), "progress_line", key); err != nil {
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
