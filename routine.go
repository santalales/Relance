package main

import (
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// --- routine versions ---

// copyRoutine duplicates a routine (sessions and their exercises)
// under a new status and returns the new id.
func copyRoutine(tx *sql.Tx, srcID int64, status string) (int64, error) {
	res, err := tx.Exec(`INSERT INTO routines (user_id, name, status) SELECT user_id, name, ? FROM routines WHERE id=?`, status, srcID)
	if err != nil {
		return 0, err
	}
	newID, _ := res.LastInsertId()
	rows, err := tx.Query(`SELECT id FROM sessions WHERE routine_id=? AND extra=0 ORDER BY position`, srcID)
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
		res, err := tx.Exec(`INSERT INTO sessions (routine_id, kind, name, position, schedule, per_week, days, mode)
			SELECT ?, kind, name, position, schedule, per_week, days, mode FROM sessions WHERE id=?`, newID, sid)
		if err != nil {
			return 0, err
		}
		nsid, _ := res.LastInsertId()
		if _, err := tx.Exec(`INSERT INTO session_exercises (session_id, exercise_id, position, sets, reps, max_kg, dose)
			SELECT ?, exercise_id, position, sets, reps, max_kg, dose FROM session_exercises WHERE session_id=?`, nsid, sid); err != nil {
			return 0, err
		}
	}
	if _, err := tx.Exec(`INSERT INTO routine_kinds (routine_id, kind, per_week) SELECT ?, kind, per_week FROM routine_kinds WHERE routine_id=?`, newID, srcID); err != nil {
		return 0, err
	}
	return newID, nil
}

// ensureDraft makes sure the user has a draft, copying it from their active
// routine (or empty) when there is none.
func ensureDraft(db *sql.DB, uid int64) error {
	var id int64
	if err := db.QueryRow(`SELECT id FROM routines WHERE user_id=? AND status='draft'`, uid).Scan(&id); err == nil {
		return nil
	}
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var active int64
	err = tx.QueryRow(`SELECT id FROM routines WHERE user_id=? AND status='active'`, uid).Scan(&active)
	switch {
	case err == sql.ErrNoRows:
		if _, err := tx.Exec(`INSERT INTO routines (user_id, name, status) VALUES (?, 'My routine', 'draft')`, uid); err != nil {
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

// restoreRoutine replaces the user's draft with a copy of one of their
// previous routines. The old routine itself stays archived with its history.
func restoreRoutine(db *sql.DB, uid, id int64) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var one int
	if err := tx.QueryRow(`SELECT 1 FROM routines WHERE id=? AND user_id=? AND status='archived'`, id, uid).Scan(&one); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM routines WHERE user_id=? AND status='draft'`, uid); err != nil {
		return err
	}
	if _, err := copyRoutine(tx, id, "draft"); err != nil {
		return err
	}
	return tx.Commit()
}

// draftLife is how long unsaved routine changes are kept after the last edit.
const draftLife = time.Hour

const utcStamp = "2006-01-02T15:04:05Z"

// touchDraft records an edit to the user's draft.
func (a *App) touchDraft(u int64) {
	_, _ = a.db.Exec(`UPDATE routines SET edited_at=? WHERE user_id=? AND status='draft'`, a.now().UTC().Format(utcStamp), u)
}

// expireDraft drops a draft nobody has edited for draftLife: changes that
// were never saved don't hang around.
func (a *App) expireDraft(u int64) error {
	cutoff := a.now().Add(-draftLife).UTC().Format(utcStamp)
	_, err := a.db.Exec(`DELETE FROM routines WHERE user_id=? AND status='draft' AND (edited_at IS NULL OR edited_at < ?)`, u, cutoff)
	return err
}

// activateDraft makes the draft the active routine from start (YYYY-MM-DD).
// The old routine is archived and keeps its sessions, so every workout
// logged under it stays as it was. An old routine nothing was logged under
// is simply replaced.
func activateDraft(db *sql.DB, uid int64, start string) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var draft int64
	if err := tx.QueryRow(`SELECT id FROM routines WHERE user_id=? AND status='draft'`, uid).Scan(&draft); err != nil {
		return err
	}
	var active int64
	var activeStart string
	err = tx.QueryRow(`SELECT id, coalesce(started_on,'') FROM routines WHERE user_id=? AND status='active'`, uid).Scan(&active, &activeStart)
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

// inDraft checks that a row belongs to the user's draft, so only their
// draft can be edited.
func inDraft(db *sql.DB, uid int64, kind string, id int64) bool {
	var q string
	switch kind {
	case "session":
		q = `SELECT 1 FROM sessions s JOIN routines r ON r.id=s.routine_id WHERE s.id=? AND r.status='draft' AND r.user_id=?`
	case "item":
		q = `SELECT 1 FROM session_exercises se JOIN sessions s ON s.id=se.session_id JOIN routines r ON r.id=s.routine_id WHERE se.id=? AND r.status='draft' AND r.user_id=?`
	default:
		return false
	}
	var one int
	return db.QueryRow(q, id, uid).Scan(&one) == nil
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

var dayLetters = []string{"S", "M", "T", "W", "T", "F", "S"}

type dayLetter struct {
	Day    int
	Letter string
}

// weekLetters lists the days in the order of the user's week.
func weekLetters(first int) []dayLetter {
	out := make([]dayLetter, 7)
	for i := range out {
		d := (first + i) % 7
		out[i] = dayLetter{d, dayLetters[d]}
	}
	return out
}
var dayNames = []string{"Sun", "Mon", "Tue", "Wed", "Thu", "Fri", "Sat"}

func daysText(days []int) string {
	parts := make([]string, len(days))
	for i, d := range days {
		parts[i] = dayNames[d]
	}
	return strings.Join(parts, ", ")
}

func scheduleText(s Session) string {
	if s.Schedule == "days" {
		if len(s.Days) == 0 {
			return "no days picked"
		}
		return daysText(s.Days)
	}
	return fmt.Sprintf("%d× a week", s.PerWeek)
}

func (a *App) fmtDate(s string) string {
	d, err := time.ParseInLocation(dateFmt, s, a.loc)
	if err != nil {
		return s
	}
	return d.Format("2 Jan 2006")
}

type kindGroup struct {
	Key, Label, Single string
	Sessions           []Session
	Library            []Exercise // for typing suggestions in the editor
}

func (a *App) groupByKind(u int64, r *Routine, withLibrary bool) ([]kindGroup, error) {
	var out []kindGroup
	for _, k := range kinds {
		g := kindGroup{Key: k.Key, Label: k.Label, Single: k.Single, Sessions: r.Of(k.Key)}
		if withLibrary {
			lib, err := libraryExercises(a.db, u, k.Key)
			if err != nil {
				return nil, err
			}
			g.Library = lib
		}
		out = append(out, g)
	}
	return out, nil
}

type routineView struct {
	Routine *Routine
	Groups  []kindGroup
	Draft   bool // a draft with changes exists
	Past    []pastView
	Weeks   string
}

type pastView struct {
	ID         int64
	Name, Span string
}

func (a *App) handleRoutine(w http.ResponseWriter, r *http.Request) {
	u := uid(r)
	if err := a.expireDraft(u); err != nil {
		a.fail(w, err)
		return
	}
	act, err := activeRoutine(a.db, u)
	if err != nil {
		a.fail(w, err)
		return
	}
	dr, err := draftRoutine(a.db, u)
	if err != nil {
		a.fail(w, err)
		return
	}
	past, err := pastRoutines(a.db, u)
	if err != nil {
		a.fail(w, err)
		return
	}
	v := routineView{Routine: act, Draft: dr != nil}
	if act != nil {
		if v.Groups, err = a.groupByKind(u, act, false); err != nil {
			a.fail(w, err)
			return
		}
		if d, err := time.ParseInLocation(dateFmt, act.Start, a.loc); err == nil {
			v.Weeks = fmt.Sprintf("Since %s · week %d", d.Format("2 Jan"), int(a.today().Sub(d).Hours()/24/7)+1)
		}
	}
	for _, p := range past {
		v.Past = append(v.Past, pastView{ID: p.ID, Name: p.Name, Span: a.fmtDate(p.Start) + " – " + a.fmtDate(p.End)})
	}
	a.render(w, r, "routine", page{Title: "Routine", Tab: "routine", Data: v})
}

func (a *App) handleRoutineDraft(w http.ResponseWriter, r *http.Request) {
	if err := ensureDraft(a.db, uid(r)); err != nil {
		a.fail(w, err)
		return
	}
	http.Redirect(w, r, "/routine/edit", http.StatusSeeOther)
}

type kindRow struct {
	Key, Label, Single string
	Target, Workouts   int
	Planned            int // sum of the workouts' own times a week
	Names              string
}

type editData struct {
	Routine   *Routine
	Kinds     []kindRow
	HasActive bool
	Today     string
}

// handleRoutineEdit is the editor's first step: times a week per type.
func (a *App) handleRoutineEdit(w http.ResponseWriter, r *http.Request) {
	if err := a.expireDraft(uid(r)); err != nil {
		a.fail(w, err)
		return
	}
	dr, err := draftRoutine(a.db, uid(r))
	if err != nil {
		a.fail(w, err)
		return
	}
	if dr == nil {
		http.Redirect(w, r, "/routine", http.StatusSeeOther)
		return
	}
	act, err := activeRoutine(a.db, uid(r))
	if err != nil {
		a.fail(w, err)
		return
	}
	d := editData{Routine: dr, HasActive: act != nil, Today: a.today().Format("Mon 2 Jan")}
	for _, k := range kinds {
		row := kindRow{Key: k.Key, Label: k.Label, Single: k.Single, Target: dr.Targets[k.Key]}
		var names []string
		for _, s := range dr.Of(k.Key) {
			row.Workouts++
			row.Planned += s.Target()
			names = append(names, s.Name)
		}
		row.Names = strings.Join(names, ", ")
		d.Kinds = append(d.Kinds, row)
	}
	a.render(w, r, "routine_edit", page{Title: "Edit routine", Tab: "routine", Data: d})
}

type kindData struct {
	Key, Label, Single string
	Target, Planned    int
	Sessions           []Session
}

// handleRoutineKind is step two: the workouts of one type and how often each happens.
func (a *App) handleRoutineKind(w http.ResponseWriter, r *http.Request) {
	kind := r.PathValue("kind")
	if !validKind(kind) {
		http.NotFound(w, r)
		return
	}
	if err := a.expireDraft(uid(r)); err != nil {
		a.fail(w, err)
		return
	}
	dr, err := draftRoutine(a.db, uid(r))
	if err != nil {
		a.fail(w, err)
		return
	}
	if dr == nil {
		http.Redirect(w, r, "/routine", http.StatusSeeOther)
		return
	}
	d := kindData{Key: kind, Label: kindLabel(kind), Target: dr.Targets[kind], Sessions: dr.Of(kind)}
	for _, k := range kinds {
		if k.Key == kind {
			d.Single = k.Single
		}
	}
	for _, s := range d.Sessions {
		d.Planned += s.Target()
	}
	a.render(w, r, "routine_kind", page{Title: d.Label, Tab: "routine", Data: d})
}

type sessionEditData struct {
	Session    *Session
	KindLabel  string
	Library    []Exercise
	PerWeek    []int
	SetsOpts   []int
	DayLetters []dayLetter
}

// handleRoutineSession is step three: one workout's exercises and schedule.
func (a *App) handleRoutineSession(w http.ResponseWriter, r *http.Request, id int64) error {
	s, err := sessionByID(a.db, uid(r), id)
	if err != nil {
		return err
	}
	lib, err := libraryExercises(a.db, uid(r), s.Kind)
	if err != nil {
		return err
	}
	a.render(w, r, "routine_session", page{Title: s.Name, Tab: "routine", Data: sessionEditData{
		Session: s, KindLabel: kindLabel(s.Kind), Library: lib, PerWeek: []int{1, 2, 3, 4, 5, 6, 7},
		SetsOpts: []int{1, 2, 3, 4, 5, 6}, DayLetters: weekLetters(a.firstDay(uid(r))),
	}})
	return nil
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

// done answers an edit: 204 for the page's background autosave, else back to a page.
func done(w http.ResponseWriter, r *http.Request, back string) {
	if r.Header.Get("X-Autosave") == "1" {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	http.Redirect(w, r, back, http.StatusSeeOther)
}

func sessionPage(id int64) string { return fmt.Sprintf("/routine/edit/session/%d", id) }

func (a *App) kindPageOf(sessionID int64) string {
	var kind string
	_ = a.db.QueryRow(`SELECT kind FROM sessions WHERE id=?`, sessionID).Scan(&kind)
	return "/routine/edit/" + kind
}

// editRoutine wraps draft-editing handlers: the row must belong to the draft.
func (a *App) editRoutine(kind string, fn func(w http.ResponseWriter, r *http.Request, id int64) error) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id, ok := pathID(r)
		if !ok || !inDraft(a.db, uid(r), kind, id) {
			http.Error(w, "Only the routine being edited can change.", http.StatusBadRequest)
			return
		}
		if err := fn(w, r, id); err != nil {
			a.fail(w, err)
		}
	}
}

func (a *App) draftID(u int64) (int64, error) {
	var id int64
	err := a.db.QueryRow(`SELECT id FROM routines WHERE user_id=? AND status='draft'`, u).Scan(&id)
	return id, err
}

func (a *App) sessionOfItem(id int64) int64 {
	var sid int64
	_ = a.db.QueryRow(`SELECT session_id FROM session_exercises WHERE id=?`, id).Scan(&sid)
	return sid
}

func (a *App) routineEditRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /routine", a.handleRoutine)
	mux.HandleFunc("POST /routine/draft", a.handleRoutineDraft)
	mux.HandleFunc("GET /routine/edit", a.handleRoutineEdit)
	mux.HandleFunc("GET /routine/edit/{kind}", a.handleRoutineKind)
	mux.HandleFunc("GET /routine/edit/session/{id}", a.editRoutine("session", a.handleRoutineSession))
	mux.HandleFunc("POST /routine/edit/target", func(w http.ResponseWriter, r *http.Request) {
		did, err := a.draftID(uid(r))
		kind := r.FormValue("kind")
		if err != nil || !validKind(kind) {
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		n := formInt(r, "per_week", 0, 14, 0)
		if _, err := a.db.Exec(`INSERT INTO routine_kinds (routine_id, kind, per_week) VALUES (?,?,?)
			ON CONFLICT(routine_id, kind) DO UPDATE SET per_week=excluded.per_week`, did, kind, n); err != nil {
			a.fail(w, err)
			return
		}
		done(w, r, "/routine/edit")
	})

	mux.HandleFunc("POST /routine/edit/name", func(w http.ResponseWriter, r *http.Request) {
		name := strings.TrimSpace(r.FormValue("name"))
		if name == "" {
			name = "My routine"
		}
		if _, err := a.db.Exec(`UPDATE routines SET name=? WHERE user_id=? AND status='draft'`, name, uid(r)); err != nil {
			a.fail(w, err)
			return
		}
		done(w, r, "/routine/edit")
	})
	mux.HandleFunc("POST /routine/edit/session/add", func(w http.ResponseWriter, r *http.Request) {
		did, err := a.draftID(uid(r))
		if err != nil {
			http.Redirect(w, r, "/routine", http.StatusSeeOther)
			return
		}
		kind := r.FormValue("kind")
		if !validKind(kind) {
			http.Error(w, "unknown type", http.StatusBadRequest)
			return
		}
		name := strings.TrimSpace(r.FormValue("name"))
		if name == "" {
			name = kindLabel(kind)
		}
		mode := r.FormValue("mode")
		if !validMode(mode) {
			mode = defaultMode(kind)
		}
		res, err := a.db.Exec(`INSERT INTO sessions (routine_id, kind, name, position, schedule, per_week, mode)
			VALUES (?, ?, ?, (SELECT coalesce(max(position),0)+1 FROM sessions WHERE routine_id=?), 'week', 1, ?)`, did, kind, name, did, mode)
		if err != nil {
			a.fail(w, err)
			return
		}
		id, _ := res.LastInsertId()
		http.Redirect(w, r, sessionPage(id), http.StatusSeeOther)
	})
	mux.HandleFunc("POST /routine/edit/session/{id}", a.editRoutine("session", func(w http.ResponseWriter, r *http.Request, id int64) error {
		schedule := r.FormValue("schedule")
		if schedule != "days" {
			schedule = "week"
		}
		days := formDays(r)
		per := formInt(r, "per_week", 1, 7, 1)
		if schedule == "days" {
			per = len(days)
		}
		name := strings.TrimSpace(r.FormValue("name"))
		if name == "" {
			name = "Session"
		}
		if _, err := a.db.Exec(`UPDATE sessions SET name=?, schedule=?, per_week=?, days=? WHERE id=?`, name, schedule, per, joinDays(days), id); err != nil {
			return err
		}
		done(w, r, sessionPage(id))
		return nil
	}))
	// How the workout is logged: ticked done, or sets and reps.
	mux.HandleFunc("POST /routine/edit/session/{id}/mode", a.editRoutine("session", func(w http.ResponseWriter, r *http.Request, id int64) error {
		if mode := r.FormValue("mode"); validMode(mode) {
			if _, err := a.db.Exec(`UPDATE sessions SET mode=? WHERE id=?`, mode, id); err != nil {
				return err
			}
		}
		done(w, r, sessionPage(id))
		return nil
	}))
	// The +/- on the type page: times a week for one workout.
	mux.HandleFunc("POST /routine/edit/session/{id}/count", a.editRoutine("session", func(w http.ResponseWriter, r *http.Request, id int64) error {
		n := formInt(r, "per_week", 1, 7, 1)
		if _, err := a.db.Exec(`UPDATE sessions SET schedule='week', per_week=? WHERE id=?`, n, id); err != nil {
			return err
		}
		done(w, r, a.kindPageOf(id))
		return nil
	}))
	mux.HandleFunc("POST /routine/edit/session/{id}/delete", a.editRoutine("session", func(w http.ResponseWriter, r *http.Request, id int64) error {
		back := a.kindPageOf(id)
		if _, err := a.db.Exec(`DELETE FROM sessions WHERE id=?`, id); err != nil {
			return err
		}
		done(w, r, back)
		return nil
	}))
	mux.HandleFunc("POST /routine/edit/session/{id}/move", a.editRoutine("session", func(w http.ResponseWriter, r *http.Request, id int64) error {
		if err := move(a.db, "sessions", "routine_id", id, r.FormValue("dir") == "up"); err != nil {
			return err
		}
		done(w, r, a.kindPageOf(id))
		return nil
	}))
	// Typing an exercise: use the library entry if it exists, else create it.
	// A new strength exercise needs a muscle, so it goes to the picker's form.
	mux.HandleFunc("POST /routine/edit/session/{id}/quick-add", a.editRoutine("session", func(w http.ResponseWriter, r *http.Request, id int64) error {
		name := strings.TrimSpace(r.FormValue("name"))
		if name == "" {
			done(w, r, sessionPage(id))
			return nil
		}
		var kind string
		if err := a.db.QueryRow(`SELECT kind FROM sessions WHERE id=?`, id).Scan(&kind); err != nil {
			return err
		}
		var exID int64
		err := a.db.QueryRow(`SELECT e.id FROM exercises e WHERE e.kind=? AND e.name=? COLLATE NOCASE AND `+visibleTo+` ORDER BY e.user_id IS NULL DESC LIMIT 1`, kind, name, uid(r)).Scan(&exID)
		if errors.Is(err, sql.ErrNoRows) {
			if kind == "gym" {
				http.Redirect(w, r, fmt.Sprintf("/routine/edit/session/%d/add?new=%s", id, url.QueryEscape(name)), http.StatusSeeOther)
				return nil
			}
			res, err := a.db.Exec(`INSERT INTO exercises (user_id, name, kind, step_kg, custom) VALUES (?,?,?,0,1)`, uid(r), name, kind)
			if err != nil {
				return err
			}
			exID, _ = res.LastInsertId()
		} else if err != nil {
			return err
		}
		if err := a.addToSession(uid(r), id, exID); err != nil {
			return err
		}
		done(w, r, sessionPage(id))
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
			if err := a.addToSession(uid(r), id, exID); err != nil {
				return err
			}
		}
		done(w, r, sessionPage(id))
		return nil
	}))
	mux.HandleFunc("POST /routine/edit/session/{id}/new-exercise", a.editRoutine("session", func(w http.ResponseWriter, r *http.Request, id int64) error {
		exID, err := a.newGymExercise(uid(r), r)
		if err != nil {
			return err
		}
		if exID == 0 {
			http.Redirect(w, r, fmt.Sprintf("/routine/edit/session/%d/add", id), http.StatusSeeOther)
			return nil
		}
		if err := a.addToSession(uid(r), id, exID); err != nil {
			return err
		}
		done(w, r, sessionPage(id))
		return nil
	}))
	mux.HandleFunc("POST /routine/edit/item/{id}", a.editRoutine("item", func(w http.ResponseWriter, r *http.Request, id int64) error {
		_ = r.ParseForm()
		if _, ok := r.Form["dose"]; ok {
			dose := strings.TrimSpace(r.FormValue("dose"))
			if len(dose) > 60 {
				dose = dose[:60]
			}
			if _, err := a.db.Exec(`UPDATE session_exercises SET dose=? WHERE id=?`, dose, id); err != nil {
				return err
			}
		} else {
			sets := formInt(r, "sets", 1, 10, 3)
			reps := formInt(r, "reps", 1, 100, 8)
			if _, err := a.db.Exec(`UPDATE session_exercises SET sets=?, reps=? WHERE id=?`, sets, reps, id); err != nil {
				return err
			}
		}
		done(w, r, sessionPage(a.sessionOfItem(id)))
		return nil
	}))
	mux.HandleFunc("POST /routine/edit/item/{id}/delete", a.editRoutine("item", func(w http.ResponseWriter, r *http.Request, id int64) error {
		sid := a.sessionOfItem(id)
		if _, err := a.db.Exec(`DELETE FROM session_exercises WHERE id=?`, id); err != nil {
			return err
		}
		done(w, r, sessionPage(sid))
		return nil
	}))
	mux.HandleFunc("POST /routine/edit/item/{id}/move", a.editRoutine("item", func(w http.ResponseWriter, r *http.Request, id int64) error {
		if err := move(a.db, "session_exercises", "session_id", id, r.FormValue("dir") == "up"); err != nil {
			return err
		}
		done(w, r, sessionPage(a.sessionOfItem(id)))
		return nil
	}))
	mux.HandleFunc("POST /routine/edit/activate", func(w http.ResponseWriter, r *http.Request) {
		if err := activateDraft(a.db, uid(r), a.today().Format(dateFmt)); err != nil {
			a.fail(w, err)
			return
		}
		http.Redirect(w, r, "/routine", http.StatusSeeOther)
	})
	// Use a previous routine again: it becomes the draft, to check and save.
	mux.HandleFunc("POST /routine/restore/{id}", func(w http.ResponseWriter, r *http.Request) {
		id, ok := pathID(r)
		if !ok {
			http.NotFound(w, r)
			return
		}
		if err := restoreRoutine(a.db, uid(r), id); errors.Is(err, sql.ErrNoRows) {
			http.NotFound(w, r)
			return
		} else if err != nil {
			a.fail(w, err)
			return
		}
		http.Redirect(w, r, "/routine/edit", http.StatusSeeOther)
	})
	mux.HandleFunc("POST /routine/edit/discard", func(w http.ResponseWriter, r *http.Request) {
		if _, err := a.db.Exec(`DELETE FROM routines WHERE user_id=? AND status='draft'`, uid(r)); err != nil {
			a.fail(w, err)
			return
		}
		http.Redirect(w, r, "/routine", http.StatusSeeOther)
	})
}

// newGymExercise finds or creates the strength exercise named in the form
// (name, muscle, step). 0 when the form is incomplete.
func (a *App) newGymExercise(u int64, r *http.Request) (int64, error) {
	name := strings.TrimSpace(r.FormValue("name"))
	muscle := r.FormValue("muscle")
	step, _ := strconv.ParseFloat(r.FormValue("step"), 64)
	valid := false
	for _, m := range muscles {
		valid = valid || m == muscle
	}
	if name == "" || !valid || step < 0 || step > 20 {
		return 0, nil
	}
	var exID int64
	err := a.db.QueryRow(`SELECT e.id FROM exercises e WHERE e.kind='gym' AND e.name=? COLLATE NOCASE AND `+visibleTo+` ORDER BY e.user_id IS NULL DESC LIMIT 1`, name, u).Scan(&exID)
	if errors.Is(err, sql.ErrNoRows) {
		res, err := a.db.Exec(`INSERT INTO exercises (user_id, name, kind, muscle, step_kg, custom) VALUES (?,?,'gym',?,?,1)`, u, name, muscle, step)
		if err != nil {
			return 0, err
		}
		return res.LastInsertId()
	}
	return exID, err
}

// addToSession adds an exercise the user can see, of the session's kind.
// The caller has checked the session is in the user's draft.
func (a *App) addToSession(u, sessionID, exID int64) error {
	var sameKind int
	if err := a.db.QueryRow(`SELECT count(*) FROM sessions s JOIN exercises e ON e.kind = s.kind WHERE s.id=? AND e.id=? AND `+visibleTo, sessionID, exID, u).Scan(&sameKind); err != nil || sameKind == 0 {
		return err
	}
	var exists int
	if err := a.db.QueryRow(`SELECT count(*) FROM session_exercises WHERE session_id=? AND exercise_id=?`, sessionID, exID).Scan(&exists); err != nil || exists > 0 {
		return err
	}
	_, err := a.db.Exec(`INSERT INTO session_exercises (session_id, exercise_id, position, sets, reps)
		VALUES (?, ?, (SELECT coalesce(max(position),0)+1 FROM session_exercises WHERE session_id=?), 3, 8)`, sessionID, exID, sessionID)
	return err
}

type pickGroup struct {
	Label     string
	Exercises []pickEx
}

type pickEx struct {
	ID    int64
	Name  string
	InUse bool
}

type pickData struct {
	Back, Action, NewAction string
	SessionName             string
	Gym                     bool
	Groups                  []pickGroup
	Muscles                 []string
	Steps                   []string
	NewName                 string
}

func (a *App) handlePicker(w http.ResponseWriter, r *http.Request, id int64) error {
	s, err := sessionByID(a.db, uid(r), id)
	if err != nil {
		return err
	}
	d, err := a.pickFor(uid(r), s)
	if err != nil {
		return err
	}
	d.Back, d.Action, d.NewAction = sessionPage(id), sessionPage(id)+"/add", sessionPage(id)+"/new-exercise"
	d.NewName = r.FormValue("new")
	a.render(w, r, "pick", page{Title: "Add exercises", Tab: "routine", Data: d})
	return nil
}

// pickFor lists the library of the session's kind, grouped by main muscle
// for strength exercises, with what the session already has ticked.
func (a *App) pickFor(u int64, s *Session) (pickData, error) {
	inUse := map[int64]bool{}
	for _, se := range s.Exercises {
		inUse[se.Exercise.ID] = true
	}
	lib, err := libraryExercises(a.db, u, s.Kind)
	if err != nil {
		return pickData{}, err
	}
	d := pickData{SessionName: s.Name, Gym: s.IsGym(), Muscles: muscles, Steps: []string{"2.5", "2", "1.25", "1", "5", "0"}}
	if s.IsGym() {
		byMuscle := map[string][]pickEx{}
		for _, e := range lib {
			byMuscle[e.Muscle] = append(byMuscle[e.Muscle], pickEx{ID: e.ID, Name: e.Name, InUse: inUse[e.ID]})
		}
		for _, m := range muscles {
			if len(byMuscle[m]) > 0 {
				d.Groups = append(d.Groups, pickGroup{Label: m, Exercises: byMuscle[m]})
			}
		}
	} else {
		g := pickGroup{Label: kindLabel(s.Kind)}
		for _, e := range lib {
			g.Exercises = append(g.Exercises, pickEx{ID: e.ID, Name: e.Name, InUse: inUse[e.ID]})
		}
		d.Groups = []pickGroup{g}
	}
	return d, nil
}
