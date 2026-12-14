package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"html/template"
	"io/fs"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// assetVersion busts browser caches when static files change
// (keep static/sw.js in step).
const assetVersion = "9"

type page struct {
	Title string
	Tab   string
	Theme string
	Error string
	Data  any
}

type pageTemplate struct{ t *template.Template }

var funcs = template.FuncMap{
	"asset":    func(p string) string { return "/static/" + p + "?v=" + assetVersion },
	"daysText": daysText,
	"schedule": scheduleText,
	"hasDay":   hasDay,
	"kg":       kg,
	"add":      func(a, b int) int { return a + b },
	"sub":      func(a, b int) int { return a - b },
}

var pageNames = []string{"today", "log", "week", "progress", "login", "signup", "routine", "routine_edit", "routine_kind", "routine_session", "pick", "settings", "extra", "activity", "list"}

func mustPages() map[string]*pageTemplate {
	out := map[string]*pageTemplate{}
	for _, name := range pageNames {
		t := template.Must(template.New("layout.html").Funcs(funcs).ParseFS(templateFS, "templates/layout.html", "templates/"+name+".html"))
		out[name] = &pageTemplate{t: t}
	}
	return out
}

func (a *App) render(w http.ResponseWriter, r *http.Request, name string, p page) {
	p.Theme = a.theme(uid(r))
	var buf bytes.Buffer
	if err := a.pages[name].t.ExecuteTemplate(&buf, "layout", p); err != nil {
		a.fail(w, err)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	_, _ = w.Write(buf.Bytes())
}

func (a *App) fail(w http.ResponseWriter, err error) {
	log.Printf("error: %v", err)
	http.Error(w, "Something went wrong.", http.StatusInternalServerError)
}

func (a *App) routes() http.Handler {
	mux := http.NewServeMux()
	static, _ := fs.Sub(staticFS, "static")
	mux.Handle("GET /static/", http.StripPrefix("/static/", cacheForever(http.FileServerFS(static))))
	mux.HandleFunc("GET /sw.js", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-cache")
		http.ServeFileFS(w, r, static, "sw.js")
	})
	mux.HandleFunc("GET /manifest.webmanifest", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/manifest+json")
		http.ServeFileFS(w, r, static, "manifest.webmanifest")
	})
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte("ok")) })
	mux.HandleFunc("/login", a.handleLogin)
	mux.HandleFunc("/signup", a.handleSignup)
	mux.HandleFunc("POST /logout", a.handleLogout)

	mux.HandleFunc("GET /{$}", a.handleDay)
	mux.HandleFunc("POST /done", a.handleDone)
	mux.HandleFunc("GET /log/{id}", a.handleLogForm)
	mux.HandleFunc("POST /log/{id}", a.handleLogSave)
	mux.HandleFunc("GET /list/{id}", a.handleListForm)
	mux.HandleFunc("POST /list/{id}", a.handleListSave)
	mux.HandleFunc("GET /week", a.handleWeek)
	mux.HandleFunc("GET /activity/{id}", a.handleActivity)
	mux.HandleFunc("GET /progress", a.handleProgress)
	mux.HandleFunc("GET /backup.db", a.handleBackup)
	a.routineEditRoutes(mux)
	a.extraRoutes(mux)
	a.settingsRoutes(mux)
	return securityHeaders(a.requireAuth(a.draftEdits(mux)))
}

// draftEdits records the time of every change to the routine being edited.
func (a *App) draftEdits(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h.ServeHTTP(w, r)
		if r.Method == http.MethodPost && strings.HasPrefix(r.URL.Path, "/routine/") {
			if u := uid(r); u != 0 {
				a.touchDraft(u)
			}
		}
	})
}

func cacheForever(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		h.ServeHTTP(w, r)
	})
}

func securityHeaders(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "same-origin")
		w.Header().Set("X-Frame-Options", "DENY")
		h.ServeHTTP(w, r)
	})
}

// weekCounts counts the user's sessions done in the week holding d, by kind and name.
func (a *App) weekCounts(u int64, d time.Time) (map[string]int, error) {
	ws := weekStart(d, a.firstDay(u))
	wk, err := workoutsBetween(a.db, u, ws.Format(dateFmt), ws.AddDate(0, 0, 6).Format(dateFmt))
	if err != nil {
		return nil, err
	}
	out := map[string]int{}
	for _, list := range wk {
		for _, w := range list {
			out[sessionKey(w.Kind, w.SessionName)]++
		}
	}
	return out, nil
}

// handleDone ticks a session logged by a tap (mobility, stretch...) for a date.
func (a *App) handleDone(w http.ResponseWriter, r *http.Request) {
	date := r.FormValue("date")
	sid, err := strconv.ParseInt(r.FormValue("session"), 10, 64)
	d, derr := time.ParseInLocation(dateFmt, date, a.loc)
	if err != nil || derr != nil || d.After(a.today()) {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	u := uid(r)
	var mode string
	if a.db.QueryRow(`SELECT s.mode FROM sessions s JOIN routines rt ON rt.id = s.routine_id WHERE s.id=? AND rt.user_id=?`, sid, u).Scan(&mode) != nil || mode != "tick" {
		http.Error(w, "unknown session", http.StatusBadRequest)
		return
	}
	on, err := toggleDone(a.db, u, date, sid)
	if err != nil {
		a.fail(w, err)
		return
	}
	if r.FormValue("back") == "day" { // a plain form, not the one-tap button
		http.Redirect(w, r, dayURL(date), http.StatusSeeOther)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]bool{"on": on})
}

// --- Backup ---

// handleBackup streams a consistent copy of the whole database (every
// account), so only the owner can download it.
func (a *App) handleBackup(w http.ResponseWriter, r *http.Request) {
	if uid(r) != ownerID {
		http.NotFound(w, r)
		return
	}
	tmp := filepath.Join(os.TempDir(), fmt.Sprintf("training-backup-%d.db", time.Now().UnixNano()))
	defer os.Remove(tmp)
	if _, err := a.db.Exec(`VACUUM INTO ?`, tmp); err != nil {
		a.fail(w, err)
		return
	}
	w.Header().Set("Content-Type", "application/vnd.sqlite3")
	w.Header().Set("Content-Disposition", `attachment; filename="training-`+a.today().Format(dateFmt)+`.db"`)
	http.ServeFile(w, r, tmp)
}
