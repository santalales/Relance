package main

import (
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// --- routine versions ---

// copyRoutine duplicates a routine (sessions, exercises, recovery plan)
// under a new status and returns the new id.
func copyRoutine(tx *sql.Tx, srcID int64, status string) (int64, error) {
	res, err := tx.Exec(`INSERT INTO routines (name, status) SELECT name, ? FROM routines WHERE id=?`, status, srcID)
	if err != nil {
		return 0, err
	}
	newID, _ := res.LastInsertId()
	rows, err := tx.Query(`SELECT id FROM sessions WHERE routine_id=? ORDER BY position`, srcID)
	if err != nil {
		return 0, err
	}
	var old []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return 0, err
		}
		old = append(old, id)
	}
	rows.Close()
	for _, sid := range old {
		res, err := tx.Exec(`INSERT INTO sessions (routine_id, name, position, per_week, days) SELECT ?, name, position, per_week, days FROM sessions WHERE id=?`, newID, sid)
		if err != nil {
			return 0, err
		}
		nsid, _ := res.LastInsertId()
		if _, err := tx.Exec(`INSERT INTO session_exercises (session_id, exercise_id, position, sets, reps, max_kg)
			SELECT ?, exercise_id, position, sets, reps, max_kg FROM session_exercises WHERE session_id=?`, nsid, sid); err != nil {
			return 0, err
		}
	}
	if _, err := tx.Exec(`INSERT INTO routine_recovery (routine_id, item_id, position, per_week, days)
		SELECT ?, item_id, position, per_week, days FROM routine_recovery WHERE routine_id=?`, newID, srcID); err != nil {
		return 0, err
	}
	return newID, nil
}

// ensureDraft returns the draft, creating it from the active routine
// (or empty) when there is none.
func ensureDraft(db *sql.DB) error {
	var id int64
	if err := db.QueryRow(`SELECT id FROM routines WHERE status='draft'`).Scan(&id); err == nil {
		return nil
	}
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var active int64
	err = tx.QueryRow(`SELECT id FROM routines WHERE status='active'`).Scan(&active)
	switch {
	case err == sql.ErrNoRows:
		if _, err := tx.Exec(`INSERT INTO routines (name, status) VALUES ('My routine', 'draft')`); err != nil {
			return err
		}
	case err != nil:
		return err
	default:
		if _, err := copyRoutine(tx, active, "draft"); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// activateDraft makes the draft the active routine from start (YYYY-MM-DD).
// The old routine is archived and keeps its sessions, so every workout
// logged under it stays as it was. An old routine nothing was logged under
// is simply replaced.
func activateDraft(db *sql.DB, start string) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var draft int64
	if err := tx.QueryRow(`SELECT id FROM routines WHERE status='draft'`).Scan(&draft); err != nil {
		return err
	}
	var active int64
	var activeStart string
	err = tx.QueryRow(`SELECT id, coalesce(started_on,'') FROM routines WHERE status='active'`).Scan(&active, &activeStart)
	if err != nil && err != sql.ErrNoRows {
		return err
	}
	if err == nil {
		var used int
		if err := tx.QueryRow(`SELECT count(*) FROM workouts w JOIN sessions s ON s.id = w.session_id WHERE s.routine_id=?`, active).Scan(&used); err != nil {
			return err
		}
		if used == 0 {
			if _, err := tx.Exec(`DELETE FROM routines WHERE id=?`, active); err != nil {
				return err
			}
		} else {
			end := start
			if activeStart > end {
				end = activeStart
			}
			if _, err := tx.Exec(`UPDATE routines SET status='archived', ended_on=? WHERE id=?`, end, active); err != nil {
				return err
			}
		}
	}
	if _, err := tx.Exec(`UPDATE routines SET status='active', started_on=? WHERE id=?`, start, draft); err != nil {
		return err
	}
	return tx.Commit()
}

// inDraft checks that a row belongs to the draft, so only the draft can be edited.
func inDraft(db *sql.DB, kind string, id int64) bool {
	var q string
	switch kind {
	case "session":
		q = `SELECT 1 FROM sessions s JOIN routines r ON r.id=s.routine_id WHERE s.id=? AND r.status='draft'`
	case "item":
		q = `SELECT 1 FROM session_exercises se JOIN sessions s ON s.id=se.session_id JOIN routines r ON r.id=s.routine_id WHERE se.id=? AND r.status='draft'`
	case "recovery":
		q = `SELECT 1 FROM routine_recovery rr JOIN routines r ON r.id=rr.routine_id WHERE rr.id=? AND r.status='draft'`
	default:
		return false
	}
	var one int
	return db.QueryRow(q, id).Scan(&one) == nil
}

// move swaps a row with its neighbour in the same parent.
func move(db *sql.DB, table, parentCol string, id int64, up bool) error {
	var parent int64
	var pos int
	if err := db.QueryRow(fmt.Sprintf(`SELECT %s, position FROM %s WHERE id=?`, parentCol, table), id).Scan(&parent, &pos); err != nil {
		return err
	}
	cmp, order := ">", "ASC"
	if up {
		cmp, order = "<", "DESC"
	}
	var otherID int64
	var otherPos int
	err := db.QueryRow(fmt.Sprintf(`SELECT id, position FROM %s WHERE %s=? AND position %s ? ORDER BY position %s LIMIT 1`, table, parentCol, cmp, order), parent, pos).Scan(&otherID, &otherPos)
	if err == sql.ErrNoRows {
		return nil
	}
	if err != nil {
		return err
	}
	if _, err := db.Exec(fmt.Sprintf(`UPDATE %s SET position=? WHERE id=?`, table), otherPos, id); err != nil {
		return err
	}
	_, err = db.Exec(fmt.Sprintf(`UPDATE %s SET position=? WHERE id=?`, table), pos, otherID)
	return err
}

// --- handlers ---

type routineView struct {
	Routine *Routine
	Draft   bool // a draft with changes exists
	Past    []pastView
	Weeks   string
}

type pastView struct {
	Name, Span string
}

var dayLetters = []string{"S", "M", "T", "W", "T", "F", "S"}
var dayNames = []string{"Sun", "Mon", "Tue", "Wed", "Thu", "Fri", "Sat"}

func daysText(days []int) string {
	if len(days) == 0 {
		return "any day"
	}
	parts := make([]string, len(days))
	for i, d := range days {
		parts[i] = dayNames[d]
	}
	return strings.Join(parts, ", ")
}

func (a *App) fmtDate(s string) string {
	d, err := time.ParseInLocation(dateFmt, s, a.loc)
	if err != nil {
		return s
	}
	return d.Format("2 Jan 2006")
}

func (a *App) handleRoutine(w http.ResponseWriter, r *http.Request) {
	act, err := activeRoutine(a.db)
	if err != nil {
		a.fail(w, err)
		return
	}
	dr, err := draftRoutine(a.db)
	if err != nil {
		a.fail(w, err)
		return
	}
	past, err := pastRoutines(a.db)
	if err != nil {
		a.fail(w, err)
		return
	}
	v := routineView{Routine: act, Draft: dr != nil}
	if act != nil && act.Start != "" {
		if d, err := time.ParseInLocation(dateFmt, act.Start, a.loc); err == nil {
			v.Weeks = fmt.Sprintf("Since %s (week %d)", d.Format("2 Jan"), int(a.today().Sub(d).Hours()/24/7)+1)
		}
	}
	for _, p := range past {
		v.Past = append(v.Past, pastView{Name: p.Name, Span: a.fmtDate(p.Start) + " – " + a.fmtDate(p.End)})
	}
	a.render(w, "routine", page{Title: "Routine", Tab: "routine", Data: v})
}

func (a *App) handleRoutineDraft(w http.ResponseWriter, r *http.Request) {
	if err := ensureDraft(a.db); err != nil {
		a.fail(w, err)
		return
	}
	http.Redirect(w, r, "/routine/edit", http.StatusSeeOther)
}

type editData struct {
	Routine    *Routine
	HasActive  bool
	PerWeek    []int
	SetsOpts   []int
	DayLetters []string
	Today      string
}

func (a *App) handleRoutineEdit(w http.ResponseWriter, r *http.Request) {
	dr, err := draftRoutine(a.db)
	if err != nil {
		a.fail(w, err)
		return
	}
	if dr == nil {
		http.Redirect(w, r, "/routine", http.StatusSeeOther)
		return
	}
	act, err := activeRoutine(a.db)
	if err != nil {
		a.fail(w, err)
		return
	}
	a.render(w, "routine_edit", page{Title: "Edit routine", Tab: "routine", Data: editData{
		Routine: dr, HasActive: act != nil, PerWeek: []int{1, 2, 3, 4, 5, 6, 7}, SetsOpts: []int{1, 2, 3, 4, 5, 6},
		DayLetters: dayLetters, Today: a.today().Format("Mon 2 Jan"),
	}})
}

func formInt(r *http.Request, key string, lo, hi, def int) int {
	v, err := strconv.Atoi(strings.TrimSpace(r.FormValue(key)))
	if err != nil || v < lo || v > hi {
		return def
	}
	return v
}

func formDays(r *http.Request) []int {
	_ = r.ParseForm()
	var days []int
	for _, v := range r.Form["days"] {
		if d, err := strconv.Atoi(v); err == nil && d >= 0 && d <= 6 && !hasDay(days, d) {
			days = append(days, d)
		}
	}
	return parseDays(joinDays(days))
}

func pathID(r *http.Request) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	return id, err == nil
}

// done answers an edit: 204 for the page's background autosave, else back to the editor.
func done(w http.ResponseWriter, r *http.Request, anchor string) {
	if r.Header.Get("X-Autosave") == "1" {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	http.Redirect(w, r, "/routine/edit"+anchor, http.StatusSeeOther)
}

// editRoutine wraps draft-editing handlers: the row must belong to the draft.
func (a *App) editRoutine(kind string, fn func(w http.ResponseWriter, r *http.Request, id int64) error) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id, ok := pathID(r)
		if !ok || !inDraft(a.db, kind, id) {
			http.Error(w, "Only the routine being edited can change.", http.StatusBadRequest)
			return
		}
		if err := fn(w, r, id); err != nil {
			a.fail(w, err)
		}
	}
}

func (a *App) draftID() (int64, error) {
	var id int64
	err := a.db.QueryRow(`SELECT id FROM routines WHERE status='draft'`).Scan(&id)
	return id, err
}

func (a *App) routineEditRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /routine", a.handleRoutine)
	mux.HandleFunc("POST /routine/draft", a.handleRoutineDraft)
	mux.HandleFunc("GET /routine/edit", a.handleRoutineEdit)

	mux.HandleFunc("POST /routine/edit/name", func(w http.ResponseWriter, r *http.Request) {
		name := strings.TrimSpace(r.FormValue("name"))
		if name == "" {
			name = "My routine"
		}
		if _, err := a.db.Exec(`UPDATE routines SET name=? WHERE status='draft'`, name); err != nil {
			a.fail(w, err)
			return
		}
		done(w, r, "")
	})
	mux.HandleFunc("POST /routine/edit/session/add", func(w http.ResponseWriter, r *http.Request) {
		did, err := a.draftID()
		if err != nil {
			http.Redirect(w, r, "/routine", http.StatusSeeOther)
			return
		}
		name := strings.TrimSpace(r.FormValue("name"))
		if name == "" {
			name = "New session"
		}
		res, err := a.db.Exec(`INSERT INTO sessions (routine_id, name, position, per_week) VALUES (?, ?, (SELECT coalesce(max(position),0)+1 FROM sessions WHERE routine_id=?), 1)`, did, name, did)
		if err != nil {
			a.fail(w, err)
			return
		}
		id, _ := res.LastInsertId()
		http.Redirect(w, r, fmt.Sprintf("/routine/edit/session/%d/add", id), http.StatusSeeOther)
	})
	mux.HandleFunc("POST /routine/edit/session/{id}", a.editRoutine("session", func(w http.ResponseWriter, r *http.Request, id int64) error {
		days := formDays(r)
		per := formInt(r, "per_week", 1, 7, 1)
		if per < len(days) {
			per = len(days)
		}
		name := strings.TrimSpace(r.FormValue("name"))
		if name == "" {
			name = "Session"
		}
		if _, err := a.db.Exec(`UPDATE sessions SET name=?, per_week=?, days=? WHERE id=?`, name, per, joinDays(days), id); err != nil {
			return err
		}
		done(w, r, fmt.Sprintf("#s%d", id))
		return nil
	}))
	mux.HandleFunc("POST /routine/edit/session/{id}/delete", a.editRoutine("session", func(w http.ResponseWriter, r *http.Request, id int64) error {
		if _, err := a.db.Exec(`DELETE FROM sessions WHERE id=?`, id); err != nil {
			return err
		}
		done(w, r, "")
		return nil
	}))
	mux.HandleFunc("POST /routine/edit/session/{id}/move", a.editRoutine("session", func(w http.ResponseWriter, r *http.Request, id int64) error {
		if err := move(a.db, "sessions", "routine_id", id, r.FormValue("dir") == "up"); err != nil {
			return err
		}
		done(w, r, fmt.Sprintf("#s%d", id))
		return nil
	}))
	mux.HandleFunc("GET /routine/edit/session/{id}/add", a.editRoutine("session", a.handlePicker))
	mux.HandleFunc("POST /routine/edit/session/{id}/add", a.editRoutine("session", func(w http.ResponseWriter, r *http.Request, id int64) error {
		_ = r.ParseForm()
		for _, v := range r.Form["ex"] {
			exID, err := strconv.ParseInt(v, 10, 64)
			if err != nil {
				continue
			}
			if err := a.addToSession(id, exID); err != nil {
				return err
			}
		}
		done(w, r, fmt.Sprintf("#s%d", id))
		return nil
	}))
	mux.HandleFunc("POST /routine/edit/session/{id}/new-exercise", a.editRoutine("session", func(w http.ResponseWriter, r *http.Request, id int64) error {
		name := strings.TrimSpace(r.FormValue("name"))
		muscle := r.FormValue("muscle")
		step, _ := strconv.ParseFloat(r.FormValue("step"), 64)
		valid := false
		for _, m := range muscles {
			valid = valid || m == muscle
		}
		if name == "" || !valid || step < 0 || step > 20 {
			http.Redirect(w, r, fmt.Sprintf("/routine/edit/session/%d/add", id), http.StatusSeeOther)
			return nil
		}
		var exID int64
		err := a.db.QueryRow(`SELECT id FROM exercises WHERE name=?`, name).Scan(&exID)
		if errors.Is(err, sql.ErrNoRows) {
			res, err := a.db.Exec(`INSERT INTO exercises (name, muscle, step_kg, custom) VALUES (?,?,?,1)`, name, muscle, step)
			if err != nil {
				return err
			}
			exID, _ = res.LastInsertId()
		} else if err != nil {
			return err
		}
		if err := a.addToSession(id, exID); err != nil {
			return err
		}
		done(w, r, fmt.Sprintf("#s%d", id))
		return nil
	}))
	mux.HandleFunc("POST /routine/edit/item/{id}", a.editRoutine("item", func(w http.ResponseWriter, r *http.Request, id int64) error {
		sets := formInt(r, "sets", 1, 10, 3)
		reps := formInt(r, "reps", 1, 100, 8)
		maxKg, _ := strconv.ParseFloat(strings.Replace(strings.TrimSpace(r.FormValue("max_kg")), ",", ".", 1), 64)
		if _, err := a.db.Exec(`UPDATE session_exercises SET sets=?, reps=?, max_kg=? WHERE id=?`, sets, reps, nullFloat(maxKg), id); err != nil {
			return err
		}
		done(w, r, "")
		return nil
	}))
	mux.HandleFunc("POST /routine/edit/item/{id}/delete", a.editRoutine("item", func(w http.ResponseWriter, r *http.Request, id int64) error {
		var sid int64
		_ = a.db.QueryRow(`SELECT session_id FROM session_exercises WHERE id=?`, id).Scan(&sid)
		if _, err := a.db.Exec(`DELETE FROM session_exercises WHERE id=?`, id); err != nil {
			return err
		}
		done(w, r, fmt.Sprintf("#s%d", sid))
		return nil
	}))
	mux.HandleFunc("POST /routine/edit/item/{id}/move", a.editRoutine("item", func(w http.ResponseWriter, r *http.Request, id int64) error {
		var sid int64
		_ = a.db.QueryRow(`SELECT session_id FROM session_exercises WHERE id=?`, id).Scan(&sid)
		if err := move(a.db, "session_exercises", "session_id", id, r.FormValue("dir") == "up"); err != nil {
			return err
		}
		done(w, r, fmt.Sprintf("#s%d", sid))
		return nil
	}))
	mux.HandleFunc("POST /routine/edit/recovery/add", func(w http.ResponseWriter, r *http.Request) {
		did, err := a.draftID()
		if err != nil {
			http.Redirect(w, r, "/routine", http.StatusSeeOther)
			return
		}
		name := strings.TrimSpace(r.FormValue("name"))
		if name == "" {
			done(w, r, "#recovery")
			return
		}
		if _, err := a.db.Exec(`INSERT INTO recovery_items (name) VALUES (?) ON CONFLICT(name) DO NOTHING`, name); err != nil {
			a.fail(w, err)
			return
		}
		if _, err := a.db.Exec(`INSERT INTO routine_recovery (routine_id, item_id, position, per_week)
			SELECT ?, id, (SELECT coalesce(max(position),0)+1 FROM routine_recovery WHERE routine_id=?), 1 FROM recovery_items WHERE name=?
			ON CONFLICT(routine_id, item_id) DO NOTHING`, did, did, name); err != nil {
			a.fail(w, err)
			return
		}
		done(w, r, "#recovery")
	})
	mux.HandleFunc("POST /routine/edit/recovery/{id}", a.editRoutine("recovery", func(w http.ResponseWriter, r *http.Request, id int64) error {
		days := formDays(r)
		per := formInt(r, "per_week", 1, 7, 1)
		if per < len(days) {
			per = len(days)
		}
		if _, err := a.db.Exec(`UPDATE routine_recovery SET per_week=?, days=? WHERE id=?`, per, joinDays(days), id); err != nil {
			return err
		}
		done(w, r, "#recovery")
		return nil
	}))
	mux.HandleFunc("POST /routine/edit/recovery/{id}/delete", a.editRoutine("recovery", func(w http.ResponseWriter, r *http.Request, id int64) error {
		if _, err := a.db.Exec(`DELETE FROM routine_recovery WHERE id=?`, id); err != nil {
			return err
		}
		done(w, r, "#recovery")
		return nil
	}))
	mux.HandleFunc("POST /routine/edit/activate", func(w http.ResponseWriter, r *http.Request) {
		if err := activateDraft(a.db, a.today().Format(dateFmt)); err != nil {
			a.fail(w, err)
			return
		}
		http.Redirect(w, r, "/routine", http.StatusSeeOther)
	})
	mux.HandleFunc("POST /routine/edit/discard", func(w http.ResponseWriter, r *http.Request) {
		if _, err := a.db.Exec(`DELETE FROM routines WHERE status='draft'`); err != nil {
			a.fail(w, err)
			return
		}
		http.Redirect(w, r, "/routine", http.StatusSeeOther)
	})
}

func (a *App) addToSession(sessionID, exID int64) error {
	var exists int
	if err := a.db.QueryRow(`SELECT count(*) FROM session_exercises WHERE session_id=? AND exercise_id=?`, sessionID, exID).Scan(&exists); err != nil || exists > 0 {
		return err
	}
	_, err := a.db.Exec(`INSERT INTO session_exercises (session_id, exercise_id, position, sets, reps)
		VALUES (?, ?, (SELECT coalesce(max(position),0)+1 FROM session_exercises WHERE session_id=?), 3, 8)`, sessionID, exID, sessionID)
	return err
}

type pickGroup struct {
	Muscle    string
	Exercises []pickEx
	Open      bool
}

type pickEx struct {
	ID    int64
	Name  string
	InUse bool
}

type pickData struct {
	SessionID   int64
	SessionName string
	Groups      []pickGroup
	Muscles     []string
	Steps       []string
}

func (a *App) handlePicker(w http.ResponseWriter, r *http.Request, id int64) error {
	s, err := sessionByID(a.db, id)
	if err != nil {
		return err
	}
	inUse := map[int64]bool{}
	for _, se := range s.Exercises {
		inUse[se.Exercise.ID] = true
	}
	lib, err := libraryExercises(a.db)
	if err != nil {
		return err
	}
	byMuscle := map[string][]pickEx{}
	for _, e := range lib {
		byMuscle[e.Muscle] = append(byMuscle[e.Muscle], pickEx{ID: e.ID, Name: e.Name, InUse: inUse[e.ID]})
	}
	d := pickData{SessionID: s.ID, SessionName: s.Name, Muscles: muscles, Steps: []string{"2.5", "2", "1.25", "1", "5", "0"}}
	for _, m := range muscles {
		if len(byMuscle[m]) > 0 {
			d.Groups = append(d.Groups, pickGroup{Muscle: m, Exercises: byMuscle[m]})
		}
	}
	a.render(w, "pick", page{Title: "Add exercises", Tab: "routine", Data: d})
	return nil
}
