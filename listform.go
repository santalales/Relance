package main

import (
	"database/sql"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// --- A tap-when-done workout with that day's changes ---
//
// A tap marks the workout done as planned (no workout_items rows). The
// change page (long press or right-click on the done button, or "Change"
// in the opened card) saves the exercises and amounts actually done that
// day. The routine never changes from here.

func listURL(sessionID int64, date string) string {
	return fmt.Sprintf("/list/%d?date=%s", sessionID, date)
}

const maxDose = 60

func planLines(list []SessionExercise) []exLine {
	var out []exLine
	for _, se := range list {
		out = append(out, exLine{Name: se.Exercise.Name, Sets: se.Dose})
	}
	return out
}

// workoutItems is the list saved for a workout; nil when it was done as planned.
func workoutItems(db *sql.DB, workoutID int64) ([]exLine, error) {
	rows, err := db.Query(`SELECT e.name, wi.dose FROM workout_items wi JOIN exercises e ON e.id = wi.exercise_id
		WHERE wi.workout_id = ? ORDER BY wi.position, wi.id`, workoutID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []exLine
	for rows.Next() {
		var l exLine
		if err := rows.Scan(&l.Name, &l.Sets); err != nil {
			return nil, err
		}
		out = append(out, l)
	}
	return out, rows.Err()
}

type listItem struct {
	ID         int64
	Name, Dose string
}

type listData struct {
	SessionID         int64
	Label, Date, Back string
	DateLabel         string
	Existing          bool
	Items             []listItem
	Add               []Exercise
}

func (a *App) listSession(w http.ResponseWriter, r *http.Request) (*Session, string, bool) {
	id, ok := pathID(r)
	if !ok {
		http.NotFound(w, r)
		return nil, "", false
	}
	s, err := sessionByID(a.db, uid(r), id)
	if err != nil || s.LogsSets() {
		http.NotFound(w, r)
		return nil, "", false
	}
	date := a.dateParam(r)
	if d, _ := time.ParseInLocation(dateFmt, date, a.loc); d.After(a.today()) {
		http.Error(w, "That day hasn't come yet.", http.StatusBadRequest)
		return nil, "", false
	}
	return s, date, true
}

func (a *App) listPage(w http.ResponseWriter, r *http.Request, s *Session, date string, items []listItem) {
	lib, err := libraryExercises(a.db, uid(r), s.Kind)
	if err != nil {
		a.fail(w, err)
		return
	}
	wk, _, err := workoutOn(a.db, uid(r), date, s.ID)
	if err != nil {
		a.fail(w, err)
		return
	}
	d, _ := time.ParseInLocation(dateFmt, date, a.loc)
	data := listData{SessionID: s.ID, Label: s.Name, Date: date, Back: dayURL(date), DateLabel: d.Format("Monday 2 Jan"),
		Existing: wk != nil, Items: items}
	in := map[int64]bool{}
	for _, it := range items {
		in[it.ID] = true
	}
	for _, e := range lib {
		if !in[e.ID] {
			data.Add = append(data.Add, e)
		}
	}
	a.render(w, r, "list", page{Title: s.Name, Tab: "today", Data: data})
}

func (a *App) handleListForm(w http.ResponseWriter, r *http.Request) {
	s, date, ok := a.listSession(w, r)
	if !ok {
		return
	}
	var items []listItem
	wk, _, err := workoutOn(a.db, uid(r), date, s.ID)
	if err != nil {
		a.fail(w, err)
		return
	}
	if wk != nil {
		rows, err := a.db.Query(`SELECT e.id, e.name, wi.dose FROM workout_items wi JOIN exercises e ON e.id = wi.exercise_id
			WHERE wi.workout_id = ? ORDER BY wi.position, wi.id`, wk.ID)
		if err != nil {
			a.fail(w, err)
			return
		}
		for rows.Next() {
			var it listItem
			if err := rows.Scan(&it.ID, &it.Name, &it.Dose); err != nil {
				rows.Close()
				a.fail(w, err)
				return
			}
			items = append(items, it)
		}
		rows.Close()
	}
	if items == nil { // not done yet, or done as planned
		for _, se := range s.Exercises {
			items = append(items, listItem{ID: se.Exercise.ID, Name: se.Exercise.Name, Dose: se.Dose})
		}
	}
	a.listPage(w, r, s, date, items)
}

func (a *App) handleListSave(w http.ResponseWriter, r *http.Request) {
	s, date, ok := a.listSession(w, r)
	if !ok {
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	u := uid(r)
	if r.FormValue("undo") == "1" {
		if _, err := a.db.Exec(`DELETE FROM workouts WHERE user_id=? AND date=? AND session_id=?`, u, date, s.ID); err != nil {
			a.fail(w, err)
			return
		}
		http.Redirect(w, r, dayURL(date), http.StatusSeeOther)
		return
	}
	var items []listItem
	seen := map[int64]bool{}
	for _, v := range r.Form["ex"] {
		id, err := strconv.ParseInt(v, 10, 64)
		if err != nil || seen[id] {
			continue
		}
		e, ok := a.exerciseFor(u, id)
		if !ok || e.Kind != s.Kind {
			continue
		}
		seen[id] = true
		dose := strings.TrimSpace(r.FormValue(fmt.Sprintf("d_%d", id)))
		if len(dose) > maxDose {
			dose = dose[:maxDose]
		}
		items = append(items, listItem{ID: id, Name: e.Name, Dose: dose})
	}
	if op := r.FormValue("op"); op != "" {
		verb, arg, _ := strings.Cut(op, ":")
		switch verb {
		case "drop":
			id, _ := strconv.ParseInt(arg, 10, 64)
			for i := range items {
				if items[i].ID == id {
					items = append(items[:i], items[i+1:]...)
					break
				}
			}
		case "add":
			id, _ := strconv.ParseInt(r.FormValue("add"), 10, 64)
			if e, ok := a.exerciseFor(u, id); ok && !seen[id] && e.Kind == s.Kind {
				items = append(items, listItem{ID: id, Name: e.Name})
			}
		}
		a.listPage(w, r, s, date, items)
		return
	}
	if err := saveList(a.db, u, date, s.ID, items); err != nil {
		a.fail(w, err)
		return
	}
	http.Redirect(w, r, dayURL(date), http.StatusSeeOther)
}

// saveList marks the session done on date with exactly these exercises.
// The caller has checked the session and exercises are the user's.
func saveList(db *sql.DB, uid int64, date string, sessionID int64, items []listItem) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`INSERT INTO workouts (user_id, date, session_id) VALUES (?,?,?) ON CONFLICT(date, session_id) DO NOTHING`, uid, date, sessionID); err != nil {
		return err
	}
	var wid int64
	if err := tx.QueryRow(`SELECT id FROM workouts WHERE user_id=? AND date=? AND session_id=?`, uid, date, sessionID).Scan(&wid); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM workout_items WHERE workout_id=?`, wid); err != nil {
		return err
	}
	for i, it := range items {
		if _, err := tx.Exec(`INSERT INTO workout_items (workout_id, exercise_id, position, dose) VALUES (?,?,?,?)`, wid, it.ID, i+1, it.Dose); err != nil {
			return err
		}
	}
	return tx.Commit()
}
