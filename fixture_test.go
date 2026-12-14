package main

import (
	"database/sql"
	"fmt"
	"os"
	"testing"
)

type fixtureItem struct {
	name  string
	reps  int
	maxKg float64
	dose  string
}

// A routine and history to test with (the app itself starts with none).
var fixtureSessions = []struct {
	kind, name, days string
	items            []fixtureItem
}{
	{"gym", "Upper body", "0", []fixtureItem{{"Chest-supported Row", 8, 0, ""}, {"Pull-up", 6, 0, ""}, {"Incline Dumbbell Press", 8, 0, ""},
		{"Seated Dumbbell Shoulder Press", 10, 0, ""}, {"Reverse Cable Fly", 12, 0, ""}, {"Pallof press", 10, 0, ""}}},
	{"gym", "Lower body", "2", []fixtureItem{{"Front Squat", 6, 80, ""}, {"Single-Leg Leg Press", 8, 0, ""}, {"Calf Raise", 15, 0, ""}, {"Cable Hip Flexion", 8, 0, ""}}},
	{"mobility", "Physio", "0,2,3", []fixtureItem{{"Crab walk with band", 0, 0, "3 × 20"}, {"Single-leg Romanian Deadlift", 0, 0, "3 × 12"},
		{"Stability-Ball Back Extension", 0, 0, "3 × 12"}, {"Kneeling side-plank leg raise", 0, 0, "3 × 8"}}},
	{"stretch", "Stretch", "0,4", []fixtureItem{{"Couch Stretch / Hip Flexor + Quad", 0, 0, "90 s each side"}, {"Seated Single-Leg Hamstring Stretch", 0, 0, "90 s each side"},
		{"Adductor Rock-Back Stretch", 0, 0, "90 s each side"}, {"Figure-4 Glute Stretch", 0, 0, "90 s each side"}, {"Open-Book Thoracic Rotation", 0, 0, "90 s each side"}}},
	{"foam", "Foam roller", "1,3,5,6", nil},
}

func seedFixture(t *testing.T, db *sql.DB) {
	t.Helper()
	if err := insertFixture(db); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile("seed/strength-log.csv")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := importCSV(db, ownerID, data); err != nil {
		t.Fatal(err)
	}
}

func insertFixture(db *sql.DB) error {
	res, err := db.Exec(`INSERT INTO routines (user_id, name, status, started_on) VALUES (?, 'Upper / Lower', 'active', '2026-12-01')`, ownerID)
	if err != nil {
		return err
	}
	rid, _ := res.LastInsertId()
	for kind, n := range map[string]int{"gym": 2, "mobility": 3, "stretch": 2, "foam": 4} {
		if _, err := db.Exec(`INSERT INTO routine_kinds (routine_id, kind, per_week) VALUES (?,?,?)`, rid, kind, n); err != nil {
			return err
		}
	}
	for i, s := range fixtureSessions {
		res, err := db.Exec(`INSERT INTO sessions (routine_id, kind, name, position, schedule, per_week, days, mode) VALUES (?,?,?,?,'days',?,?,?)`,
			rid, s.kind, s.name, i+1, len(parseDays(s.days)), s.days, defaultMode(s.kind))
		if err != nil {
			return err
		}
		sid, _ := res.LastInsertId()
		for j, it := range s.items {
			var id int64
			if err := db.QueryRow(`SELECT id FROM exercises WHERE kind=? AND name=? AND user_id IS NULL`, s.kind, it.name).Scan(&id); err != nil {
				return fmt.Errorf("fixture: %s %q: %w", s.kind, it.name, err)
			}
			if _, err := db.Exec(`INSERT INTO session_exercises (session_id, exercise_id, position, sets, reps, max_kg, dose) VALUES (?,?,?,3,?,?,?)`,
				sid, id, j+1, it.reps, nullFloat(it.maxKg), it.dose); err != nil {
				return err
			}
		}
	}
	return nil
}

// TestDemoDB writes a database to look at the app with (DEMO_DB=path go test -run DemoDB).
func TestDemoDB(t *testing.T) {
	path := os.Getenv("DEMO_DB")
	if path == "" {
		t.Skip("set DEMO_DB")
	}
	db, err := openDB(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := migrate(db); err != nil {
		t.Fatal(err)
	}
	if err := seed(db); err != nil {
		t.Fatal(err)
	}
	seedFixture(t, db)
	if _, err := createUser(db, "roy", "password1"); err != nil {
		t.Fatal(err)
	}
	for _, a := range []struct {
		id, date, typ, name string
		mov, load           int
		dist                float64
	}{
		{"i1", "2026-12-12", "Ride", "Morning Ride", 12067, 221, 98816}, {"i2", "2026-12-09", "Ride", "Z2", 5400, 70, 48000},
		{"i3", "2026-12-14", "Run", "Easy run", 2400, 30, 6200}, {"i4", "2026-12-05", "Ride", "Group ride", 10800, 180, 90000},
	} {
		if _, err := db.Exec(`INSERT INTO activities (user_id, id, date, type, name, moving_s, load, distance_m, np_watts, avg_hr, intensity) VALUES (1,?,?,?,?,?,?,?,230,140,78)`,
			a.id, a.date, a.typ, a.name, a.mov, a.load, a.dist); err != nil {
			t.Fatal(err)
		}
	}
	// A few more front squat sessions in November, under an older routine, for the charts.
	var sid, fs int64
	_ = db.QueryRow(`SELECT s.id FROM sessions s WHERE s.name='Lower body'`).Scan(&sid)
	_ = db.QueryRow(`SELECT id FROM exercises WHERE name='Front Squat'`).Scan(&fs)
	for i, w := range []struct {
		kg   float64
		reps int
	}{{60, 6}, {62.5, 6}, {65, 5}, {65, 6}, {67.5, 5}} {
		d := fmt.Sprintf("2026-11-%02d", 3+i*6)
		if err := saveWorkout(db, ownerID, d, sid, 7, map[int64][]SetRec{fs: {{1, w.kg, w.reps}, {2, w.kg, w.reps}, {3, w.kg, w.reps - 1}}}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := db.Exec(`INSERT INTO events (user_id, id, date, type, name, moving_s, load) VALUES (1,'e1','2026-12-16','Ride','DROPS Z4 4x5',4500,70)`); err != nil {
		t.Fatal(err)
	}
}
