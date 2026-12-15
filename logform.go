package main

import (
	"database/sql"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// --- Log a workout set by set ---
//
// The form starts from the workout's planned exercises and last time's
// sets. Exercises can be added or removed, and sets added or deleted, for this
// workout only: the routine doesn't change. Those edits post the form back
// with op set, and it is shown again with what was typed so far.

const maxSets = 12

type logSet struct {
	No       int
	Kg, Reps string
}

type logEx struct {
	ID         int64
	Name, Last string
	Sets       []logSet
}

type addGroup struct {
	Label     string
	Exercises []Exercise
}

type logData struct {
	SessionID   int64
	Label, Date string
	Back        string
	RPE         int
	Existing    bool
	Exercises   []logEx
	AddGroups   []addGroup // exercises that can be added
	RPEs        []int
}

func (a *App) dateParam(r *http.Request) string {
	if d := r.FormValue("date"); d != "" {
		if _, err := time.ParseInLocation(dateFmt, d, a.loc); err == nil {
			return d
		}
	}
	return a.today().Format(dateFmt)
}

func dayURL(date string) string { return "/?date=" + date }

func (a *App) sessionParam(w http.ResponseWriter, r *http.Request) (*Session, bool) {
	id, ok := pathID(r)
	if !ok {
		http.NotFound(w, r)
		return nil, false
	}
	s, err := sessionByID(a.db, uid(r), id)
	if err == sql.ErrNoRows || (err == nil && !s.LogsSets()) {
		http.NotFound(w, r)
		return nil, false
	}
	if err != nil {
		a.fail(w, err)
		return nil, false
	}
	return s, true
}

// exerciseFor returns an exercise the user can see, or false.
func (a *App) exerciseFor(u, id int64) (Exercise, bool) {
	e, err := scanExercise(a.db.QueryRow(`SELECT `+exerciseCols+` FROM exercises e WHERE e.id=? AND `+visibleTo, id, u))
	return e, err == nil
}

// lastText describes the sets last done before date.
func (a *App) lastText(u, exID int64, date string) ([]SetRec, string, error) {
	last, lastDate, err := lastSets(a.db, u, exID, date)
	if err != nil || len(last) == 0 {
		return last, "First time", err
	}
	d, _ := time.ParseInLocation(dateFmt, lastDate, a.loc)
	return last, setsText(last) + " · " + d.Format("2 Jan"), nil
}

// newLogEx is an exercise as the form first shows it: rows from what was
// logged that day if anything, else last time's sets.
func (a *App) newLogEx(u int64, e Exercise, planned int, date string, logged []SetRec) (logEx, error) {
	last, text, err := a.lastText(u, e.ID, date)
	if err != nil {
		return logEx{}, err
	}
	le := logEx{ID: e.ID, Name: e.Name, Last: text}
	for _, st := range logged {
		le.Sets = append(le.Sets, logSet{No: len(le.Sets) + 1, Kg: kg(st.Kg), Reps: strconv.Itoa(st.Reps)})
	}
	if logged != nil {
		return le, nil
	}
	n := min(max(planned, len(last), 1), maxSets)
	for i := 0; i < n; i++ {
		st := logSet{No: i + 1}
		if len(last) > 0 {
			p := last[min(i, len(last)-1)]
			if p.Kg > 0 {
				st.Kg = kg(p.Kg)
			}
			st.Reps = strconv.Itoa(p.Reps)
		}
		le.Sets = append(le.Sets, st)
	}
	return le, nil
}

func (a *App) logPage(w http.ResponseWriter, r *http.Request, s *Session, d logData) {
	lib, err := libraryExercises(a.db, uid(r), s.Kind)
	if err != nil {
		a.fail(w, err)
		return
	}
	in := map[int64]bool{}
	for _, e := range d.Exercises {
		in[e.ID] = true
	}
	byGroup := map[string][]Exercise{}
	for _, e := range lib {
		if !in[e.ID] {
			byGroup[e.Muscle] = append(byGroup[e.Muscle], e)
		}
	}
	if s.IsGym() {
		for _, m := range muscles {
			if len(byGroup[m]) > 0 {
				d.AddGroups = append(d.AddGroups, addGroup{Label: m, Exercises: byGroup[m]})
			}
		}
	} else if len(byGroup[""]) > 0 {
		d.AddGroups = []addGroup{{Label: kindLabel(s.Kind), Exercises: byGroup[""]}}
	}
	d.SessionID, d.Label, d.Back, d.RPEs = s.ID, s.Name, dayURL(d.Date), []int{1, 2, 3, 4, 5, 6, 7, 8, 9, 10}
	a.render(w, r, "log", page{Title: s.Name, Tab: "today", Data: d})
}

func (a *App) handleLogForm(w http.ResponseWriter, r *http.Request) {
	s, ok := a.sessionParam(w, r)
	if !ok {
		return
	}
	u := uid(r)
	date := a.dateParam(r)
	wk, logged, err := workoutOn(a.db, u, date, s.ID)
	if err != nil {
		a.fail(w, err)
		return
	}
	d := logData{Date: date, Existing: wk != nil}
	if wk != nil {
		d.RPE = wk.RPE
	}
	seen := map[int64]bool{}
	for _, se := range s.Exercises {
		var done []SetRec
		if wk != nil {
			if done = logged[se.Exercise.ID]; done == nil {
				continue // left out that day
			}
		}
		le, err := a.newLogEx(u, se.Exercise, se.Sets, date, done)
		if err != nil {
			a.fail(w, err)
			return
		}
		d.Exercises = append(d.Exercises, le)
		seen[se.Exercise.ID] = true
	}
	if wk != nil { // exercises added that day
		lines, err := a.db.Query(`SELECT exercise_id FROM sets WHERE workout_id=? GROUP BY exercise_id ORDER BY min(id)`, wk.ID)
		if err != nil {
			a.fail(w, err)
			return
		}
		var extra []int64
		for lines.Next() {
			var id int64
			if lines.Scan(&id) == nil && !seen[id] {
				extra = append(extra, id)
			}
		}
		lines.Close()
		for _, id := range extra {
			e, ok := a.exerciseFor(u, id)
			if !ok {
				continue
			}
			le, err := a.newLogEx(u, e, 0, date, logged[id])
			if err != nil {
				a.fail(w, err)
				return
			}
			d.Exercises = append(d.Exercises, le)
		}
	}
	a.logPage(w, r, s, d)
}

// postedExercises reads the form back: the exercises in order (ex), each
// with its rows (n_ID) and what was typed in them.
func (a *App) postedExercises(r *http.Request) []logEx {
	u := uid(r)
	var out []logEx
	seen := map[int64]bool{}
	for _, v := range r.Form["ex"] {
		id, err := strconv.ParseInt(v, 10, 64)
		if err != nil || seen[id] {
			continue
		}
		e, ok := a.exerciseFor(u, id)
		if !ok {
			continue
		}
		seen[id] = true
		n := formInt(r, fmt.Sprintf("n_%d", id), 1, maxSets, 1)
		le := logEx{ID: id, Name: e.Name}
		for i := 1; i <= n; i++ {
			le.Sets = append(le.Sets, logSet{No: i,
				Kg:   strings.TrimSpace(r.FormValue(fmt.Sprintf("w_%d_%d", id, i))),
				Reps: strings.TrimSpace(r.FormValue(fmt.Sprintf("r_%d_%d", id, i)))})
		}
		out = append(out, le)
	}
	return out
}

func (a *App) handleLogSave(w http.ResponseWriter, r *http.Request) {
	s, ok := a.sessionParam(w, r)
	if !ok {
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	u := uid(r)
	date := a.dateParam(r)
	if r.FormValue("delete") == "1" {
		if err := saveWorkout(a.db, u, date, s.ID, 0, nil); err != nil {
			a.fail(w, err)
			return
		}
		http.Redirect(w, r, dayURL(date), http.StatusSeeOther)
		return
	}
	exs := a.postedExercises(r)
	rpe, _ := strconv.Atoi(r.FormValue("rpe"))

	// Changing the form: show it again with what was typed.
	if op := r.FormValue("op"); op != "" {
		verb, arg, _ := strings.Cut(op, ":")
		idText, _, _ := strings.Cut(arg, ":")
		id, _ := strconv.ParseInt(idText, 10, 64)
		if verb == "add" {
			id, _ = strconv.ParseInt(r.FormValue("add"), 10, 64)
		}
		switch verb {
		case "drop":
			for i := range exs {
				if exs[i].ID == id {
					exs = append(exs[:i], exs[i+1:]...)
					break
				}
			}
		case "set":
			for i := range exs {
				if exs[i].ID == id && len(exs[i].Sets) < maxSets {
					prev := exs[i].Sets[len(exs[i].Sets)-1]
					exs[i].Sets = append(exs[i].Sets, logSet{No: len(exs[i].Sets) + 1, Kg: prev.Kg, Reps: prev.Reps})
				}
			}
		case "unset": // "unset:ID:N" deletes set N (the page does it in place when it can)
			n := 0
			if _, rest, ok := strings.Cut(arg, ":"); ok {
				n, _ = strconv.Atoi(rest)
			}
			for i := range exs {
				if exs[i].ID != id || len(exs[i].Sets) < 2 {
					continue
				}
				if n < 1 || n > len(exs[i].Sets) {
					n = len(exs[i].Sets)
				}
				exs[i].Sets = append(exs[i].Sets[:n-1], exs[i].Sets[n:]...)
				for j := range exs[i].Sets {
					exs[i].Sets[j].No = j + 1
				}
			}
		case "add":
			dup := false
			for _, e := range exs {
				dup = dup || e.ID == id
			}
			if e, ok := a.exerciseFor(u, id); ok && !dup && e.Kind == s.Kind {
				le, err := a.newLogEx(u, e, 3, date, nil)
				if err != nil {
					a.fail(w, err)
					return
				}
				exs = append(exs, le)
			}
		}
		for i := range exs {
			if exs[i].Last == "" {
				_, text, err := a.lastText(u, exs[i].ID, date)
				if err != nil {
					a.fail(w, err)
					return
				}
				exs[i].Last = text
			}
		}
		wk, _, err := workoutOn(a.db, u, date, s.ID)
		if err != nil {
			a.fail(w, err)
			return
		}
		a.logPage(w, r, s, logData{Date: date, RPE: rpe, Existing: wk != nil, Exercises: exs})
		return
	}

	sets := map[int64][]SetRec{}
	for _, e := range exs {
		for _, st := range e.Sets {
			reps, err := strconv.Atoi(st.Reps)
			if err != nil || reps <= 0 {
				continue
			}
			wv, _ := strconv.ParseFloat(strings.Replace(st.Kg, ",", ".", 1), 64) // empty = bodyweight
			sets[e.ID] = append(sets[e.ID], SetRec{No: len(sets[e.ID]) + 1, Kg: wv, Reps: reps})
		}
	}
	if err := saveWorkout(a.db, u, date, s.ID, rpe, sets); err != nil {
		a.fail(w, err)
		return
	}
	http.Redirect(w, r, dayURL(date), http.StatusSeeOther)
}
