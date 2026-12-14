package main

import (
	"database/sql"
	"fmt"
	"net/http"
	"time"
)

// --- One day: what was done, and what is planned (Today is this page for today) ---

type tickButton struct {
	SessionID     int64
	Label, Date   string
	Done, Planned bool
	CanTick       bool
	Count, Target int
	Items         []exLine // that day's list if it was changed, else the plan
	ChangeURL     string
	Changed       bool // done with changes to the plan
}

type exLine struct {
	Name, Sets string
}

// setsCard is a session logged with sets: done that day, or due.
type setsCard struct {
	SessionID          int64
	Label, Status, URL string
	Done, Warn         bool
	Lines              []exLine
}

type dayData struct {
	Date, Title, Sub string
	PrevURL, NextURL string
	IsToday, CanLog  bool
	IsPast           bool
	NoRoutine        bool
	HasTodo, HasDone bool // anything left, anything done (to split the page)
	Ticks            []tickButton
	Cards            []setsCard
	Acts             []actView
}

func (a *App) dayTitle(d, today time.Time) string {
	switch int(d.Sub(today).Hours() / 24) {
	case 0:
		return "Today"
	case -1:
		return "Yesterday"
	case 1:
		return "Tomorrow"
	}
	return d.Format("Monday 2 Jan")
}

// routineOn loads the user's routine in force on a date (nil if none).
func (a *App) routineOn(u int64, date string) (*Routine, error) {
	id, err := routineIDOn(a.db, u, date)
	if err != nil || id == 0 {
		return nil, err
	}
	return loadRoutine(a.db, u, `id=?`, id)
}

func (a *App) handleDay(w http.ResponseWriter, r *http.Request) {
	u := uid(r)
	today := a.today()
	d := today
	if v := r.FormValue("date"); v != "" {
		if p, err := time.ParseInLocation(dateFmt, v, a.loc); err == nil {
			d = p
		}
	}
	ds := d.Format(dateFmt)
	data := dayData{
		Date: ds, Title: a.dayTitle(d, today), IsToday: d.Equal(today), IsPast: d.Before(today), CanLog: true,
		PrevURL: dayURL(d.AddDate(0, 0, -1).Format(dateFmt)), NextURL: dayURL(d.AddDate(0, 0, 1).Format(dateFmt)),
	}
	if data.Title != d.Format("Monday 2 Jan") {
		data.Sub = d.Format("Monday 2 January")
	}
	rt, err := a.routineOn(u, ds)
	if err != nil {
		a.fail(w, err)
		return
	}
	act, err := activeRoutine(a.db, u)
	if err != nil {
		a.fail(w, err)
		return
	}
	data.NoRoutine = rt == nil && act == nil

	logged, err := workoutsBetween(a.db, u, ds, ds)
	if err != nil {
		a.fail(w, err)
		return
	}
	doneByKey := map[string]Workout{}
	for _, wk := range logged[ds] {
		doneByKey[sessionKey(wk.Kind, wk.SessionName)] = wk
	}
	counts, err := a.weekCounts(u, d)
	if err != nil {
		a.fail(w, err)
		return
	}
	shown := map[string]bool{}
	var due []Session
	if rt != nil {
		if due, err = dueSets(a.db, u, rt, d, today, a.firstDay(u)); err != nil {
			a.fail(w, err)
			return
		}
		for _, s := range rt.Sessions {
			if s.LogsSets() {
				continue
			}
			key := sessionKey(s.Kind, s.Name)
			wk, done := doneByKey[key]
			sid := s.ID
			if done {
				sid = wk.SessionID
			}
			items, changedList := planLines(s.Exercises), false
			if done {
				if changed, err := workoutItems(a.db, wk.ID); err != nil {
					a.fail(w, err)
					return
				} else if changed != nil {
					items, changedList = changed, true
				}
			}
			data.Ticks = append(data.Ticks, tickButton{SessionID: sid, Label: s.Name, Date: ds, Done: done, CanTick: data.CanLog,
				Planned: s.PlannedOn(int(d.Weekday())), Count: counts[key], Target: s.Target(), Items: items, ChangeURL: listURL(sid, ds), Changed: changedList})
			shown[key] = true
		}
	}
	// Workouts logged that day: planned ones, extras and ones from an older routine.
	for _, wk := range logged[ds] {
		key := sessionKey(wk.Kind, wk.SessionName)
		if shown[key] {
			continue
		}
		shown[key] = true
		if wk.Mode == "tick" {
			items, err := workoutItems(a.db, wk.ID)
			if err != nil {
				a.fail(w, err)
				return
			}
			changedList := items != nil
			if items == nil { // done as planned: that session's own list
				if ss, err := sessionByID(a.db, u, wk.SessionID); err == nil {
					items = planLines(ss.Exercises)
				}
			}
			data.Ticks = append(data.Ticks, tickButton{SessionID: wk.SessionID, Label: wk.SessionName, Date: ds, Done: true, CanTick: data.CanLog,
				Count: counts[key], Items: items, ChangeURL: listURL(wk.SessionID, ds), Changed: changedList})
			continue
		}
		lines, err := workoutLines(a.db, wk.ID)
		if err != nil {
			a.fail(w, err)
			return
		}
		data.Cards = append(data.Cards, setsCard{SessionID: wk.SessionID, Label: wk.SessionName, Status: "Done", Done: true, Lines: lines,
			URL: fmt.Sprintf("/log/%d?date=%s", wk.SessionID, ds)})
	}
	for _, s := range due {
		key := sessionKey(s.Kind, s.Name)
		if shown[key] {
			continue
		}
		shown[key] = true
		c := setsCard{SessionID: s.ID, Label: s.Name, Status: "This week"}
		switch {
		case s.PlannedOn(int(d.Weekday())) && d.Before(today):
			c.Status, c.Warn = "Not logged", true
		case s.PlannedOn(int(d.Weekday())):
			c.Status = "Planned"
		case s.Schedule == "days":
			c.Status, c.Warn = "Missed earlier this week", true
		}
		if data.CanLog {
			c.URL = fmt.Sprintf("/log/%d?date=%s", s.ID, ds)
		}
		for _, se := range s.Exercises {
			last, _, err := lastSets(a.db, u, se.Exercise.ID, ds)
			if err != nil {
				a.fail(w, err)
				return
			}
			c.Lines = append(c.Lines, exLine{Name: se.Exercise.Name, Sets: setsText(last)})
		}
		data.Cards = append(data.Cards, c)
	}
	acts, err := activitiesBetween(a.db, u, ds, ds)
	if err != nil {
		a.fail(w, err)
		return
	}
	data.Acts = actViews(acts[ds])
	for _, c := range data.Cards {
		data.HasDone = data.HasDone || c.Done
		data.HasTodo = data.HasTodo || !c.Done
	}
	for _, t := range data.Ticks {
		data.HasDone = data.HasDone || t.Done
		data.HasTodo = data.HasTodo || !t.Done
	}
	for _, ac := range data.Acts {
		data.HasDone = data.HasDone || !ac.Planned
		data.HasTodo = data.HasTodo || ac.Planned
	}
	a.render(w, r, "today", page{Title: data.Title, Tab: "today", Data: data})
}

// dueSets lists the sessions logged with sets that are due on day d: those
// planned that day. For today it adds a day-planned session missed earlier
// this week, or else the "N times a week" session done least so far. Nothing
// from later days is shown. Workouts count by session name, so a routine
// change mid-week keeps the count.
func dueSets(db *sql.DB, uid int64, r *Routine, d, today time.Time, first int) ([]Session, error) {
	var list []Session
	for _, s := range r.Sessions {
		if s.LogsSets() {
			list = append(list, s)
		}
	}
	if len(list) == 0 {
		return nil, nil
	}
	ws := weekStart(d, first)
	logged, err := workoutsBetween(db, uid, ws.Format(dateFmt), ws.AddDate(0, 0, 6).Format(dateFmt))
	if err != nil {
		return nil, err
	}
	doneIn := func(s Session) int {
		n := 0
		for _, day := range logged {
			for _, wk := range day {
				if sessionKey(wk.Kind, wk.SessionName) == sessionKey(s.Kind, s.Name) {
					n++
				}
			}
		}
		return n
	}
	plannedUpTo := func(s Session) int {
		n := 0
		for _, day := range s.Days {
			if dayPos(day, first) <= dayPos(int(d.Weekday()), first) {
				n++
			}
		}
		return n
	}
	var out []Session
	for _, s := range list {
		if s.PlannedOn(int(d.Weekday())) {
			out = append(out, s)
		}
	}
	if !d.Equal(today) {
		return out, nil
	}
	for _, s := range list {
		if s.Schedule == "days" && !s.PlannedOn(int(d.Weekday())) && doneIn(s) < plannedUpTo(s) {
			return append(out, s), nil
		}
	}
	if len(out) > 0 {
		return out, nil
	}
	var pick *Session
	for k := range list {
		s := &list[k]
		if s.Schedule != "days" && doneIn(*s) < s.PerWeek && (pick == nil || doneIn(*s) < doneIn(*pick)) {
			pick = s
		}
	}
	if pick != nil {
		out = append(out, *pick)
	}
	return out, nil
}

// workoutLines summarises a logged workout, one line per exercise.
func workoutLines(db *sql.DB, workoutID int64) ([]exLine, error) {
	rows, err := db.Query(`SELECT e.id, e.name, s.set_no, s.weight_kg, s.reps FROM sets s JOIN exercises e ON e.id = s.exercise_id
		WHERE s.workout_id = ? ORDER BY s.id`, workoutID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var order []int64
	names := map[int64]string{}
	sets := map[int64][]SetRec{}
	for rows.Next() {
		var id int64
		var name string
		var s SetRec
		if err := rows.Scan(&id, &name, &s.No, &s.Kg, &s.Reps); err != nil {
			return nil, err
		}
		if _, ok := names[id]; !ok {
			order = append(order, id)
			names[id] = name
		}
		sets[id] = append(sets[id], s)
	}
	var out []exLine
	for _, id := range order {
		out = append(out, exLine{Name: names[id], Sets: setsText(sets[id])})
	}
	return out, rows.Err()
}
