package main

import (
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// --- Calendar: a few weeks as a grid, like intervals.icu ---

type actView struct {
	Name, Detail, URL string
	Planned           bool
}

func hm(sec int) string {
	return fmt.Sprintf("%d:%02d", sec/3600, (sec%3600)/60)
}

// shownActs drops a planned workout once anything was done that day (the
// plan was ridden: show what was done).
func shownActs(list []Activity) []Activity {
	hasDone := false
	for _, a := range list {
		if !a.Planned {
			hasDone = true
		}
	}
	var out []Activity
	for _, a := range list {
		if !(a.Planned && hasDone) {
			out = append(out, a)
		}
	}
	return out
}

func activityURL(id string) string { return "/activity/" + url.PathEscape(id) }

func actViews(list []Activity) []actView {
	var out []actView
	for _, a := range shownActs(list) {
		var parts []string
		if a.MovingS > 0 {
			parts = append(parts, hm(a.MovingS))
		}
		if a.Distance > 0 {
			parts = append(parts, fmt.Sprintf("%.0f km", a.Distance/1000))
		}
		if a.Load > 0 {
			parts = append(parts, fmt.Sprintf("load %d", a.Load))
		}
		v := actView{Name: a.Name, Detail: strings.Join(parts, " · "), Planned: a.Planned}
		if !a.Planned {
			v.URL = activityURL(a.ID)
		}
		out = append(out, v)
	}
	return out
}

// sportClass groups intervals.icu activity types for colour.
func sportClass(t string) string {
	switch {
	case strings.Contains(t, "Ride"):
		return "ride"
	case strings.Contains(t, "Run"):
		return "run"
	}
	return "other"
}

// calItem is one entry in a day cell.
type calItem struct {
	Class, Text, Title string
	Done, Planned      bool
	Missed             bool
}

type calDay struct {
	Num, Month, URL string
	IsToday, IsPast bool
	Items           []calItem // rides, runs and workouts logged with sets
	Dots            []calItem // ticked sessions
}

type calWeek struct {
	Days    []calDay
	Summary []string
	Current bool
}

type calData struct {
	Title, PrevURL, NextURL string
	ShowsToday              bool
	DayNames                []string
	Weeks                   []calWeek
}

const calWeeks = 4

func (a *App) handleWeek(w http.ResponseWriter, r *http.Request) {
	u := uid(r)
	today := a.today()
	// By default: the two weeks before this one, this week and the next.
	start := weekStart(today).AddDate(0, 0, -14)
	if s := r.FormValue("start"); s != "" {
		if d, err := time.ParseInLocation(dateFmt, s, a.loc); err == nil {
			start = weekStart(d)
		}
	}
	end := start.AddDate(0, 0, 7*calWeeks-1)
	for i := 0; i < calWeeks; i++ {
		a.iv.EnsureWeek(r.Context(), u, start.AddDate(0, 0, 7*i), today)
	}
	from, to := start.Format(dateFmt), end.Format(dateFmt)
	logged, err := workoutsBetween(a.db, u, from, to)
	if err != nil {
		a.fail(w, err)
		return
	}
	acts, err := activitiesBetween(a.db, u, from, to)
	if err != nil {
		a.fail(w, err)
		return
	}

	data := calData{
		PrevURL:    "/week?start=" + start.AddDate(0, 0, -7*calWeeks).Format(dateFmt),
		NextURL:    "/week?start=" + start.AddDate(0, 0, 7*calWeeks).Format(dateFmt),
		ShowsToday: !today.Before(start) && !today.After(end),
		DayNames:   []string{"S", "M", "T", "W", "T", "F", "S"},
	}
	if start.Year() != end.Year() {
		data.Title = start.Format("2 Jan 2006") + " – " + end.Format("2 Jan 2006")
	} else {
		data.Title = start.Format("2 Jan") + " – " + end.Format("2 Jan")
	}

	// The routine in force on each day (past weeks show what was planned then).
	cache := map[int64]*Routine{}
	routineOn := func(ds string) (*Routine, error) {
		id, err := routineIDOn(a.db, u, ds)
		if err != nil || id == 0 {
			return nil, err
		}
		if cache[id] == nil {
			if cache[id], err = loadRoutine(a.db, u, `id=?`, id); err != nil {
				return nil, err
			}
		}
		return cache[id], nil
	}

	for wi := 0; wi < calWeeks; wi++ {
		ws := start.AddDate(0, 0, 7*wi)
		cw := calWeek{Current: ws.Equal(weekStart(today))}
		doneKind := map[string]int{}
		sportSec := map[string]int{}
		load := 0
		var ref *Routine
		for i := 0; i < 7; i++ {
			d := ws.AddDate(0, 0, i)
			ds := d.Format(dateFmt)
			wd := int(d.Weekday())
			cd := calDay{Num: d.Format("2"), URL: dayURL(ds), IsToday: d.Equal(today), IsPast: d.Before(today)}
			if d.Day() == 1 || (wi == 0 && i == 0) {
				cd.Month = d.Format("Jan")
			}
			for _, ac := range shownActs(acts[ds]) {
				cd.Items = append(cd.Items, calItem{Class: sportClass(ac.Type), Text: hm(ac.MovingS), Title: ac.Name, Done: !ac.Planned, Planned: ac.Planned})
				if !ac.Planned {
					sportSec[sportLabel(ac.Type)] += ac.MovingS
					load += ac.Load
				}
			}
			rt, err := routineOn(ds)
			if err != nil {
				a.fail(w, err)
				return
			}
			if rt != nil {
				ref = rt
			}
			doneToday := map[string]Workout{}
			for _, wk := range logged[ds] {
				doneToday[sessionKey(wk.Kind, wk.SessionName)] = wk
				doneKind[wk.Kind]++
			}
			shown := map[string]bool{}
			add := func(kind, name, mode string, done, planned bool) {
				it := calItem{Class: kind, Text: name, Title: name, Done: done, Planned: planned && !done, Missed: planned && !done && d.Before(today)}
				if mode == "sets" {
					cd.Items = append(cd.Items, it)
				} else {
					cd.Dots = append(cd.Dots, it)
				}
			}
			if rt != nil {
				for _, s := range rt.Sessions {
					key := sessionKey(s.Kind, s.Name)
					_, done := doneToday[key]
					if !done && !s.PlannedOn(wd) {
						continue
					}
					add(s.Kind, s.Name, s.Mode, done, s.PlannedOn(wd))
					shown[key] = true
				}
			}
			for _, wk := range logged[ds] { // extras and sessions no longer in the routine
				if key := sessionKey(wk.Kind, wk.SessionName); !shown[key] {
					shown[key] = true
					add(wk.Kind, wk.SessionName, wk.Mode, true, false)
				}
			}
			cw.Days = append(cw.Days, cd)
		}

		var parts []string
		for _, sp := range []string{"Ride", "Run", "Other"} {
			if sportSec[sp] > 0 {
				parts = append(parts, sp+" "+hm(sportSec[sp]))
			}
		}
		if load > 0 {
			parts = append(parts, fmt.Sprintf("load %d", load))
		}
		if len(parts) > 0 {
			cw.Summary = append(cw.Summary, strings.Join(parts, " · "))
		}
		parts = nil
		for _, k := range kinds {
			t := 0
			if ref != nil {
				t = ref.Targets[k.Key]
			}
			if t > 0 || doneKind[k.Key] > 0 {
				parts = append(parts, fmt.Sprintf("%s %d/%d", k.Label, doneKind[k.Key], t))
			}
		}
		if len(parts) > 0 {
			cw.Summary = append(cw.Summary, strings.Join(parts, " · "))
		}
		data.Weeks = append(data.Weeks, cw)
	}
	a.render(w, r, "week", page{Title: "Calendar", Tab: "week", Data: data})
}

func sportLabel(t string) string {
	switch sportClass(t) {
	case "ride":
		return "Ride"
	case "run":
		return "Run"
	}
	return "Other"
}
