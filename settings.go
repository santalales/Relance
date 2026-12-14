package main

import (
	"net/http"
	"strconv"
	"strings"
	"time"
)

// firstDay is the day the user's weeks start on: 0 Sunday (default), 1 Monday.
func (a *App) firstDay(u int64) int {
	if getSetting(a.db, u, "week_start") == "1" {
		return 1
	}
	return 0
}

// theme is the user's choice; "system" before sign-in.
func (a *App) theme(u int64) string {
	if u == 0 {
		return "system"
	}
	t := getSetting(a.db, u, "theme")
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

type lineColors struct {
	Key, Name, Current string
	Colors             []string
}

type settingsData struct {
	UserName         string
	IsOwner          bool
	Theme            string
	LineColors       []lineColors
	WeekStart        int
	Chosen           []Exercise
	Library          []searchEx
	Categories       []struct{ Key, Label string }
	IntervalsOn      bool
	IntervalsAthlete string
	IntervalsKeySet  bool
	LastSync         string
	LastError        string
	Saved            string
}

func (a *App) handleSettings(w http.ResponseWriter, r *http.Request) {
	u := uid(r)
	d := settingsData{UserName: currentUser(r).Name, IsOwner: u == ownerID, Theme: a.theme(u), WeekStart: a.firstDay(u), Saved: r.FormValue("saved")}
	for _, l := range progressLines {
		d.LineColors = append(d.LineColors, lineColors{Key: l.Key, Name: l.Name, Current: a.lineColor(u, l.Key), Colors: chartColors})
	}
	chosen, err := progressList(a.db, u)
	if err != nil {
		a.fail(w, err)
		return
	}
	d.Chosen = chosen
	isChosen := map[int64]bool{}
	for _, e := range chosen {
		isChosen[e.ID] = true
	}
	lib, err := libraryExercises(a.db, u, "gym")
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
	key, athlete := a.iv.creds(u)
	d.IntervalsOn = key != "" && athlete != ""
	d.IntervalsAthlete = athlete
	d.IntervalsKeySet = key != ""
	if t, err := time.Parse(time.RFC3339, getSetting(a.db, u, "intervals_last_sync")); err == nil {
		d.LastSync = t.In(a.loc).Format("Mon 2 Jan, 15:04")
	}
	d.LastError = getSetting(a.db, u, "intervals_last_error")
	a.render(w, r, "settings", page{Title: "Settings", Tab: "settings", Data: d})
}

func (a *App) settingsRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /settings", a.handleSettings)
	mux.HandleFunc("POST /settings/theme", func(w http.ResponseWriter, r *http.Request) {
		t := r.FormValue("theme")
		if t != "light" && t != "dark" {
			t = ""
		}
		if err := setSetting(a.db, uid(r), "theme", t); err != nil {
			a.fail(w, err)
			return
		}
		done204(w, r, "/settings")
	})
	mux.HandleFunc("POST /settings/week-start", func(w http.ResponseWriter, r *http.Request) {
		v := ""
		if r.FormValue("week_start") == "1" {
			v = "1"
		}
		if err := setSetting(a.db, uid(r), "week_start", v); err != nil {
			a.fail(w, err)
			return
		}
		done204(w, r, "/settings")
	})
	// Add or remove one exercise from the Progress list.
	mux.HandleFunc("POST /settings/progress", func(w http.ResponseWriter, r *http.Request) {
		var err error
		if id, perr := strconv.ParseInt(r.FormValue("add"), 10, 64); perr == nil {
			err = progressAdd(a.db, uid(r), id)
		} else if id, perr := strconv.ParseInt(r.FormValue("remove"), 10, 64); perr == nil {
			err = progressRemove(a.db, uid(r), id)
		}
		if err != nil {
			a.fail(w, err)
			return
		}
		done204(w, r, "/settings#progress")
	})
	mux.HandleFunc("POST /settings/intervals", func(w http.ResponseWriter, r *http.Request) {
		u := uid(r)
		if r.FormValue("disconnect") == "1" {
			_ = setSetting(a.db, u, "intervals_key", "")
			_ = setSetting(a.db, u, "intervals_athlete", "")
			_ = setSetting(a.db, u, "intervals_last_error", "")
			http.Redirect(w, r, "/settings#connections", http.StatusSeeOther)
			return
		}
		athlete := strings.TrimSpace(r.FormValue("athlete"))
		key := strings.TrimSpace(r.FormValue("key"))
		if athlete != "" {
			_ = setSetting(a.db, u, "intervals_athlete", athlete)
		}
		if key != "" {
			_ = setSetting(a.db, u, "intervals_key", key)
		}
		// Check the connection straight away so Settings can show the result.
		_ = a.iv.SyncRecent(r.Context(), u, a.today())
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
