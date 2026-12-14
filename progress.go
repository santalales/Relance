package main

import (
	"fmt"
	"html/template"
	"math"
	"net/http"
	"strconv"
	"time"
)

// --- Progress: estimated 1RM and volume for one exercise ---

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

type progressData struct {
	Options      []progressOpt
	Name         string
	Strength     template.HTML // estimated 1RM
	StrengthNote string
	Volume       template.HTML
	VolumeNote   string
	Logged       bool
	Sessions     []progressRow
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
	data.Name = sel.Name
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
	if weighted {
		data.Strength = lineChart(strength, "kg", "Estimated 1RM")
		data.StrengthNote = "Best set of each session, Epley: kg × (1 + reps/30). Sets over 10 reps are left out."
		data.Volume = lineChart(volume, "kg", "Volume load")
		data.VolumeNote = "Sets × reps × kg, summed per session."
	} else if len(volume) > 0 {
		data.Volume = lineChart(volume, "reps", "Total reps")
		data.VolumeNote = "Bodyweight: total reps per session."
	}
	for i := len(h) - 1; i >= 0 && len(data.Sessions) < 8; i-- {
		d, _ := time.ParseInLocation(dateFmt, h[i].Date, a.loc)
		data.Sessions = append(data.Sessions, progressRow{Date: d.Format("Mon 2 Jan"), Sets: setsText(h[i].Sets)})
	}
	a.render(w, r, "progress", page{Title: "Progress", Tab: "progress", Data: data})
}
