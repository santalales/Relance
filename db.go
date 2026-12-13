package main

import (
	"bytes"
	"database/sql"
	"encoding/csv"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// sqliteDriverName is set by the driver file compiled in (see driver_*.go).
func openDB(path string) (*sql.DB, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, err
	}
	dsn := "file:" + path + "?_pragma=journal_mode(WAL)&_pragma=foreign_keys(1)&_pragma=busy_timeout(5000)&_pragma=synchronous(NORMAL)"
	db, err := sql.Open(sqliteDriverName, dsn)
	if err != nil {
		return nil, err
	}
	// One writer is plenty for a personal app and avoids SQLITE_BUSY.
	db.SetMaxOpenConns(1)
	return db, db.Ping()
}

const schema = `
CREATE TABLE IF NOT EXISTS exercises (
  id             INTEGER PRIMARY KEY,
  name           TEXT NOT NULL UNIQUE,
  session        TEXT NOT NULL CHECK (session IN ('upper','lower')),
  position       INTEGER NOT NULL,
  sets           INTEGER NOT NULL DEFAULT 3,
  step_kg        REAL NOT NULL DEFAULT 2.5,
  rep_top        INTEGER,          -- build reps to this before adding weight
  rep_after_step INTEGER,          -- reps to restart at after a weight step
  max_kg         REAL,             -- never suggest more than this
  active         INTEGER NOT NULL DEFAULT 1
);
CREATE TABLE IF NOT EXISTS workouts (
  id      INTEGER PRIMARY KEY,
  date    TEXT NOT NULL,            -- YYYY-MM-DD, local
  session TEXT NOT NULL CHECK (session IN ('upper','lower')),
  rpe     INTEGER,
  UNIQUE (date, session)
);
CREATE TABLE IF NOT EXISTS sets (
  id          INTEGER PRIMARY KEY,
  workout_id  INTEGER NOT NULL REFERENCES workouts(id) ON DELETE CASCADE,
  exercise_id INTEGER NOT NULL REFERENCES exercises(id),
  set_no      INTEGER NOT NULL,
  weight_kg   REAL NOT NULL,
  reps        INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS sets_by_exercise ON sets(exercise_id);
CREATE TABLE IF NOT EXISTS habits (
  date  TEXT NOT NULL,
  habit TEXT NOT NULL CHECK (habit IN ('physio','foam','stretch')),
  PRIMARY KEY (date, habit)
);
-- The weekly plan: which items are planned on which weekday (0 = Sunday).
CREATE TABLE IF NOT EXISTS plan (
  weekday INTEGER NOT NULL CHECK (weekday BETWEEN 0 AND 6),
  item    TEXT NOT NULL CHECK (item IN ('upper','lower','physio','foam','stretch')),
  PRIMARY KEY (weekday, item)
);
-- Cache of intervals.icu activities and planned workouts.
CREATE TABLE IF NOT EXISTS activities (
  id         TEXT PRIMARY KEY,
  date       TEXT NOT NULL,
  type       TEXT NOT NULL,
  name       TEXT NOT NULL,
  moving_s   INTEGER,
  load       INTEGER,
  distance_m REAL
);
CREATE INDEX IF NOT EXISTS activities_by_date ON activities(date);
CREATE TABLE IF NOT EXISTS events (
  id         TEXT PRIMARY KEY,
  date       TEXT NOT NULL,
  type       TEXT NOT NULL,
  name       TEXT NOT NULL,
  moving_s   INTEGER,
  load       INTEGER
);
CREATE INDEX IF NOT EXISTS events_by_date ON events(date);
CREATE TABLE IF NOT EXISTS meta (
  key   TEXT PRIMARY KEY,
  value TEXT NOT NULL
);
`

func migrate(db *sql.DB) error {
	_, err := db.Exec(schema)
	return err
}

type seedExercise struct {
	name, session string
	step          float64
	repTop        int
	repAfter      int
	maxKg         float64
}

// Roy's current programme (Dec 2026). Edit in the app's database later.
var defaultExercises = []seedExercise{
	{name: "Chest-supported Row", session: "upper", step: 2.5},
	{name: "Pull-up", session: "upper", step: 2.5},
	{name: "Incline Dumbbell Press", session: "upper", step: 2},
	{name: "Seated Dumbbell Shoulder Press", session: "upper", step: 2},
	{name: "Reverse Cable Fly", session: "upper", step: 1.25},
	{name: "Pallof press", session: "upper", step: 1.25},
	{name: "Front Squat", session: "lower", step: 2.5, repTop: 6, repAfter: 4, maxKg: 80},
	{name: "Single-Leg Leg Press", session: "lower", step: 2.5},
	{name: "Calf Raise", session: "lower", step: 2.5},
	{name: "Cable Hip Flexion", session: "lower", step: 1.25},
}

// Gym and physio are separate items: physio is ticked on its own.
var defaultPlan = map[int][]string{
	0: {"upper", "physio", "stretch"}, // Sun
	1: {"foam"},                       // Mon
	2: {"lower", "physio"},            // Tue
	3: {"physio", "foam"},             // Wed
	4: {"stretch"},                    // Thu
	5: {"foam"},                       // Fri
	6: {"foam"},                       // Sat
}

func nullInt(v int) any {
	if v == 0 {
		return nil
	}
	return v
}

func nullFloat(v float64) any {
	if v == 0 {
		return nil
	}
	return v
}

// seed fills an empty database with the programme, the weekly plan and
// the sessions logged so far.
func seed(db *sql.DB) error {
	var n int
	if err := db.QueryRow(`SELECT count(*) FROM exercises`).Scan(&n); err != nil {
		return err
	}
	if n == 0 {
		pos := map[string]int{}
		for _, e := range defaultExercises {
			pos[e.session]++
			if _, err := db.Exec(`INSERT INTO exercises (name, session, position, step_kg, rep_top, rep_after_step, max_kg) VALUES (?,?,?,?,?,?,?)`,
				e.name, e.session, pos[e.session], e.step, nullInt(e.repTop), nullInt(e.repAfter), nullFloat(e.maxKg)); err != nil {
				return err
			}
		}
	}
	if err := db.QueryRow(`SELECT count(*) FROM plan`).Scan(&n); err != nil {
		return err
	}
	if n == 0 {
		for wd, items := range defaultPlan {
			for _, it := range items {
				if _, err := db.Exec(`INSERT INTO plan (weekday, item) VALUES (?,?)`, wd, it); err != nil {
					return err
				}
			}
		}
	}
	if err := db.QueryRow(`SELECT count(*) FROM workouts`).Scan(&n); err != nil {
		return err
	}
	if n == 0 {
		if _, err := importCSV(db, seedCSV); err != nil {
			return fmt.Errorf("seed history: %w", err)
		}
	}
	return nil
}

// importCSV loads rows of date,session,exercise,set,weight_kg,reps,session_rpe.
// A workout (date + session) that already exists is left untouched.
func importCSV(db *sql.DB, data []byte) (int, error) {
	r := csv.NewReader(bytes.NewReader(data))
	r.FieldsPerRecord = -1
	header, err := r.Read()
	if err != nil {
		return 0, err
	}
	col := map[string]int{}
	for i, h := range header {
		col[strings.TrimSpace(strings.ToLower(h))] = i
	}
	for _, need := range []string{"date", "session", "exercise", "set", "weight_kg", "reps"} {
		if _, ok := col[need]; !ok {
			return 0, fmt.Errorf("missing column %q", need)
		}
	}
	get := func(rec []string, name string) string {
		i, ok := col[name]
		if !ok || i >= len(rec) {
			return ""
		}
		return strings.TrimSpace(rec[i])
	}

	tx, err := db.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()

	workoutIDs := map[string]int64{}
	skip := map[string]bool{}
	count := 0
	for {
		rec, err := r.Read()
		if err == io.EOF {
			break
		}
		if err != nil {
			return 0, err
		}
		date, session := get(rec, "date"), strings.ToLower(get(rec, "session"))
		key := date + "|" + session
		if skip[key] {
			continue
		}
		wid, ok := workoutIDs[key]
		if !ok {
			var existing int64
			err := tx.QueryRow(`SELECT id FROM workouts WHERE date=? AND session=?`, date, session).Scan(&existing)
			if err == nil {
				skip[key] = true
				continue
			}
			if err != sql.ErrNoRows {
				return 0, err
			}
			var rpe any
			if v, err := strconv.Atoi(get(rec, "session_rpe")); err == nil {
				rpe = v
			}
			res, err := tx.Exec(`INSERT INTO workouts (date, session, rpe) VALUES (?,?,?)`, date, session, rpe)
			if err != nil {
				return 0, err
			}
			wid, _ = res.LastInsertId()
			workoutIDs[key] = wid
		}
		var exID int64
		if err := tx.QueryRow(`SELECT id FROM exercises WHERE name=?`, get(rec, "exercise")).Scan(&exID); err != nil {
			return 0, fmt.Errorf("unknown exercise %q", get(rec, "exercise"))
		}
		setNo, _ := strconv.Atoi(get(rec, "set"))
		kg, _ := strconv.ParseFloat(strings.Replace(get(rec, "weight_kg"), ",", ".", 1), 64)
		reps, _ := strconv.Atoi(get(rec, "reps"))
		if _, err := tx.Exec(`INSERT INTO sets (workout_id, exercise_id, set_no, weight_kg, reps) VALUES (?,?,?,?,?)`, wid, exID, setNo, kg, reps); err != nil {
			return 0, err
		}
		count++
	}
	return count, tx.Commit()
}
