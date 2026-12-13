package main

import (
	"database/sql"
	"sort"
)

const dateFmt = "2006-01-02"

type Exercise struct {
	ID           int64
	Name         string
	Session      string
	Position     int
	Sets         int
	StepKg       float64
	RepTop       int
	RepAfterStep int
	MaxKg        float64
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

func scanExercises(rows *sql.Rows) ([]Exercise, error) {
	defer rows.Close()
	var out []Exercise
	for rows.Next() {
		var e Exercise
		var repTop, repAfter sql.NullInt64
		var maxKg sql.NullFloat64
		if err := rows.Scan(&e.ID, &e.Name, &e.Session, &e.Position, &e.Sets, &e.StepKg, &repTop, &repAfter, &maxKg); err != nil {
			return nil, err
		}
		e.RepTop, e.RepAfterStep, e.MaxKg = int(repTop.Int64), int(repAfter.Int64), maxKg.Float64
		out = append(out, e)
	}
	return out, rows.Err()
}

const exerciseCols = `id, name, session, position, sets, step_kg, rep_top, rep_after_step, max_kg`

func exercisesFor(db *sql.DB, session string) ([]Exercise, error) {
	rows, err := db.Query(`SELECT `+exerciseCols+` FROM exercises WHERE active=1 AND session=? ORDER BY position`, session)
	if err != nil {
		return nil, err
	}
	return scanExercises(rows)
}

// allExercises lists lower body first (legs matter most for cycling).
func allExercises(db *sql.DB) ([]Exercise, error) {
	rows, err := db.Query(`SELECT ` + exerciseCols + ` FROM exercises WHERE active=1 ORDER BY session='upper', position`)
	if err != nil {
		return nil, err
	}
	return scanExercises(rows)
}

func exerciseByID(db *sql.DB, id int64) (Exercise, error) {
	rows, err := db.Query(`SELECT `+exerciseCols+` FROM exercises WHERE id=?`, id)
	if err != nil {
		return Exercise{}, err
	}
	list, err := scanExercises(rows)
	if err != nil {
		return Exercise{}, err
	}
	if len(list) == 0 {
		return Exercise{}, sql.ErrNoRows
	}
	return list[0], nil
}

// history returns every logged date for an exercise, oldest first.
// before (YYYY-MM-DD, exclusive) limits it when not empty.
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

type Workout struct {
	ID      int64
	Date    string
	Session string
	RPE     int
}

// workoutSets returns a logged workout's sets by exercise id, or nil if none.
func workoutOn(db *sql.DB, date, session string) (*Workout, map[int64][]SetRec, error) {
	w := &Workout{Date: date, Session: session}
	var rpe sql.NullInt64
	err := db.QueryRow(`SELECT id, rpe FROM workouts WHERE date=? AND session=?`, date, session).Scan(&w.ID, &rpe)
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

// saveWorkout replaces the sets of (date, session). An empty sets map deletes it.
func saveWorkout(db *sql.DB, date, session string, rpe int, sets map[int64][]SetRec) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`DELETE FROM sets WHERE workout_id IN (SELECT id FROM workouts WHERE date=? AND session=?)`, date, session); err != nil {
		return err
	}
	if len(sets) == 0 {
		if _, err := tx.Exec(`DELETE FROM workouts WHERE date=? AND session=?`, date, session); err != nil {
			return err
		}
		return tx.Commit()
	}
	var rpeVal any
	if rpe > 0 {
		rpeVal = rpe
	}
	if _, err := tx.Exec(`INSERT INTO workouts (date, session, rpe) VALUES (?,?,?) ON CONFLICT(date, session) DO UPDATE SET rpe=excluded.rpe`, date, session, rpeVal); err != nil {
		return err
	}
	var wid int64
	if err := tx.QueryRow(`SELECT id FROM workouts WHERE date=? AND session=?`, date, session).Scan(&wid); err != nil {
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

// workoutsBetween returns date -> sessions logged, for from..to inclusive.
func workoutsBetween(db *sql.DB, from, to string) (map[string][]string, error) {
	rows, err := db.Query(`SELECT date, session FROM workouts WHERE date BETWEEN ? AND ? ORDER BY date, session='upper'`, from, to)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string][]string{}
	for rows.Next() {
		var d, s string
		if err := rows.Scan(&d, &s); err != nil {
			return nil, err
		}
		out[d] = append(out[d], s)
	}
	return out, rows.Err()
}

// habitsBetween returns date -> habit -> done, for from..to inclusive.
func habitsBetween(db *sql.DB, from, to string) (map[string]map[string]bool, error) {
	rows, err := db.Query(`SELECT date, habit FROM habits WHERE date BETWEEN ? AND ?`, from, to)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]map[string]bool{}
	for rows.Next() {
		var d, h string
		if err := rows.Scan(&d, &h); err != nil {
			return nil, err
		}
		if out[d] == nil {
			out[d] = map[string]bool{}
		}
		out[d][h] = true
	}
	return out, rows.Err()
}

// toggleHabit flips a habit for a date and returns the new state.
func toggleHabit(db *sql.DB, date, habit string) (bool, error) {
	res, err := db.Exec(`DELETE FROM habits WHERE date=? AND habit=?`, date, habit)
	if err != nil {
		return false, err
	}
	if n, _ := res.RowsAffected(); n > 0 {
		return false, nil
	}
	_, err = db.Exec(`INSERT INTO habits (date, habit) VALUES (?,?)`, date, habit)
	return err == nil, err
}

// weekPlan returns weekday (0 = Sunday) -> planned items in display order.
func weekPlan(db *sql.DB) (map[int][]string, error) {
	rows, err := db.Query(`SELECT weekday, item FROM plan`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int][]string{}
	for rows.Next() {
		var wd int
		var it string
		if err := rows.Scan(&wd, &it); err != nil {
			return nil, err
		}
		out[wd] = append(out[wd], it)
	}
	for wd := range out {
		sort.Slice(out[wd], func(i, j int) bool { return itemOrder[out[wd][i]] < itemOrder[out[wd][j]] })
	}
	return out, rows.Err()
}

var itemOrder = map[string]int{"upper": 0, "lower": 1, "physio": 2, "foam": 3, "stretch": 4}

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
