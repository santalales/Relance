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

// nextTarget: keep the weight until every set reaches the target reps,
// then add the exercise's weight step (never above max_kg). Lifts done at
// bodyweight add a rep instead. History is per exercise across routines,
// so a new routine continues where the old one left off.
func nextTarget(se SessionExercise, last []SetRec) Target {
	n := se.Sets
	if n <= 0 {
		n = 3
	}
	if len(last) == 0 {
		return Target{Sets: n, Reps: se.Reps, Why: "No history yet"}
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
	goal := se.Reps
	if goal <= 0 {
		goal = best
	}
	done := atTop == len(last) && len(last) >= n
	for _, s := range last {
		if s.Kg == top && s.Reps < goal {
			done = false
		}
	}
	step := se.Exercise.StepKg
	t := Target{Kg: top, Reps: goal, Sets: n, Known: true}
	switch {
	case top == 0 && done:
		t.Reps = best + 1
		t.Why = "All sets matched: +1 rep"
	case top == 0:
		t.Why = fmt.Sprintf("Aim for %d on every set", goal)
	case done && step == 0:
		t.Why = "All sets hit: hold or add reps"
	case done && se.MaxKg > 0 && top+step > se.MaxKg:
		t.Why = fmt.Sprintf("At the %s kg cap: hold", kg(se.MaxKg))
	case done:
		t.Kg = top + step
		t.Why = fmt.Sprintf("All sets hit %d: +%s kg", goal, kg(step))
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
		if t.Reps > 0 {
			return fmt.Sprintf("? × %d", t.Reps)
		}
		return "—"
	}
	w := kg(t.Kg)
	if t.Kg == 0 {
		w = "BW"
	}
	return fmt.Sprintf("%s × %d", w, t.Reps)
}

func weekStart(d time.Time) time.Time {
	return d.AddDate(0, 0, -int(d.Weekday()))
}

// NextGym is the nearest session of the active routine still to do.
type NextGym struct {
	Session Session
	Date    time.Time // zero when the session has no fixed days ("any day this week")
	Overdue bool      // a planned day earlier this week was missed
}

// nextGym finds the nearest session still to do. Sessions with planned days
// are due on those days until the week's count of that session catches up
// with the planned days so far. Sessions without days are due any day
// while the week's count is below times-per-week. Workouts are counted by
// session name, so a routine change mid-week keeps the count.
func nextGym(db *sql.DB, r *Routine, today time.Time) (*NextGym, error) {
	if r == nil || len(r.Sessions) == 0 {
		return nil, nil
	}
	ws := weekStart(today)
	logged, err := workoutsBetween(db, ws.Format(dateFmt), ws.AddDate(0, 0, 13).Format(dateFmt))
	if err != nil {
		return nil, err
	}
	doneIn := func(name string, weekOf time.Time) int {
		n, w := 0, weekStart(weekOf)
		for i := 0; i < 7; i++ {
			for _, wk := range logged[w.AddDate(0, 0, i).Format(dateFmt)] {
				if strings.EqualFold(wk.SessionName, name) {
					n++
				}
			}
		}
		return n
	}
	plannedUpTo := func(s Session, d time.Time) int {
		n := 0
		for _, day := range s.Days {
			if day <= int(d.Weekday()) {
				n++
			}
		}
		return n
	}
	// Today first: a dated session due today, else an undated one still open this week.
	for i := 0; i < 14; i++ {
		d := today.AddDate(0, 0, i)
		for _, s := range r.Sessions {
			if len(s.Days) > 0 && hasDay(s.Days, int(d.Weekday())) && doneIn(s.Name, d) < plannedUpTo(s, d) {
				return &NextGym{Session: s, Date: d}, nil
			}
		}
		if i == 0 {
			for _, s := range r.Sessions {
				if len(s.Days) > 0 && doneIn(s.Name, today) < plannedUpTo(s, today) {
					return &NextGym{Session: s, Date: today, Overdue: true}, nil
				}
			}
			var pick *Session
			for k := range r.Sessions {
				s := &r.Sessions[k]
				if len(s.Days) == 0 && doneIn(s.Name, today) < s.PerWeek {
					if pick == nil || doneIn(s.Name, today) < doneIn(pick.Name, today) {
						pick = s
					}
				}
			}
			if pick != nil {
				return &NextGym{Session: *pick}, nil
			}
		}
	}
	return nil, nil
}
