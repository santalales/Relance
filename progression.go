package main

import (
	"database/sql"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// Target is the suggestion for an exercise's next session.
type Target struct {
	Kg    float64
	Reps  int
	Sets  int
	Why   string
	Known bool // false when there is no history yet
}

// nextTarget applies double progression to the last session's sets:
// keep the weight until every set matches the best set's reps (or the
// exercise's rep_top), then add one step. rep_after_step restarts the reps
// after a step, and max_kg caps the weight.
func nextTarget(ex Exercise, last []SetRec) Target {
	n := ex.Sets
	if len(last) > 0 {
		n = len(last)
	}
	if len(last) == 0 {
		return Target{Sets: n, Why: "No history yet"}
	}
	top := 0.0
	for _, s := range last {
		if s.Kg > top {
			top = s.Kg
		}
	}
	best, atTop := 0, 0
	for _, s := range last {
		if s.Kg == top {
			atTop++
			if s.Reps > best {
				best = s.Reps
			}
		}
	}
	goal := best
	if ex.RepTop > 0 {
		goal = ex.RepTop
	}
	done := atTop == len(last)
	for _, s := range last {
		if s.Kg == top && s.Reps < goal {
			done = false
		}
	}
	t := Target{Kg: top, Reps: goal, Sets: n, Known: true}
	switch {
	case top == 0 && done:
		t.Reps = goal + 1
		t.Why = "All sets matched: +1 rep"
	case top == 0:
		t.Why = "Match your best set on all sets"
	case done && ex.MaxKg > 0 && top+ex.StepKg > ex.MaxKg:
		t.Why = fmt.Sprintf("At the %s kg cap: hold", kg(ex.MaxKg))
	case done:
		t.Kg = top + ex.StepKg
		if ex.RepAfterStep > 0 {
			t.Reps = ex.RepAfterStep
		}
		t.Why = fmt.Sprintf("All sets hit %d: +%s kg", goal, kg(ex.StepKg))
	case atTop < len(last):
		t.Why = fmt.Sprintf("%d of %d sets at %s kg", atTop, len(last), kg(top))
	default:
		t.Why = fmt.Sprintf("Aim for %d on every set", goal)
	}
	return t
}

// kg formats a weight without trailing zeros: 70, 72.5, 11.25.
func kg(v float64) string {
	return strconv.FormatFloat(v, 'f', -1, 64)
}

// setsText renders sets compactly: "70 × 5/5/5", or "50×10 · 60×8" when weights differ.
func setsText(sets []SetRec) string {
	if len(sets) == 0 {
		return "—"
	}
	same := true
	for _, s := range sets {
		if s.Kg != sets[0].Kg {
			same = false
		}
	}
	w := func(v float64) string {
		if v == 0 {
			return "BW"
		}
		return kg(v)
	}
	if same {
		reps := make([]string, len(sets))
		for i, s := range sets {
			reps[i] = strconv.Itoa(s.Reps)
		}
		return w(sets[0].Kg) + " × " + strings.Join(reps, "/")
	}
	parts := make([]string, len(sets))
	for i, s := range sets {
		parts[i] = w(s.Kg) + "×" + strconv.Itoa(s.Reps)
	}
	return strings.Join(parts, " · ")
}

func targetText(t Target) string {
	if !t.Known {
		return "—"
	}
	w := kg(t.Kg)
	if t.Kg == 0 {
		w = "BW"
	}
	return fmt.Sprintf("%s × %d", w, t.Reps)
}

// NextGym is the nearest planned gym session that isn't logged yet.
type NextGym struct {
	Session string
	Date    time.Time
}

func weekStart(d time.Time) time.Time {
	return d.AddDate(0, 0, -int(d.Weekday()))
}

// nextGym walks forward from today (up to two weeks) to the first planned
// gym day whose session hasn't been logged in that day's week.
func nextGym(db *sql.DB, today time.Time) (*NextGym, error) {
	plan, err := weekPlan(db)
	if err != nil {
		return nil, err
	}
	logged, err := workoutsBetween(db, weekStart(today).Format(dateFmt), weekStart(today).AddDate(0, 0, 20).Format(dateFmt))
	if err != nil {
		return nil, err
	}
	doneInWeek := func(session string, d time.Time) bool {
		ws := weekStart(d)
		for i := 0; i < 7; i++ {
			for _, s := range logged[ws.AddDate(0, 0, i).Format(dateFmt)] {
				if s == session {
					return true
				}
			}
		}
		return false
	}
	for i := 0; i < 14; i++ {
		d := today.AddDate(0, 0, i)
		for _, it := range plan[int(d.Weekday())] {
			if (it == "upper" || it == "lower") && !doneInWeek(it, d) {
				return &NextGym{Session: it, Date: d}, nil
			}
		}
	}
	return nil, nil
}

var sessionLabel = map[string]string{"upper": "Upper body", "lower": "Lower body"}
var habitLabel = map[string]string{"physio": "Physio", "foam": "Foam roller", "stretch": "Stretch"}
var habitKeys = []string{"physio", "foam", "stretch"}
