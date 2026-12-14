package main

import (
	"strconv"
	"strings"
	"time"
)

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

func weekStart(d time.Time) time.Time {
	return d.AddDate(0, 0, -int(d.Weekday()))
}
