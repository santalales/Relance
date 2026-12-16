package main

import (
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// --- Week: Sunday to Saturday ---

type actView struct {
	Name, Detail, URL string
	Planned           bool
	External          bool // URL opens intervals.icu in a new tab
}

// hms formats a duration as hh:mm:ss.
func hms(sec int) string {
	return fmt.Sprintf("%02d:%02d:%02d", sec/3600, (sec%3600)/60, sec%60)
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

// plannedURL opens a planned workout's day on the intervals.icu calendar,
// where it can be opened, edited or sent to a device.
func plannedURL(date string) string { return "https://intervals.icu/calendar/" + url.PathEscape(date) }

func actViews(list []Activity) []actView {
	var out []actView
	for _, a := range shownActs(list) {
		parts := []string{humanType(a.Type)}
		if a.MovingS > 0 {
			parts = append(parts, hms(a.MovingS))
		}
		if a.Distance > 0 {
			parts = append(parts, fmt.Sprintf("%.0f km", a.Distance/1000))
		}
		if a.Load > 0 {
			parts = append(parts, fmt.Sprintf("load %d", a.Load))
		}
		v := actView{Name: a.Name, Detail: strings.Join(parts, " · "), Planned: a.Planned}
		if a.Planned {
			v.URL, v.External = plannedURL(a.Date), true
		} else {
			v.URL = activityURL(a.ID)
		}
		out = append(out, v)
	}
	return out
}

// humanType turns an intervals.icu type into words: "VirtualRide" → "Virtual ride".
func humanType(t string) string {
	var b strings.Builder
	for i, r := range t {
		if i > 0 && r >= 'A' && r <= 'Z' {
			b.WriteByte(' ')
			r += 'a' - 'A'
		}
		b.WriteRune(r)
	}
	if b.Len() == 0 {
		return "Activity"
	}
	return b.String()
}

type chip struct {
	Kind, Label           string
	Done, Planned, Missed bool
}

type dayView struct {
	Label, URL      string
	IsToday, IsPast bool
	Acts            []actView
	Chips           []chip
}

type weekData struct {
	Title, PrevURL, NextURL string
	IsCurrent               bool
	Totals                  []string
	Days                    []dayView
}

// handleWeek shows one week, Sunday to Saturday. A day opens its day page.
func (a *App) handleWeek(w http.ResponseWriter, r *http.Request) {
	u := uid(r)
	today := a.today()
	first := a.firstDay(u)
	start := weekStart(today, first)
	if s := r.FormValue("start"); s != "" {
		if d, err := time.ParseInLocation(dateFmt, s, a.loc); err == nil {
			start = weekStart(d, first)
		}
	}
	end := start.AddDate(0, 0, 6)
	a.iv.EnsureWeek(r.Context(), u, start, today)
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
	data := weekData{
		PrevURL:   "/week?start=" + start.AddDate(0, 0, -7).Format(dateFmt),
		NextURL:   "/week?start=" + start.AddDate(0, 0, 7).Format(dateFmt),
		IsCurrent: start.Equal(weekStart(today, first)),
	}
	if start.Month() != end.Month() {
		data.Title = start.Format("2 Jan") + " – " + end.Format("2 Jan")
	} else {
		data.Title = start.Format("2") + "–" + end.Format("2 Jan")
	}

	doneKind := map[string]int{}
	typeSec := map[string]int{}
	var types []string
	load := 0
	var ref *Routine
	for i := 0; i < 7; i++ {
		d := start.AddDate(0, 0, i)
		ds := d.Format(dateFmt)
		wd := int(d.Weekday())
		dv := dayView{Label: d.Format("Mon 2"), URL: dayURL(ds), IsToday: d.Equal(today), IsPast: d.Before(today)}
		for _, ac := range shownActs(acts[ds]) {
			if !ac.Planned {
				t := humanType(ac.Type)
				if _, ok := typeSec[t]; !ok {
					types = append(types, t)
				}
				typeSec[t] += ac.MovingS
				load += ac.Load
			}
		}
		dv.Acts = actViews(acts[ds])
		rt, err := a.routineOn(u, ds)
		if err != nil {
			a.fail(w, err)
			return
		}
		if rt != nil {
			ref = rt
		}
		doneToday := map[string]bool{}
		for _, wk := range logged[ds] {
			doneToday[sessionKey(wk.Kind, wk.SessionName)] = true
			doneKind[wk.Kind]++
		}
		shown := map[string]bool{}
		if rt != nil {
			for _, s := range rt.Sessions {
				key := sessionKey(s.Kind, s.Name)
				planned := s.PlannedOn(wd)
				if !doneToday[key] && !planned {
					continue
				}
				dv.Chips = append(dv.Chips, chip{Kind: s.Kind, Label: s.Name, Done: doneToday[key], Planned: planned,
					Missed: planned && !doneToday[key] && dv.IsPast})
				shown[key] = true
			}
		}
		for _, wk := range logged[ds] { // extras and sessions no longer in the routine
			if key := sessionKey(wk.Kind, wk.SessionName); !shown[key] {
				shown[key] = true
				dv.Chips = append(dv.Chips, chip{Kind: wk.Kind, Label: wk.SessionName, Done: true})
			}
		}
		data.Days = append(data.Days, dv)
	}
	var parts []string
	for _, t := range types {
		parts = append(parts, t+" "+hms(typeSec[t]))
	}
	if load > 0 {
		parts = append(parts, fmt.Sprintf("load %d", load))
	}
	if len(parts) > 0 {
		data.Totals = append(data.Totals, strings.Join(parts, " · "))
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
		data.Totals = append(data.Totals, strings.Join(parts, " · "))
	}
	a.render(w, r, "week", page{Title: "Week", Tab: "week", Data: data})
}
