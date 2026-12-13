package main

import (
	"net/http"
	"strconv"
	"strings"
	"time"
)

func (a *App) theme() string {
	t := getSetting(a.db, "theme")
	if t == "light" || t == "dark" {
		return t
	}
	return "system"
}

type searchEx struct {
	ID       int64
	Name     string
	Muscle   string
	Category string
	Chosen   bool
}

type settingsData struct {
	Theme            string
	Chosen           []Exercise
	Library          []searchEx
	Categories       []struct{ Key, Label string }
	IntervalsOn      bool
	IntervalsAthlete string
	IntervalsKeySet  bool
	IntervalsFromEnv bool
	LastSync         string
	LastError        string
	Saved            string
}

func (a *App) handleSettings(w http.ResponseWriter, r *http.Request) {
	d := settingsData{Theme: a.theme(), Saved: r.FormValue("saved")}
	chosen, err := progressList(a.db)
	if err != nil {
		a.fail(w, err)
		return
	}
	d.Chosen = chosen
	isChosen := map[int64]bool{}
	for _, e := range chosen {
		isChosen[e.ID] = true
	}
	lib, err := libraryExercises(a.db, "gym")
	if err != nil {
		a.fail(w, err)
		return
	}
	for _, e := range lib {
		d.Library = append(d.Library, searchEx{ID: e.ID, Name: e.Name, Muscle: e.Muscle, Category: categoryOf(e.Muscle), Chosen: isChosen[e.ID]})
	}
	for _, c := range categories {
		d.Categories = append(d.Categories, struct{ Key, Label string }{c.Key, c.Label})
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
	// Add or remove one exercise from the Progress list.
	mux.HandleFunc("POST /settings/progress", func(w http.ResponseWriter, r *http.Request) {
		var err error
		if id, perr := strconv.ParseInt(r.FormValue("add"), 10, 64); perr == nil {
			err = progressAdd(a.db, id)
		} else if id, perr := strconv.ParseInt(r.FormValue("remove"), 10, 64); perr == nil {
			err = progressRemove(a.db, id)
		}
		if err != nil {
			a.fail(w, err)
			return
		}
		done204(w, r, "/settings#progress")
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
