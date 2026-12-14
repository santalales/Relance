package main

import (
	"database/sql"
	"sort"
	"strconv"
	"strings"
)

const dateFmt = "2006-01-02"

type Exercise struct {
	ID     int64
	Name   string
	Kind   string
	Muscle string
	StepKg float64
}

type SessionExercise struct {
	ID       int64
	Exercise Exercise
	Position int
	Sets     int
	Reps     int
	MaxKg    float64
	Dose     string
}

type Session struct {
	ID        int64
	RoutineID int64
	Kind      string
	Name      string
	Position  int
	Schedule  string // "week" (PerWeek times, any days) or "days"
	PerWeek   int
	Days      []int
	Mode      string // "tick" (tapped done) or "sets" (weight and reps)
	Extra     bool   // done outside the plan on one date
	Exercises []SessionExercise
}

// Target is how many times a week the session should be done.
func (s Session) Target() int {
	if s.Schedule == "days" {
		return len(s.Days)
	}
	return s.PerWeek
}

// PlannedOn reports whether the session is planned on a weekday.
func (s Session) PlannedOn(wd int) bool { return s.Schedule == "days" && hasDay(s.Days, wd) }

func (s Session) IsGym() bool { return s.Kind == "gym" }

// LogsSets reports whether the session is logged with sets and reps.
func (s Session) LogsSets() bool { return s.Mode == "sets" }

func validMode(m string) bool { return m == "tick" || m == "sets" }

// defaultMode: gym workouts log sets, the rest are ticked.
func defaultMode(kind string) string {
	if kind == "gym" {
		return "sets"
	}
	return "tick"
}

type Routine struct {
	ID       int64
	Name     string
	Status   string
	Start    string
	End      string
	Sessions []Session
	Targets  map[string]int // times a week per kind
}

// Of returns the routine's sessions of one kind.
func (r *Routine) Of(kind string) []Session {
	if r == nil {
		return nil
	}
	var out []Session
	for _, s := range r.Sessions {
		if s.Kind == kind {
			out = append(out, s)
		}
	}
	return out
}

type SetRec struct {
	No   int
	Kg   float64
	Reps int
}

// Logged is one exercise's sets on one date.
type Logged struct {
	Date string
	Sets []SetRec
}

func parseDays(s string) []int {
	var out []int
	for _, p := range strings.Split(s, ",") {
		if d, err := strconv.Atoi(strings.TrimSpace(p)); err == nil && d >= 0 && d <= 6 {
			out = append(out, d)
		}
	}
	sort.Ints(out)
	return out
}

func joinDays(days []int) string {
	parts := make([]string, len(days))
	for i, d := range days {
		parts[i] = strconv.Itoa(d)
	}
	return strings.Join(parts, ",")
}

func hasDay(days []int, d int) bool {
	for _, x := range days {
		if x == d {
			return true
		}
	}
	return false
}

func scanExercise(sc interface{ Scan(...any) error }) (Exercise, error) {
	var e Exercise
	err := sc.Scan(&e.ID, &e.Name, &e.Kind, &e.Muscle, &e.StepKg)
	return e, err
}

const exerciseCols = `e.id, e.name, e.kind, e.muscle, e.step_kg`

// visibleTo limits exercises (aliased e) to the shared library and the user's own.
const visibleTo = `(e.user_id IS NULL OR e.user_id = ?)`

// libraryExercises lists the library a user sees for one kind, by name.
func libraryExercises(db *sql.DB, uid int64, kind string) ([]Exercise, error) {
	rows, err := db.Query(`SELECT `+exerciseCols+` FROM exercises e WHERE e.kind=? AND `+visibleTo+` ORDER BY e.name COLLATE NOCASE`, kind, uid)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Exercise
	for rows.Next() {
		e, err := scanExercise(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// loadRoutine fills one of the user's routines with its sessions and their
// exercises. where may use only plain ? placeholders.
func loadRoutine(db *sql.DB, uid int64, where string, args ...any) (*Routine, error) {
	r := &Routine{}
	var start, end sql.NullString
	err := db.QueryRow(`SELECT id, name, status, started_on, ended_on FROM routines WHERE user_id=? AND `+where+` LIMIT 1`, append([]any{uid}, args...)...).
		Scan(&r.ID, &r.Name, &r.Status, &start, &end)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	r.Start, r.End = start.String, end.String

	if r.Sessions, err = loadSessions(db, `routine_id=? AND extra=0`, r.ID); err != nil {
		return nil, err
	}

	r.Targets = map[string]int{}
	rows, err := db.Query(`SELECT kind, per_week FROM routine_kinds WHERE routine_id=?`, r.ID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var k string
		var n int
		if err := rows.Scan(&k, &n); err != nil {
			return nil, err
		}
		r.Targets[k] = n
	}
	return r, rows.Err()
}

// loadSessions loads sessions (and their exercises) matching where.
func loadSessions(db *sql.DB, where string, args ...any) ([]Session, error) {
	rows, err := db.Query(`SELECT id, routine_id, kind, name, position, schedule, per_week, days, mode, extra FROM sessions WHERE `+where+` ORDER BY position, id`, args...)
	if err != nil {
		return nil, err
	}
	var out []Session
	for rows.Next() {
		var s Session
		var days string
		if err := rows.Scan(&s.ID, &s.RoutineID, &s.Kind, &s.Name, &s.Position, &s.Schedule, &s.PerWeek, &days, &s.Mode, &s.Extra); err != nil {
			rows.Close()
			return nil, err
		}
		s.Days = parseDays(days)
		out = append(out, s)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for i := range out {
		rows, err := db.Query(`SELECT se.id, se.position, se.sets, se.reps, coalesce(se.max_kg, 0), se.dose, `+exerciseCols+`
			FROM session_exercises se JOIN exercises e ON e.id = se.exercise_id WHERE se.session_id=? ORDER BY se.position, se.id`, out[i].ID)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var se SessionExercise
			if err := rows.Scan(&se.ID, &se.Position, &se.Sets, &se.Reps, &se.MaxKg, &se.Dose,
				&se.Exercise.ID, &se.Exercise.Name, &se.Exercise.Kind, &se.Exercise.Muscle, &se.Exercise.StepKg); err != nil {
				rows.Close()
				return nil, err
			}
			out[i].Exercises = append(out[i].Exercises, se)
		}
		rows.Close()
	}
	return out, nil
}

func activeRoutine(db *sql.DB, uid int64) (*Routine, error) {
	return loadRoutine(db, uid, `status='active'`)
}
func draftRoutine(db *sql.DB, uid int64) (*Routine, error) {
	return loadRoutine(db, uid, `status='draft'`)
}

// routineIDOn is the id of the user's routine in force on a date (0 if none).
func routineIDOn(db *sql.DB, uid int64, date string) (int64, error) {
	var id int64
	err := db.QueryRow(`SELECT id FROM routines WHERE user_id=? AND status <> 'draft' AND started_on <= ? AND (ended_on IS NULL OR ? < ended_on)
		ORDER BY started_on DESC LIMIT 1`, uid, date, date).Scan(&id)
	if err == sql.ErrNoRows {
		return 0, nil
	}
	return id, err
}

func pastRoutines(db *sql.DB, uid int64) ([]Routine, error) {
	rows, err := db.Query(`SELECT id, name, started_on, ended_on FROM routines WHERE user_id=? AND status='archived' ORDER BY started_on DESC`, uid)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Routine
	for rows.Next() {
		var r Routine
		var s, e sql.NullString
		if err := rows.Scan(&r.ID, &r.Name, &s, &e); err != nil {
			return nil, err
		}
		r.Start, r.End, r.Status = s.String, e.String, "archived"
		out = append(out, r)
	}
	return out, rows.Err()
}

// sessionByID returns one of the user's sessions; sql.ErrNoRows if it isn't theirs.
func sessionByID(db *sql.DB, uid, id int64) (*Session, error) {
	list, err := loadSessions(db, `id=? AND routine_id IN (SELECT id FROM routines WHERE user_id=?)`, id, uid)
	if err != nil {
		return nil, err
	}
	if len(list) == 0 {
		return nil, sql.ErrNoRows
	}
	return &list[0], nil
}

// history returns every date the user logged an exercise, across all their
// routines, oldest first. before (exclusive) limits it when not empty.
func history(db *sql.DB, uid, exID int64, before string) ([]Logged, error) {
	q := `SELECT w.date, s.set_no, s.weight_kg, s.reps FROM sets s JOIN workouts w ON w.id = s.workout_id WHERE w.user_id = ? AND s.exercise_id = ?`
	args := []any{uid, exID}
	if before != "" {
		q += ` AND w.date < ?`
		args = append(args, before)
	}
	q += ` ORDER BY w.date, s.set_no`
	rows, err := db.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Logged
	for rows.Next() {
		var date string
		var s SetRec
		if err := rows.Scan(&date, &s.No, &s.Kg, &s.Reps); err != nil {
			return nil, err
		}
		if len(out) == 0 || out[len(out)-1].Date != date {
			out = append(out, Logged{Date: date})
		}
		out[len(out)-1].Sets = append(out[len(out)-1].Sets, s)
	}
	return out, rows.Err()
}

func lastSets(db *sql.DB, uid, exID int64, before string) ([]SetRec, string, error) {
	h, err := history(db, uid, exID, before)
	if err != nil || len(h) == 0 {
		return nil, "", err
	}
	return h[len(h)-1].Sets, h[len(h)-1].Date, nil
}

type Workout struct {
	ID          int64
	Date        string
	SessionID   int64
	SessionName string
	Kind        string
	Mode        string
	Extra       bool
	RPE         int
}

// key identifies a session across routine versions: kind and name.
func sessionKey(kind, name string) string { return kind + "|" + strings.ToLower(name) }

func workoutOn(db *sql.DB, uid int64, date string, sessionID int64) (*Workout, map[int64][]SetRec, error) {
	w := &Workout{Date: date, SessionID: sessionID}
	var rpe sql.NullInt64
	err := db.QueryRow(`SELECT id, rpe FROM workouts WHERE user_id=? AND date=? AND session_id=?`, uid, date, sessionID).Scan(&w.ID, &rpe)
	if err == sql.ErrNoRows {
		return nil, nil, nil
	}
	if err != nil {
		return nil, nil, err
	}
	w.RPE = int(rpe.Int64)
	rows, err := db.Query(`SELECT exercise_id, set_no, weight_kg, reps FROM sets WHERE workout_id=? ORDER BY exercise_id, set_no`, w.ID)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	sets := map[int64][]SetRec{}
	for rows.Next() {
		var id int64
		var s SetRec
		if err := rows.Scan(&id, &s.No, &s.Kg, &s.Reps); err != nil {
			return nil, nil, err
		}
		sets[id] = append(sets[id], s)
	}
	return w, sets, rows.Err()
}

// saveWorkout replaces the sets of (date, session). An empty map deletes it.
// The caller has checked the session is the user's.
func saveWorkout(db *sql.DB, uid int64, date string, sessionID int64, rpe int, sets map[int64][]SetRec) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`DELETE FROM sets WHERE workout_id IN (SELECT id FROM workouts WHERE user_id=? AND date=? AND session_id=?)`, uid, date, sessionID); err != nil {
		return err
	}
	if len(sets) == 0 {
		if _, err := tx.Exec(`DELETE FROM workouts WHERE user_id=? AND date=? AND session_id=?`, uid, date, sessionID); err != nil {
			return err
		}
		return tx.Commit()
	}
	var rpeVal any
	if rpe > 0 {
		rpeVal = rpe
	}
	if _, err := tx.Exec(`INSERT INTO workouts (user_id, date, session_id, rpe) VALUES (?,?,?,?) ON CONFLICT(date, session_id) DO UPDATE SET rpe=excluded.rpe`, uid, date, sessionID, rpeVal); err != nil {
		return err
	}
	var wid int64
	if err := tx.QueryRow(`SELECT id FROM workouts WHERE user_id=? AND date=? AND session_id=?`, uid, date, sessionID).Scan(&wid); err != nil {
		return err
	}
	for exID, list := range sets {
		for _, s := range list {
			if _, err := tx.Exec(`INSERT INTO sets (workout_id, exercise_id, set_no, weight_kg, reps) VALUES (?,?,?,?,?)`, wid, exID, s.No, s.Kg, s.Reps); err != nil {
				return err
			}
		}
	}
	return tx.Commit()
}

// workoutsBetween returns the workouts logged from..to inclusive, by date.
func workoutsBetween(db *sql.DB, uid int64, from, to string) (map[string][]Workout, error) {
	rows, err := db.Query(`SELECT w.id, w.date, w.session_id, s.name, s.kind, s.mode, s.extra, coalesce(w.rpe,0) FROM workouts w JOIN sessions s ON s.id = w.session_id
		WHERE w.user_id = ? AND w.date BETWEEN ? AND ? ORDER BY w.date, s.position`, uid, from, to)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string][]Workout{}
	for rows.Next() {
		var w Workout
		if err := rows.Scan(&w.ID, &w.Date, &w.SessionID, &w.SessionName, &w.Kind, &w.Mode, &w.Extra, &w.RPE); err != nil {
			return nil, err
		}
		out[w.Date] = append(out[w.Date], w)
	}
	return out, rows.Err()
}

// toggleDone marks a non-gym session done (or not) on a date and returns
// the new state. The caller has checked the session is the user's.
func toggleDone(db *sql.DB, uid int64, date string, sessionID int64) (bool, error) {
	res, err := db.Exec(`DELETE FROM workouts WHERE user_id=? AND date=? AND session_id=?`, uid, date, sessionID)
	if err != nil {
		return false, err
	}
	if n, _ := res.RowsAffected(); n > 0 {
		return false, nil
	}
	_, err = db.Exec(`INSERT INTO workouts (user_id, date, session_id) VALUES (?,?,?)`, uid, date, sessionID)
	return err == nil, err
}

// --- Progress list ---

func progressList(db *sql.DB, uid int64) ([]Exercise, error) {
	rows, err := db.Query(`SELECT `+exerciseCols+` FROM progress_exercises p JOIN exercises e ON e.id = p.exercise_id WHERE p.user_id = ? ORDER BY p.position`, uid)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Exercise
	for rows.Next() {
		e, err := scanExercise(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

func progressAdd(db *sql.DB, uid, exID int64) error {
	_, err := db.Exec(`INSERT INTO progress_exercises (user_id, exercise_id, position)
		SELECT ?1, e.id, (SELECT coalesce(max(position),0)+1 FROM progress_exercises WHERE user_id=?1) FROM exercises e
		WHERE e.id=?2 AND e.kind='gym' AND (e.user_id IS NULL OR e.user_id=?1)
		ON CONFLICT(user_id, exercise_id) DO NOTHING`, uid, exID)
	return err
}

func progressRemove(db *sql.DB, uid, exID int64) error {
	_, err := db.Exec(`DELETE FROM progress_exercises WHERE user_id=? AND exercise_id=?`, uid, exID)
	return err
}

type Activity struct {
	ID       string
	Date     string
	Type     string
	Name     string
	MovingS  int
	Load     int
	Distance float64
	Planned  bool
}

// activitiesBetween returns rides and other sessions from intervals.icu
// (gym sessions are logged in this app, so WeightTraining is left out).
func activitiesBetween(db *sql.DB, uid int64, from, to string) (map[string][]Activity, error) {
	out := map[string][]Activity{}
	rows, err := db.Query(`SELECT id, date, type, name, coalesce(moving_s,0), coalesce(load,0), coalesce(distance_m,0) FROM activities
		WHERE user_id = ? AND date BETWEEN ? AND ? AND type <> 'WeightTraining' ORDER BY date, id`, uid, from, to)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var a Activity
		if err := rows.Scan(&a.ID, &a.Date, &a.Type, &a.Name, &a.MovingS, &a.Load, &a.Distance); err != nil {
			rows.Close()
			return nil, err
		}
		out[a.Date] = append(out[a.Date], a)
	}
	rows.Close()
	rows, err = db.Query(`SELECT id, date, type, name, coalesce(moving_s,0), coalesce(load,0) FROM events
		WHERE user_id = ? AND date BETWEEN ? AND ? AND type <> 'WeightTraining' ORDER BY date, id`, uid, from, to)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		a := Activity{Planned: true}
		if err := rows.Scan(&a.ID, &a.Date, &a.Type, &a.Name, &a.MovingS, &a.Load); err != nil {
			return nil, err
		}
		out[a.Date] = append(out[a.Date], a)
	}
	return out, rows.Err()
}

// --- settings (per user) ---

func getSetting(db *sql.DB, uid int64, key string) string {
	var v string
	_ = db.QueryRow(`SELECT value FROM settings WHERE user_id=? AND key=?`, uid, key).Scan(&v)
	return v
}

func setSetting(db *sql.DB, uid int64, key, value string) error {
	if value == "" {
		_, err := db.Exec(`DELETE FROM settings WHERE user_id=? AND key=?`, uid, key)
		return err
	}
	_, err := db.Exec(`INSERT INTO settings (user_id, key, value) VALUES (?,?,?) ON CONFLICT(user_id, key) DO UPDATE SET value=excluded.value`, uid, key, value)
	return err
}
