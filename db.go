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
// Once the app is deployed, never edit a released migration: add a new one.
var migrations = []string{
	// 1: exercise library, versioned routines, logs, progress list,
	// intervals.icu cache, settings.
	`
-- One library for every kind of exercise. Strength exercises have a main
-- muscle and a weight step; mobility (including physio), stretch and
-- foam-roller exercises are just names.
CREATE TABLE exercises (
  id      INTEGER PRIMARY KEY,
  name    TEXT NOT NULL,
  kind    TEXT NOT NULL CHECK (kind IN ('gym','mobility','stretch','foam')),
  muscle  TEXT NOT NULL DEFAULT '',
  step_kg REAL NOT NULL DEFAULT 2.5,
  custom  INTEGER NOT NULL DEFAULT 0
);
CREATE UNIQUE INDEX exercises_name_kind ON exercises(name COLLATE NOCASE, kind);

-- A routine is never changed once it has been used: edits go into a draft
-- copy, which becomes active from a date while the old one is archived.
-- Everything logged points at the session it was done under, so history
-- from every routine version is kept.
CREATE TABLE routines (
  id         INTEGER PRIMARY KEY,
  name       TEXT NOT NULL,
  status     TEXT NOT NULL CHECK (status IN ('draft','active','archived')),
  started_on TEXT,                              -- inclusive, YYYY-MM-DD
  ended_on   TEXT                               -- exclusive; NULL while active
);
CREATE UNIQUE INDEX one_draft_one_active ON routines(status) WHERE status IN ('draft','active');

-- A session is a list of exercises of one kind: a gym workout, a mobility
-- or physio routine, a stretch routine... scheduled N times a week or on days.
CREATE TABLE sessions (
  id         INTEGER PRIMARY KEY,
  routine_id INTEGER NOT NULL REFERENCES routines(id) ON DELETE CASCADE,
  kind       TEXT NOT NULL CHECK (kind IN ('gym','mobility','stretch','foam')),
  name       TEXT NOT NULL,
  position   INTEGER NOT NULL,
  schedule   TEXT NOT NULL DEFAULT 'week' CHECK (schedule IN ('week','days')),
  per_week   INTEGER NOT NULL DEFAULT 1,
  days       TEXT NOT NULL DEFAULT ''           -- "0,2" (0 = Sunday) when schedule = 'days'
);
CREATE TABLE session_exercises (
  id          INTEGER PRIMARY KEY,
  session_id  INTEGER NOT NULL REFERENCES sessions(id) ON DELETE CASCADE,
  exercise_id INTEGER NOT NULL REFERENCES exercises(id),
  position    INTEGER NOT NULL,
  sets        INTEGER NOT NULL DEFAULT 3,       -- gym
  reps        INTEGER NOT NULL DEFAULT 8,       -- gym: target reps per set
  max_kg      REAL,                             -- gym: never suggest more
  dose        TEXT NOT NULL DEFAULT ''          -- other kinds: "3 x 12", "90 s each side"
);

-- A gym workout has sets; any other session done on a date is a workout without sets.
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

-- How many times a week the routine asks for each type (gym, mobility...).
CREATE TABLE routine_kinds (
  routine_id INTEGER NOT NULL REFERENCES routines(id) ON DELETE CASCADE,
  kind       TEXT NOT NULL CHECK (kind IN ('gym','mobility','stretch','foam')),
  per_week   INTEGER NOT NULL DEFAULT 0,
  PRIMARY KEY (routine_id, kind)
);

-- Exercises shown in Progress, in order.
CREATE TABLE progress_exercises (
  exercise_id INTEGER PRIMARY KEY REFERENCES exercises(id),
  position    INTEGER NOT NULL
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
	// 2: user accounts. Every routine, workout, Progress list, intervals.icu
	// cache and setting belongs to a user; what existed before is user 1's
	// (the first account to sign up). The built-in exercise library stays
	// shared (user_id NULL); exercises a user adds are theirs. user_id
	// columns have no foreign key so rows can belong to user 1 before that
	// account exists; the code checks ownership on every query.
	`
CREATE TABLE users (
  id         INTEGER PRIMARY KEY,
  name       TEXT NOT NULL,
  pass_hash  TEXT NOT NULL,
  created_at TEXT NOT NULL
);
CREATE UNIQUE INDEX users_name ON users(name COLLATE NOCASE);
-- Signed-in devices: the cookie holds a random token, this table its SHA-256.
CREATE TABLE logins (
  token_hash TEXT PRIMARY KEY,
  user_id    INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  expires_at TEXT NOT NULL
);

ALTER TABLE exercises ADD COLUMN user_id INTEGER;
UPDATE exercises SET user_id = 1 WHERE custom = 1;
DROP INDEX exercises_name_kind;
CREATE UNIQUE INDEX exercises_name_kind ON exercises(coalesce(user_id, 0), name COLLATE NOCASE, kind);

ALTER TABLE routines ADD COLUMN user_id INTEGER NOT NULL DEFAULT 0;
UPDATE routines SET user_id = 1;
DROP INDEX one_draft_one_active;
CREATE UNIQUE INDEX one_draft_one_active ON routines(user_id, status) WHERE status IN ('draft','active');

ALTER TABLE workouts ADD COLUMN user_id INTEGER NOT NULL DEFAULT 0;
UPDATE workouts SET user_id = 1;
CREATE INDEX workouts_by_user_date ON workouts(user_id, date);

CREATE TABLE progress_exercises_new (
  user_id     INTEGER NOT NULL,
  exercise_id INTEGER NOT NULL REFERENCES exercises(id),
  position    INTEGER NOT NULL,
  PRIMARY KEY (user_id, exercise_id)
);
INSERT INTO progress_exercises_new SELECT 1, exercise_id, position FROM progress_exercises;
DROP TABLE progress_exercises;
ALTER TABLE progress_exercises_new RENAME TO progress_exercises;

CREATE TABLE activities_new (
  user_id INTEGER NOT NULL, id TEXT NOT NULL, date TEXT NOT NULL, type TEXT NOT NULL, name TEXT NOT NULL,
  moving_s INTEGER, load INTEGER, distance_m REAL,
  PRIMARY KEY (user_id, id)
);
INSERT INTO activities_new SELECT 1, id, date, type, name, moving_s, load, distance_m FROM activities;
DROP TABLE activities;
ALTER TABLE activities_new RENAME TO activities;
CREATE INDEX activities_by_date ON activities(user_id, date);

CREATE TABLE events_new (
  user_id INTEGER NOT NULL, id TEXT NOT NULL, date TEXT NOT NULL, type TEXT NOT NULL, name TEXT NOT NULL,
  moving_s INTEGER, load INTEGER,
  PRIMARY KEY (user_id, id)
);
INSERT INTO events_new SELECT 1, id, date, type, name, moving_s, load FROM events;
DROP TABLE events;
ALTER TABLE events_new RENAME TO events;
CREATE INDEX events_by_date ON events(user_id, date);

CREATE TABLE settings_new (
  user_id INTEGER NOT NULL, key TEXT NOT NULL, value TEXT NOT NULL,
  PRIMARY KEY (user_id, key)
);
INSERT INTO settings_new SELECT 1, key, value FROM settings;
DROP TABLE settings;
ALTER TABLE settings_new RENAME TO settings;
`,
}

// ownerID is the account that owns the data from before accounts existed
// (and the seeded routine): the first one to sign up. It alone can
// download the whole database.
const ownerID = 1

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

// Kinds of session, in the order the app shows them.
var kinds = []struct{ Key, Label, Single string }{
	{"gym", "Gym", "workout"},
	{"mobility", "Mobility", "mobility routine"},
	{"stretch", "Stretching", "stretch routine"},
	{"foam", "Foam rolling", "foam roller routine"},
}

func kindLabel(k string) string {
	for _, x := range kinds {
		if x.Key == k {
			return x.Label
		}
	}
	return k
}

func validKind(k string) bool {
	for _, x := range kinds {
		if x.Key == k {
			return true
		}
	}
	return false
}

// Main muscle groups for strength exercises (legs first), and the broader
// categories the Progress search filters by.
var muscles = []string{"Quads", "Hamstrings", "Glutes", "Calves", "Hip flexors", "Core", "Back", "Chest", "Shoulders", "Biceps", "Triceps"}

var categories = []struct {
	Key, Label string
	Muscles    []string
}{
	{"legs", "Legs", []string{"Quads", "Hamstrings", "Glutes", "Calves", "Hip flexors"}},
	{"chest", "Chest", []string{"Chest"}},
	{"shoulders", "Shoulders", []string{"Shoulders"}},
	{"back", "Back", []string{"Back"}},
	{"arms", "Arms", []string{"Biceps", "Triceps"}},
	{"core", "Core", []string{"Core"}},
}

func categoryOf(muscle string) string {
	for _, c := range categories {
		for _, m := range c.Muscles {
			if m == muscle {
				return c.Key
			}
		}
	}
	return ""
}

type libExercise struct {
	name, muscle string
	step         float64
}

// The starting strength library. Users add their own from the editor.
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
	{"Overhead Press", "Shoulders", 2.5}, {"Seated Dumbbell Shoulder Press", "Shoulders", 2},
	{"Lateral Raise", "Shoulders", 1}, {"Reverse Cable Fly", "Shoulders", 1.25}, {"Face Pull", "Shoulders", 1.25},
	{"Dumbbell Curl", "Biceps", 1}, {"Barbell Curl", "Biceps", 2.5}, {"Hammer Curl", "Biceps", 1},
	{"Triceps Pushdown", "Triceps", 1.25}, {"Overhead Triceps Extension", "Triceps", 2}, {"Dip", "Triceps", 2.5},
}

// Starting libraries for the other kinds (names only).
var otherLibrary = map[string][]string{
	"mobility": {"Crab walk with band", "Single-leg Romanian Deadlift", "Stability-Ball Back Extension", "Kneeling side-plank leg raise",
		"Bird dog", "Dead bug", "Clamshell", "Glute bridge", "McGill curl-up", "Side plank", "Single-leg balance",
		"Cat-cow", "90/90 hip switch", "World's greatest stretch", "Thoracic extension on foam roller",
		"Ankle dorsiflexion rock", "Hip CARs", "Deep squat hold", "Thread the needle"},
	"stretch": {"Couch Stretch / Hip Flexor + Quad", "Seated Single-Leg Hamstring Stretch", "Adductor Rock-Back Stretch",
		"Figure-4 Glute Stretch", "Open-Book Thoracic Rotation", "Calf stretch", "Pigeon pose", "Child's pose", "Doorway pec stretch"},
	"foam": {"Quads", "Hamstrings", "Glutes", "Calves", "Outer thigh (IT band)", "Adductors", "Upper back", "Lats"},
}

// Shown in Progress until the user picks their own.
var defaultProgress = []string{"Bench Press", "Deadlift", "Back Squat", "Overhead Press", "Pull-up"}

type seedItem struct {
	name  string
	reps  int
	maxKg float64
	dose  string
}

// Roy's routine as of December 2026 (from his Weekly Training Schedule sheet).
var seedSessions = []struct {
	kind, name, days string
	items            []seedItem
}{
	{"gym", "Upper body", "0", []seedItem{{"Chest-supported Row", 8, 0, ""}, {"Pull-up", 6, 0, ""}, {"Incline Dumbbell Press", 8, 0, ""},
		{"Seated Dumbbell Shoulder Press", 10, 0, ""}, {"Reverse Cable Fly", 12, 0, ""}, {"Pallof press", 10, 0, ""}}},
	{"gym", "Lower body", "2", []seedItem{{"Front Squat", 6, 80, ""}, {"Single-Leg Leg Press", 8, 0, ""}, {"Calf Raise", 15, 0, ""}, {"Cable Hip Flexion", 8, 0, ""}}},
	{"mobility", "Physio", "0,2,3", []seedItem{{"Crab walk with band", 0, 0, "3 × 20"}, {"Single-leg Romanian Deadlift", 0, 0, "3 × 12"},
		{"Stability-Ball Back Extension", 0, 0, "3 × 12"}, {"Kneeling side-plank leg raise", 0, 0, "3 × 8"}}},
	{"stretch", "Stretch", "0,4", []seedItem{{"Couch Stretch / Hip Flexor + Quad", 0, 0, "90 s each side"}, {"Seated Single-Leg Hamstring Stretch", 0, 0, "90 s each side"},
		{"Adductor Rock-Back Stretch", 0, 0, "90 s each side"}, {"Figure-4 Glute Stretch", 0, 0, "90 s each side"}, {"Open-Book Thoracic Rotation", 0, 0, "90 s each side"}}},
	{"foam", "Foam roller", "1,3,5,6", nil},
}

// seed fills an empty database: the shared exercise libraries, and for the
// owner (user 1, the first account) the default Progress list, Roy's
// current routine and the sessions logged so far.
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
	exID := map[string]int64{} // kind|name
	for _, e := range library {
		res, err := tx.Exec(`INSERT INTO exercises (name, kind, muscle, step_kg) VALUES (?,'gym',?,?)`, e.name, e.muscle, e.step)
		if err != nil {
			return err
		}
		exID["gym|"+e.name], _ = res.LastInsertId()
	}
	for kind, names := range otherLibrary {
		for _, name := range names {
			res, err := tx.Exec(`INSERT INTO exercises (name, kind, step_kg) VALUES (?,?,0)`, name, kind)
			if err != nil {
				return err
			}
			exID[kind+"|"+name], _ = res.LastInsertId()
		}
	}
	for i, name := range defaultProgress {
		if _, err := tx.Exec(`INSERT INTO progress_exercises (user_id, exercise_id, position) VALUES (?,?,?)`, ownerID, exID["gym|"+name], i+1); err != nil {
			return err
		}
	}
	res, err := tx.Exec(`INSERT INTO routines (user_id, name, status, started_on) VALUES (?, 'Upper / Lower', 'active', '2026-12-01')`, ownerID)
	if err != nil {
		return err
	}
	rid, _ := res.LastInsertId()
	for kind, n := range map[string]int{"gym": 2, "mobility": 3, "stretch": 2, "foam": 4} {
		if _, err := tx.Exec(`INSERT INTO routine_kinds (routine_id, kind, per_week) VALUES (?,?,?)`, rid, kind, n); err != nil {
			return err
		}
	}
	for i, s := range seedSessions {
		res, err := tx.Exec(`INSERT INTO sessions (routine_id, kind, name, position, schedule, per_week, days) VALUES (?,?,?,?,'days',?,?)`,
			rid, s.kind, s.name, i+1, len(parseDays(s.days)), s.days)
		if err != nil {
			return err
		}
		sid, _ := res.LastInsertId()
		for j, it := range s.items {
			id := exID[s.kind+"|"+it.name]
			if id == 0 {
				return fmt.Errorf("seed: unknown %s exercise %q", s.kind, it.name)
			}
			if _, err := tx.Exec(`INSERT INTO session_exercises (session_id, exercise_id, position, sets, reps, max_kg, dose) VALUES (?,?,?,3,?,?,?)`,
				sid, id, j+1, it.reps, nullFloat(it.maxKg), it.dose); err != nil {
				return err
			}
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	if _, err := importCSV(db, ownerID, seedCSV); err != nil {
		return fmt.Errorf("seed history: %w", err)
	}
	return nil
}

// setupUser gives a new account the default Progress list.
func setupUser(db *sql.DB, uid int64) error {
	var n int
	if err := db.QueryRow(`SELECT count(*) FROM progress_exercises WHERE user_id=?`, uid).Scan(&n); err != nil || n > 0 {
		return err
	}
	for i, name := range defaultProgress {
		if _, err := db.Exec(`INSERT INTO progress_exercises (user_id, exercise_id, position)
			SELECT ?, id, ? FROM exercises WHERE kind='gym' AND user_id IS NULL AND name=?`, uid, i+1, name); err != nil {
			return err
		}
	}
	return nil
}

func nullFloat(v float64) any {
	if v == 0 {
		return nil
	}
	return v
}

// importCSV loads rows of date,session,exercise,set,weight_kg,reps,session_rpe
// for one user. "session" is matched to a session of the user's routine in
// force on that date ("Upper" matches "Upper body"). Workouts that already
// exist are skipped.
func importCSV(db *sql.DB, uid int64, data []byte) (int, error) {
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
				WHERE r.user_id = ?3 AND s.kind = 'gym' AND r.status <> 'draft' AND r.started_on <= ?1 AND (r.ended_on IS NULL OR ?1 < r.ended_on)
				AND lower(s.name) LIKE lower(?2) || '%' ORDER BY s.position LIMIT 1`, date, session, uid).Scan(&sid)
			if err != nil {
				return 0, fmt.Errorf("%s: no session %q in the routine for that date", date, session)
			}
			var existing int64
			if err := tx.QueryRow(`SELECT id FROM workouts WHERE user_id=? AND date=? AND session_id=?`, uid, date, sid).Scan(&existing); err == nil {
				skip[key] = true
				continue
			}
			var rpe any
			if v, err := strconv.Atoi(get(rec, "session_rpe")); err == nil {
				rpe = v
			}
			res, err := tx.Exec(`INSERT INTO workouts (user_id, date, session_id, rpe) VALUES (?,?,?,?)`, uid, date, sid, rpe)
			if err != nil {
				return 0, err
			}
			wid, _ = res.LastInsertId()
			workoutIDs[key] = wid
		}
		var exID int64
		if err := tx.QueryRow(`SELECT id FROM exercises WHERE kind='gym' AND name=? AND (user_id IS NULL OR user_id=?) ORDER BY user_id IS NULL DESC LIMIT 1`, get(rec, "exercise"), uid).Scan(&exID); err != nil {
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
