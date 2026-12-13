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

func openDB(path string) (*sql.DB, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, err
	}
	dsn := "file:" + path + "?_pragma=journal_mode(WAL)&_pragma=foreign_keys(1)&_pragma=busy_timeout(5000)&_pragma=synchronous(NORMAL)"
	db, err := sql.Open(sqliteDriverName, dsn)
	if err != nil {
		return nil, err
	}
	// One connection is plenty for a personal app and avoids SQLITE_BUSY.
	db.SetMaxOpenConns(1)
	return db, db.Ping()
}

// migrations run in order; PRAGMA user_version records how many have run.
// Never edit a released migration: add a new one.
var migrations = []string{
	// 1: exercise library, versioned routines, logs, intervals.icu cache, settings.
	`
CREATE TABLE exercises (
  id            INTEGER PRIMARY KEY,
  name          TEXT NOT NULL UNIQUE COLLATE NOCASE,
  muscle        TEXT NOT NULL,                 -- main muscle targeted
  step_kg       REAL NOT NULL DEFAULT 2.5,     -- weight added when a target is met
  custom        INTEGER NOT NULL DEFAULT 0,
  hide_progress INTEGER NOT NULL DEFAULT 0     -- left out of the Progress picker
);

-- A routine is never edited once it has been used: changes go into a draft
-- copy, which becomes active from a date while the old one is archived.
-- Logged workouts point at the session they were done under, so history
-- from every routine version is kept.
CREATE TABLE routines (
  id         INTEGER PRIMARY KEY,
  name       TEXT NOT NULL,
  status     TEXT NOT NULL CHECK (status IN ('draft','active','archived')),
  started_on TEXT,                              -- inclusive, YYYY-MM-DD
  ended_on   TEXT                               -- exclusive; NULL while active
);
CREATE UNIQUE INDEX one_draft_one_active ON routines(status) WHERE status IN ('draft','active');

CREATE TABLE sessions (
  id         INTEGER PRIMARY KEY,
  routine_id INTEGER NOT NULL REFERENCES routines(id) ON DELETE CASCADE,
  name       TEXT NOT NULL,
  position   INTEGER NOT NULL,
  per_week   INTEGER NOT NULL DEFAULT 1,
  days       TEXT NOT NULL DEFAULT ''           -- planned weekdays, "0,2" (0 = Sunday)
);
CREATE TABLE session_exercises (
  id          INTEGER PRIMARY KEY,
  session_id  INTEGER NOT NULL REFERENCES sessions(id) ON DELETE CASCADE,
  exercise_id INTEGER NOT NULL REFERENCES exercises(id),
  position    INTEGER NOT NULL,
  sets        INTEGER NOT NULL DEFAULT 3,
  reps        INTEGER NOT NULL DEFAULT 8,       -- target reps per set
  max_kg      REAL                              -- never suggest more
);

CREATE TABLE recovery_items (
  id   INTEGER PRIMARY KEY,
  name TEXT NOT NULL UNIQUE COLLATE NOCASE
);
CREATE TABLE routine_recovery (
  id         INTEGER PRIMARY KEY,
  routine_id INTEGER NOT NULL REFERENCES routines(id) ON DELETE CASCADE,
  item_id    INTEGER NOT NULL REFERENCES recovery_items(id),
  position   INTEGER NOT NULL,
  per_week   INTEGER NOT NULL DEFAULT 1,
  days       TEXT NOT NULL DEFAULT '',
  UNIQUE (routine_id, item_id)
);

CREATE TABLE workouts (
  id         INTEGER PRIMARY KEY,
  date       TEXT NOT NULL,
  session_id INTEGER NOT NULL REFERENCES sessions(id),
  rpe        INTEGER,
  UNIQUE (date, session_id)
);
CREATE TABLE sets (
  id          INTEGER PRIMARY KEY,
  workout_id  INTEGER NOT NULL REFERENCES workouts(id) ON DELETE CASCADE,
  exercise_id INTEGER NOT NULL REFERENCES exercises(id),
  set_no      INTEGER NOT NULL,
  weight_kg   REAL NOT NULL,
  reps        INTEGER NOT NULL
);
CREATE INDEX sets_by_exercise ON sets(exercise_id);

CREATE TABLE recovery_log (
  date    TEXT NOT NULL,
  item_id INTEGER NOT NULL REFERENCES recovery_items(id),
  PRIMARY KEY (date, item_id)
);

CREATE TABLE activities (
  id TEXT PRIMARY KEY, date TEXT NOT NULL, type TEXT NOT NULL, name TEXT NOT NULL,
  moving_s INTEGER, load INTEGER, distance_m REAL
);
CREATE INDEX activities_by_date ON activities(date);
CREATE TABLE events (
  id TEXT PRIMARY KEY, date TEXT NOT NULL, type TEXT NOT NULL, name TEXT NOT NULL,
  moving_s INTEGER, load INTEGER
);
CREATE INDEX events_by_date ON events(date);

CREATE TABLE settings (key TEXT PRIMARY KEY, value TEXT NOT NULL);
`,
}

func migrate(db *sql.DB) error {
	var v int
	if err := db.QueryRow(`PRAGMA user_version`).Scan(&v); err != nil {
		return err
	}
	for i := v; i < len(migrations); i++ {
		tx, err := db.Begin()
		if err != nil {
			return err
		}
		if _, err := tx.Exec(migrations[i]); err != nil {
			tx.Rollback()
			return fmt.Errorf("migration %d: %w", i+1, err)
		}
		if _, err := tx.Exec(fmt.Sprintf(`PRAGMA user_version = %d`, i+1)); err != nil {
			tx.Rollback()
			return err
		}
		if err := tx.Commit(); err != nil {
			return err
		}
	}
	return nil
}

// Main muscle groups, in the order the app lists them (legs first).
var muscles = []string{"Quads", "Hamstrings", "Glutes", "Calves", "Hip flexors", "Core", "Back", "Chest", "Shoulders", "Biceps", "Triceps"}

type libExercise struct {
	name, muscle string
	step         float64
}

// The starting exercise library. Users add their own from the picker.
var library = []libExercise{
	{"Front Squat", "Quads", 2.5}, {"Back Squat", "Quads", 2.5}, {"Goblet Squat", "Quads", 2},
	{"Leg Press", "Quads", 5}, {"Single-Leg Leg Press", "Quads", 2.5}, {"Bulgarian Split Squat", "Quads", 2},
	{"Leg Extension", "Quads", 2.5}, {"Step-up", "Quads", 2}, {"Walking Lunge", "Quads", 2},
	{"Romanian Deadlift", "Hamstrings", 2.5}, {"Single-Leg Romanian Deadlift", "Hamstrings", 2},
	{"Lying Leg Curl", "Hamstrings", 2.5}, {"Seated Leg Curl", "Hamstrings", 2.5}, {"Nordic Curl", "Hamstrings", 0},
	{"Hip Thrust", "Glutes", 2.5}, {"Glute Bridge", "Glutes", 2.5}, {"Deadlift", "Glutes", 2.5},
	{"Cable Kickback", "Glutes", 1.25}, {"Hip Abduction Machine", "Glutes", 2.5},
	{"Calf Raise", "Calves", 2.5}, {"Seated Calf Raise", "Calves", 2.5},
	{"Cable Hip Flexion", "Hip flexors", 1.25}, {"Hanging Knee Raise", "Hip flexors", 0},
	{"Pallof press", "Core", 1.25}, {"Dead Bug", "Core", 0}, {"Ab Wheel Rollout", "Core", 0},
	{"Cable Crunch", "Core", 2.5}, {"Back Extension", "Core", 2.5},
	{"Chest-supported Row", "Back", 2.5}, {"Pull-up", "Back", 2.5}, {"Lat Pulldown", "Back", 2.5},
	{"Seated Cable Row", "Back", 2.5}, {"One-arm Dumbbell Row", "Back", 2},
	{"Bench Press", "Chest", 2.5}, {"Incline Dumbbell Press", "Chest", 2}, {"Dumbbell Bench Press", "Chest", 2},
	{"Push-up", "Chest", 0}, {"Cable Fly", "Chest", 1.25},
	{"Seated Dumbbell Shoulder Press", "Shoulders", 2}, {"Overhead Press", "Shoulders", 2.5},
	{"Lateral Raise", "Shoulders", 1}, {"Reverse Cable Fly", "Shoulders", 1.25}, {"Face Pull", "Shoulders", 1.25},
	{"Dumbbell Curl", "Biceps", 1}, {"Barbell Curl", "Biceps", 2.5}, {"Hammer Curl", "Biceps", 1},
	{"Triceps Pushdown", "Triceps", 1.25}, {"Overhead Triceps Extension", "Triceps", 2}, {"Dip", "Triceps", 2.5},
}

type seedSE struct {
	name  string
	reps  int
	maxKg float64
}

// Roy's routine as of December 2026 (from his Weekly Training Schedule sheet).
var seedSessions = []struct {
	name      string
	days      string
	exercises []seedSE
}{
	{"Upper body", "0", []seedSE{{"Chest-supported Row", 8, 0}, {"Pull-up", 6, 0}, {"Incline Dumbbell Press", 8, 0},
		{"Seated Dumbbell Shoulder Press", 10, 0}, {"Reverse Cable Fly", 12, 0}, {"Pallof press", 10, 0}}},
	{"Lower body", "2", []seedSE{{"Front Squat", 6, 80}, {"Single-Leg Leg Press", 8, 0}, {"Calf Raise", 15, 0}, {"Cable Hip Flexion", 8, 0}}},
}

var seedRecovery = []struct {
	name    string
	perWeek int
	days    string
}{
	{"Physio", 3, "0,2,3"},
	{"Foam roller", 4, "1,3,5,6"},
	{"Stretch", 2, "0,4"},
}

// seed fills an empty database: the exercise library, Roy's current routine
// and the sessions he has logged so far.
func seed(db *sql.DB) error {
	var n int
	if err := db.QueryRow(`SELECT count(*) FROM exercises`).Scan(&n); err != nil || n > 0 {
		return err
	}
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	exID := map[string]int64{}
	for _, e := range library {
		res, err := tx.Exec(`INSERT INTO exercises (name, muscle, step_kg) VALUES (?,?,?)`, e.name, e.muscle, e.step)
		if err != nil {
			return err
		}
		exID[e.name], _ = res.LastInsertId()
	}
	res, err := tx.Exec(`INSERT INTO routines (name, status, started_on) VALUES ('Upper / Lower', 'active', '2026-12-01')`)
	if err != nil {
		return err
	}
	rid, _ := res.LastInsertId()
	for i, s := range seedSessions {
		res, err := tx.Exec(`INSERT INTO sessions (routine_id, name, position, per_week, days) VALUES (?,?,?,1,?)`, rid, s.name, i+1, s.days)
		if err != nil {
			return err
		}
		sid, _ := res.LastInsertId()
		for j, e := range s.exercises {
			if _, err := tx.Exec(`INSERT INTO session_exercises (session_id, exercise_id, position, sets, reps, max_kg) VALUES (?,?,?,3,?,?)`,
				sid, exID[e.name], j+1, e.reps, nullFloat(e.maxKg)); err != nil {
				return err
			}
		}
	}
	for i, r := range seedRecovery {
		res, err := tx.Exec(`INSERT INTO recovery_items (name) VALUES (?)`, r.name)
		if err != nil {
			return err
		}
		iid, _ := res.LastInsertId()
		if _, err := tx.Exec(`INSERT INTO routine_recovery (routine_id, item_id, position, per_week, days) VALUES (?,?,?,?,?)`, rid, iid, i+1, r.perWeek, r.days); err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	if _, err := importCSV(db, seedCSV); err != nil {
		return fmt.Errorf("seed history: %w", err)
	}
	return nil
}

func nullFloat(v float64) any {
	if v == 0 {
		return nil
	}
	return v
}

// importCSV loads rows of date,session,exercise,set,weight_kg,reps,session_rpe.
// "session" is matched to a session of the routine in force on that date
// ("Upper" matches "Upper body"). Workouts that already exist are skipped.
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
		date, session := get(rec, "date"), get(rec, "session")
		key := date + "|" + strings.ToLower(session)
		if skip[key] {
			continue
		}
		wid, ok := workoutIDs[key]
		if !ok {
			var sid int64
			err := tx.QueryRow(`SELECT s.id FROM sessions s JOIN routines r ON r.id = s.routine_id
				WHERE r.status <> 'draft' AND r.started_on <= ?1 AND (r.ended_on IS NULL OR ?1 < r.ended_on)
				AND lower(s.name) LIKE lower(?2) || '%' ORDER BY s.position LIMIT 1`, date, session).Scan(&sid)
			if err != nil {
				return 0, fmt.Errorf("%s: no session %q in the routine for that date", date, session)
			}
			var existing int64
			if err := tx.QueryRow(`SELECT id FROM workouts WHERE date=? AND session_id=?`, date, sid).Scan(&existing); err == nil {
				skip[key] = true
				continue
			}
			var rpe any
			if v, err := strconv.Atoi(get(rec, "session_rpe")); err == nil {
				rpe = v
			}
			res, err := tx.Exec(`INSERT INTO workouts (date, session_id, rpe) VALUES (?,?,?)`, date, sid, rpe)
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
		kgv, _ := strconv.ParseFloat(strings.Replace(get(rec, "weight_kg"), ",", ".", 1), 64)
		reps, _ := strconv.Atoi(get(rec, "reps"))
		if _, err := tx.Exec(`INSERT INTO sets (workout_id, exercise_id, set_no, weight_kg, reps) VALUES (?,?,?,?,?)`, wid, exID, setNo, kgv, reps); err != nil {
			return 0, err
		}
		count++
	}
	return count, tx.Commit()
}
