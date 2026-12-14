package main

import (
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// --- Workouts done outside the plan ---

type extraData struct {
	Date, DateLabel string
	Kinds           []struct{ Key, Label, Single string }
	NoRoutine       bool
	Routine         []routineChoice
}

// routineChoice is a workout of the routine that can be logged that day.
type routineChoice struct {
	Label, Kind string
	SessionID   int64
}

func (a *App) handleExtraForm(w http.ResponseWriter, r *http.Request) {
	date := a.dateParam(r)
	d, _ := time.ParseInLocation(dateFmt, date, a.loc)
	rid, err := a.extraRoutine(uid(r), date)
	if err != nil {
		a.fail(w, err)
		return
	}
	data := extraData{Date: date, DateLabel: d.Format("Monday 2 Jan"), Kinds: kinds, NoRoutine: rid == 0}
	if rid != 0 {
		rt, err := loadRoutine(a.db, uid(r), `id=?`, rid)
		if err != nil {
			a.fail(w, err)
			return
		}
		logged, err := workoutsBetween(a.db, uid(r), date, date)
		if err != nil {
			a.fail(w, err)
			return
		}
		done := map[string]bool{}
		for _, wk := range logged[date] {
			done[sessionKey(wk.Kind, wk.SessionName)] = true
		}
		for _, s := range rt.Sessions {
			if done[sessionKey(s.Kind, s.Name)] {
				continue
			}
			data.Routine = append(data.Routine, routineChoice{Label: s.Name, Kind: kindLabel(s.Kind), SessionID: s.ID})
		}
	}
	a.render(w, r, "extra", page{Title: "Log a workout", Tab: "today", Data: data})
}

// extraRoutine is the routine an extra workout on date is filed under: the
// one in force that day, else the active one.
func (a *App) extraRoutine(u int64, date string) (int64, error) {
	id, err := routineIDOn(a.db, u, date)
	if err != nil || id != 0 {
		return id, err
	}
	_ = a.db.QueryRow(`SELECT id FROM routines WHERE user_id=? AND status='active'`, u).Scan(&id)
	return id, nil
}

func (a *App) handleExtraCreate(w http.ResponseWriter, r *http.Request) {
	u := uid(r)
	date := a.dateParam(r)
	d, _ := time.ParseInLocation(dateFmt, date, a.loc)
	kind, mode := r.FormValue("kind"), r.FormValue("mode")
	if !validKind(kind) || !validMode(mode) || d.After(a.today()) {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	rid, err := a.extraRoutine(u, date)
	if err != nil {
		a.fail(w, err)
		return
	}
	if rid == 0 {
		http.Redirect(w, r, "/routine", http.StatusSeeOther)
		return
	}
	name := strings.TrimSpace(r.FormValue("name"))
	if name == "" {
		name = kindLabel(kind)
	}
	if len(name) > 60 {
		name = name[:60]
	}
	res, err := a.db.Exec(`INSERT INTO sessions (routine_id, kind, name, position, schedule, per_week, mode, extra)
		VALUES (?, ?, ?, (SELECT coalesce(max(position),0)+1 FROM sessions WHERE routine_id=?), 'week', 0, ?, 1)`, rid, kind, name, rid, mode)
	if err != nil {
		a.fail(w, err)
		return
	}
	sid, _ := res.LastInsertId()
	if mode == "tick" {
		if _, err := toggleDone(a.db, u, date, sid); err != nil {
			a.fail(w, err)
			return
		}
		http.Redirect(w, r, dayURL(date), http.StatusSeeOther)
		return
	}
	http.Redirect(w, r, fmt.Sprintf("/extra/%d/add?date=%s", sid, date), http.StatusSeeOther)
}

// handleExtraRoutine logs a workout of the routine picked from the list:
// one logged with sets opens its form, a tap-when-done one is marked done.
func (a *App) handleExtraRoutine(w http.ResponseWriter, r *http.Request) {
	date := a.dateParam(r)
	d, _ := time.ParseInLocation(dateFmt, date, a.loc)
	id, err := strconv.ParseInt(r.FormValue("session"), 10, 64)
	if err != nil || d.After(a.today()) {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	s, err := sessionByID(a.db, uid(r), id)
	if err != nil {
		http.Error(w, "unknown workout", http.StatusBadRequest)
		return
	}
	if s.LogsSets() {
		http.Redirect(w, r, fmt.Sprintf("/log/%d?date=%s", s.ID, date), http.StatusSeeOther)
		return
	}
	wk, _, err := workoutOn(a.db, uid(r), date, s.ID)
	if err != nil {
		a.fail(w, err)
		return
	}
	if wk == nil {
		if _, err := toggleDone(a.db, uid(r), date, s.ID); err != nil {
			a.fail(w, err)
			return
		}
	}
	http.Redirect(w, r, dayURL(date), http.StatusSeeOther)
}

// extraSession wraps handlers for one of the user's extra sessions.
func (a *App) extraSession(fn func(w http.ResponseWriter, r *http.Request, s *Session) error) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
		if err != nil {
			http.NotFound(w, r)
			return
		}
		s, err := sessionByID(a.db, uid(r), id)
		if err != nil || !s.Extra {
			http.NotFound(w, r)
			return
		}
		if err := fn(w, r, s); err != nil {
			a.fail(w, err)
		}
	}
}

func (a *App) extraRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /extra", a.handleExtraForm)
	mux.HandleFunc("POST /extra", a.handleExtraCreate)
	mux.HandleFunc("POST /extra/routine", a.handleExtraRoutine)
	logURL := func(s *Session, date string) string { return fmt.Sprintf("/log/%d?date=%s", s.ID, date) }
	mux.HandleFunc("GET /extra/{id}/add", a.extraSession(func(w http.ResponseWriter, r *http.Request, s *Session) error {
		d, err := a.pickFor(uid(r), s)
		if err != nil {
			return err
		}
		date := a.dateParam(r)
		base := fmt.Sprintf("/extra/%d", s.ID)
		d.Back, d.Action, d.NewAction = logURL(s, date), base+"/add?date="+date, base+"/new-exercise?date="+date
		if len(s.Exercises) == 0 {
			d.Back = dayURL(date)
		}
		a.render(w, r, "pick", page{Title: "Add exercises", Tab: "today", Data: d})
		return nil
	}))
	mux.HandleFunc("POST /extra/{id}/add", a.extraSession(func(w http.ResponseWriter, r *http.Request, s *Session) error {
		_ = r.ParseForm()
		for _, v := range r.Form["ex"] {
			if exID, err := strconv.ParseInt(v, 10, 64); err == nil {
				if err := a.addToSession(uid(r), s.ID, exID); err != nil {
					return err
				}
			}
		}
		http.Redirect(w, r, logURL(s, a.dateParam(r)), http.StatusSeeOther)
		return nil
	}))
	mux.HandleFunc("POST /extra/{id}/new-exercise", a.extraSession(func(w http.ResponseWriter, r *http.Request, s *Session) error {
		exID, err := a.newGymExercise(uid(r), r)
		if err != nil {
			return err
		}
		if exID != 0 {
			if err := a.addToSession(uid(r), s.ID, exID); err != nil {
				return err
			}
		}
		http.Redirect(w, r, fmt.Sprintf("/extra/%d/add?date=%s", s.ID, a.dateParam(r)), http.StatusSeeOther)
		return nil
	}))
}
