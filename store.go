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

// libraryExercises lists the library for one kind, by name.
func libraryExercises(db *sql.DB, kind string) ([]Exercise, error) {
	rows, err := db.Query(`SELECT `+exerciseCols+` FROM exercises e WHERE e.kind=? ORDER BY e.name COLLATE NOCASE`, kind)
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

func exerciseByID(db *sql.DB, id int64) (Exercise, error) {
	return scanExercise(db.QueryRow(`SELECT `+exerciseCols+` FROM exercises e WHERE e.id=?`, id))
}

// loadRoutine fills a routine with its sessions and their exercises.
func loadRoutine(db *sql.DB, where string, args ...any) (*Routine, error) {
	r := &Routine{}
	var start, end sql.NullString
	err := db.QueryRow(`SELECT id, name, status, started_on, ended_on FROM routines WHERE `+where+` LIMIT 1`, args...).
		Scan(&r.ID, &r.Name, &r.Status, &start, &end)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	r.Start, r.End = start.String, end.String

	rows, err := db.Query(`SELECT id, kind, name, position, schedule, per_week, days FROM sessions WHERE routine_id=? ORDER BY position, id`, r.ID)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		s := Session{RoutineID: r.ID}
		var days string
		if err := rows.Scan(&s.ID, &s.Kind, &s.Name, &s.Position, &s.Schedule, &s.PerWeek, &days); err != nil {
			rows.Close()
			return nil, err
		}
		s.Days = parseDays(days)
		r.Sessions = append(r.Sessions, s)
	}
	rows.Close()
	for i := range r.Sessions {
		rows, err := db.Query(`SELECT se.id, se.position, se.sets, se.reps, coalesce(se.max_kg, 0), se.dose, `+exerciseCols+`
			FROM session_exercises se JOIN exercises e ON e.id = se.exercise_id WHERE se.session_id=? ORDER BY se.position, se.id`, r.Sessions[i].ID)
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
			r.Sessions[i].Exercises = append(r.Sessions[i].Exercises, se)
		}
		rows.Close()
	}

	r.Targets = map[string]int{}
	rows, err = db.Query(`SELECT kind, per_week FROM routine_kinds WHERE routine_id=?`, r.ID)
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

func activeRoutine(db *sql.DB) (*Routine, error) { return loadRoutine(db, `status='active'`) }
func draftRoutine(db *sql.DB) (*Routine, error)  { return loadRoutine(db, `status='draft'`) }

// routineOn is the routine that was (or is) in force on a date.
func routineOn(db *sql.DB, date string) (*Routine, error) {
	return loadRoutine(db, `status <> 'draft' AND started_on <= ?1 AND (ended_on IS NULL OR ?1 < ended_on) ORDER BY started_on DESC`, date)
}

func pastRoutines(db *sql.DB) ([]Routine, error) {
	rows, err := db.Query(`SELECT id, name, started_on, ended_on FROM routines WHERE status='archived' ORDER BY started_on DESC`)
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

func sessionByID(db *sql.DB, id int64) (*Session, error) {
	var rid int64
	if err := db.QueryRow(`SELECT routine_id FROM sessions WHERE id=?`, id).Scan(&rid); err != nil {
		return nil, err
	}
	r, err := loadRoutine(db, `id=?`, rid)
	if err != nil {
		return nil, err
	}
	for i := range r.Sessions {
		if r.Sessions[i].ID == id {
			return &r.Sessions[i], nil
		}
	}
	return nil, sql.ErrNoRows
}

// history returns every logged date for an exercise across all routines,
// oldest first. before (exclusive) limits it when not empty.
func history(db *sql.DB, exID int64, before string) ([]Logged, error) {
	q := `SELECT w.date, s.set_no, s.weight_kg, s.reps FROM sets s JOIN workouts w ON w.id = s.workout_id WHERE s.exercise_id = ?`
	args := []any{exID}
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

func lastSets(db *sql.DB, exID int64, before string) ([]SetRec, string, error) {
	h, err := history(db, exID, before)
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
	RPE         int
}

// key identifies a session across routine versions: kind and name.
func sessionKey(kind, name string) string { return kind + "|" + strings.ToLower(name) }

func workoutOn(db *sql.DB, date string, sessionID int64) (*Workout, map[int64][]SetRec, error) {
	w := &Workout{Date: date, SessionID: sessionID}
	var rpe sql.NullInt64
	err := db.QueryRow(`SELECT id, rpe FROM workouts WHERE date=? AND session_id=?`, date, sessionID).Scan(&w.ID, &rpe)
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
func saveWorkout(db *sql.DB, date string, sessionID int64, rpe int, sets map[int64][]SetRec) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`DELETE FROM sets WHERE workout_id IN (SELECT id FROM workouts WHERE date=? AND session_id=?)`, date, sessionID); err != nil {
		return err
	}
	if len(sets) == 0 {
		if _, err := tx.Exec(`DELETE FROM workouts WHERE date=? AND session_id=?`, date, sessionID); err != nil {
			return err
		}
		return tx.Commit()
	}
	var rpeVal any
	if rpe > 0 {
		rpeVal = rpe
	}
	if _, err := tx.Exec(`INSERT INTO workouts (date, session_id, rpe) VALUES (?,?,?) ON CONFLICT(date, session_id) DO UPDATE SET rpe=excluded.rpe`, date, sessionID, rpeVal); err != nil {
		return err
	}
	var wid int64
	if err := tx.QueryRow(`SELECT id FROM workouts WHERE date=? AND session_id=?`, date, sessionID).Scan(&wid); err != nil {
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
func workoutsBetween(db *sql.DB, from, to string) (map[string][]Workout, error) {
	rows, err := db.Query(`SELECT w.id, w.date, w.session_id, s.name, s.kind, coalesce(w.rpe,0) FROM workouts w JOIN sessions s ON s.id = w.session_id
		WHERE w.date BETWEEN ? AND ? ORDER BY w.date, s.position`, from, to)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string][]Workout{}
	for rows.Next() {
		var w Workout
		if err := rows.Scan(&w.ID, &w.Date, &w.SessionID, &w.SessionName, &w.Kind, &w.RPE); err != nil {
			return nil, err
		}
		out[w.Date] = append(out[w.Date], w)
	}
	return out, rows.Err()
}

// toggleDone marks a non-gym session done (or not) on a date and returns the new state.
func toggleDone(db *sql.DB, date string, sessionID int64) (bool, error) {
	res, err := db.Exec(`DELETE FROM workouts WHERE date=? AND session_id=?`, date, sessionID)
	if err != nil {
		return false, err
	}
	if n, _ := res.RowsAffected(); n > 0 {
		return false, nil
	}
	_, err = db.Exec(`INSERT INTO workouts (date, session_id) VALUES (?,?)`, date, sessionID)
	return err == nil, err
}

// --- Progress list ---

func progressList(db *sql.DB) ([]Exercise, error) {
	rows, err := db.Query(`SELECT ` + exerciseCols + ` FROM progress_exercises p JOIN exercises e ON e.id = p.exercise_id ORDER BY p.position`)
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

func progressAdd(db *sql.DB, exID int64) error {
	_, err := db.Exec(`INSERT INTO progress_exercises (exercise_id, position)
		SELECT id, (SELECT coalesce(max(position),0)+1 FROM progress_exercises) FROM exercises WHERE id=? AND kind='gym'
		ON CONFLICT(exercise_id) DO NOTHING`, exID)
	return err
}

func progressRemove(db *sql.DB, exID int64) error {
	_, err := db.Exec(`DELETE FROM progress_exercises WHERE exercise_id=?`, exID)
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
func activitiesBetween(db *sql.DB, from, to string) (map[string][]Activity, error) {
	out := map[string][]Activity{}
	rows, err := db.Query(`SELECT id, date, type, name, coalesce(moving_s,0), coalesce(load,0), coalesce(distance_m,0) FROM activities WHERE date BETWEEN ? AND ? AND type <> 'WeightTraining' ORDER BY date, id`, from, to)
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
	rows, err = db.Query(`SELECT id, date, type, name, coalesce(moving_s,0), coalesce(load,0) FROM events WHERE date BETWEEN ? AND ? AND type <> 'WeightTraining' ORDER BY date, id`, from, to)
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

// --- settings ---

func getSetting(db *sql.DB, key string) string {
	var v string
	_ = db.QueryRow(`SELECT value FROM settings WHERE key=?`, key).Scan(&v)
	return v
}

func setSetting(db *sql.DB, key, value string) error {
	if value == "" {
		_, err := db.Exec(`DELETE FROM settings WHERE key=?`, key)
		return err
	}
	_, err := db.Exec(`INSERT INTO settings (key, value) VALUES (?,?) ON CONFLICT(key) DO UPDATE SET value=excluded.value`, key, value)
	return err
}
