package main

import (
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"
)

var themes = []string{"system", "light", "dark"}

func (a *App) theme() string {
	t := getSetting(a.db, "theme")
	if t == "light" || t == "dark" {
		return t
	}
	return "system"
}

type progressPick struct {
	ID      int64
	Name    string
	Muscle  string
	Visible bool
}

type settingsData struct {
	Theme            string
	Themes           []string
	Exercises        []progressPick
	IntervalsOn      bool
	IntervalsAthlete string
	IntervalsKeySet  bool
	IntervalsFromEnv bool
	LastSync         string
	LastError        string
	Saved            string
}

// routineExercises lists the active routine's exercises once each, legs first.
func routineExercises(r *Routine) []Exercise {
	if r == nil {
		return nil
	}
	seen := map[int64]bool{}
	var out []Exercise
	for _, s := range r.Sessions {
		for _, se := range s.Exercises {
			if !seen[se.Exercise.ID] {
				seen[se.Exercise.ID] = true
				out = append(out, se.Exercise)
			}
		}
	}
	order := map[string]int{}
	for i, m := range muscles {
		order[m] = i
	}
	sort.SliceStable(out, func(i, j int) bool { return order[out[i].Muscle] < order[out[j].Muscle] })
	return out
}

func (a *App) handleSettings(w http.ResponseWriter, r *http.Request) {
	act, err := activeRoutine(a.db)
	if err != nil {
		a.fail(w, err)
		return
	}
	d := settingsData{Theme: a.theme(), Themes: themes, Saved: r.FormValue("saved")}
	for _, e := range routineExercises(act) {
		d.Exercises = append(d.Exercises, progressPick{ID: e.ID, Name: e.Name, Muscle: e.Muscle, Visible: !e.HideProgress})
	}
	key, athlete := a.iv.creds()
	d.IntervalsOn = key != "" && athlete != ""
	d.IntervalsAthlete = athlete
	d.IntervalsKeySet = key != ""
	d.IntervalsFromEnv = getSetting(a.db, "intervals_key") == "" && a.cfg.IntervalsKey != ""
	if t, err := time.Parse(time.RFC3339, getSetting(a.db, "intervals_last_sync")); err == nil {
		d.LastSync = t.In(a.loc).Format("Mon 2 Jan, 15:04")
	}
	d.LastError = getSetting(a.db, "intervals_last_error")
	a.render(w, "settings", page{Title: "Settings", Tab: "settings", Data: d})
}

func (a *App) settingsRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /settings", a.handleSettings)
	mux.HandleFunc("POST /settings/theme", func(w http.ResponseWriter, r *http.Request) {
		t := r.FormValue("theme")
		if t != "light" && t != "dark" {
			t = ""
		}
		if err := setSetting(a.db, "theme", t); err != nil {
			a.fail(w, err)
			return
		}
		done204(w, r, "/settings")
	})
	mux.HandleFunc("POST /settings/progress", func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		act, err := activeRoutine(a.db)
		if err != nil {
			a.fail(w, err)
			return
		}
		show := map[int64]bool{}
		for _, v := range r.Form["show"] {
			if id, err := strconv.ParseInt(v, 10, 64); err == nil {
				show[id] = true
			}
		}
		for _, e := range routineExercises(act) {
			hide := 1
			if show[e.ID] {
				hide = 0
			}
			if _, err := a.db.Exec(`UPDATE exercises SET hide_progress=? WHERE id=?`, hide, e.ID); err != nil {
				a.fail(w, err)
				return
			}
		}
		done204(w, r, "/settings")
	})
	mux.HandleFunc("POST /settings/intervals", func(w http.ResponseWriter, r *http.Request) {
		if r.FormValue("disconnect") == "1" {
			_ = setSetting(a.db, "intervals_key", "")
			_ = setSetting(a.db, "intervals_athlete", "")
			_ = setSetting(a.db, "intervals_last_error", "")
			http.Redirect(w, r, "/settings#connections", http.StatusSeeOther)
			return
		}
		athlete := strings.TrimSpace(r.FormValue("athlete"))
		key := strings.TrimSpace(r.FormValue("key"))
		if athlete != "" {
			_ = setSetting(a.db, "intervals_athlete", athlete)
		}
		if key != "" {
			_ = setSetting(a.db, "intervals_key", key)
		}
		// Check the connection straight away so Settings can show the result.
		_ = a.iv.SyncRecent(r.Context(), a.today())
		http.Redirect(w, r, "/settings?saved=intervals#connections", http.StatusSeeOther)
	})
}

func done204(w http.ResponseWriter, r *http.Request, back string) {
	if r.Header.Get("X-Autosave") == "1" {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	http.Redirect(w, r, back, http.StatusSeeOther)
}
