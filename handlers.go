package main

import (
	"bytes"
	"database/sql"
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

// assetVersion busts browser caches when static files change.
const assetVersion = "1"

type page struct {
	Title string
	Tab   string
	Error string
	Data  any
}

type pageTemplate struct{ t *template.Template }

var funcs = template.FuncMap{
	"asset": func(p string) string { return "/static/" + p + "?v=" + assetVersion },
}

func mustPages() map[string]*pageTemplate {
	out := map[string]*pageTemplate{}
	for _, name := range []string{"today", "log", "week", "progress", "login"} {
		t := template.Must(template.New("layout.html").Funcs(funcs).ParseFS(templateFS, "templates/layout.html", "templates/"+name+".html"))
		out[name] = &pageTemplate{t: t}
	}
	return out
}

func (a *App) render(w http.ResponseWriter, name string, p page) {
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
	fileServer := http.FileServerFS(static)
	mux.Handle("GET /static/", http.StripPrefix("/static/", cacheForever(fileServer)))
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

	mux.HandleFunc("GET /{$}", a.handleToday)
	mux.HandleFunc("POST /habit", a.handleHabit)
	mux.HandleFunc("GET /log/{session}", a.handleLogForm)
	mux.HandleFunc("POST /log/{session}", a.handleLogSave)
	mux.HandleFunc("GET /week", a.handleWeek)
	mux.HandleFunc("GET /progress", a.handleProgress)
	mux.HandleFunc("GET /backup.db", a.handleBackup)
	return securityHeaders(a.requireAuth(mux))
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

// --- Today ---

type habitView struct {
	Key, Label, Date string
	Done, Planned    bool
}

type exRow struct {
	Name, Last, Next, Why string
}

type nextView struct {
	Label, When, URL string
	Rows             []exRow
}

type todayData struct {
	DateLabel string
	Habits    []habitView
	Acts      []actView
	Next      *nextView
}

func whenLabel(d, today time.Time) string {
	switch int(d.Sub(today).Hours() / 24) {
	case 0:
		return "Today"
	case 1:
		return "Tomorrow"
	}
	return d.Format("Mon 2 Jan")
}

func (a *App) handleToday(w http.ResponseWriter, r *http.Request) {
	today := a.today()
	ds := today.Format(dateFmt)
	plan, err := weekPlan(a.db)
	if err != nil {
		a.fail(w, err)
		return
	}
	done, err := habitsBetween(a.db, ds, ds)
	if err != nil {
		a.fail(w, err)
		return
	}
	planned := map[string]bool{}
	for _, it := range plan[int(today.Weekday())] {
		planned[it] = true
	}
	data := todayData{DateLabel: today.Format("Monday 2 January")}
	for _, k := range habitKeys {
		data.Habits = append(data.Habits, habitView{Key: k, Label: habitLabel[k], Date: ds, Done: done[ds][k], Planned: planned[k]})
	}
	acts, err := activitiesBetween(a.db, ds, ds)
	if err != nil {
		a.fail(w, err)
		return
	}
	data.Acts = actViews(acts[ds])

	ng, err := nextGym(a.db, today)
	if err != nil {
		a.fail(w, err)
		return
	}
	if ng != nil {
		exs, err := exercisesFor(a.db, ng.Session)
		if err != nil {
			a.fail(w, err)
			return
		}
		nv := &nextView{Label: sessionLabel[ng.Session], When: whenLabel(ng.Date, today), URL: "/log/" + ng.Session + "?date=" + ng.Date.Format(dateFmt)}
		for _, ex := range exs {
			h, err := history(a.db, ex.ID, "")
			if err != nil {
				a.fail(w, err)
				return
			}
			var last []SetRec
			if len(h) > 0 {
				last = h[len(h)-1].Sets
			}
			t := nextTarget(ex, last)
			row := exRow{Name: ex.Name, Last: setsText(last), Next: targetText(t), Why: t.Why}
			if t.Known {
				row.Next = fmt.Sprintf("%s · %d sets", targetText(t), t.Sets)
			}
			nv.Rows = append(nv.Rows, row)
		}
		data.Next = nv
	}
	a.render(w, "today", page{Title: "Today", Tab: "today", Data: data})
}

func (a *App) handleHabit(w http.ResponseWriter, r *http.Request) {
	date, habit := r.FormValue("date"), r.FormValue("habit")
	d, err := time.ParseInLocation(dateFmt, date, a.loc)
	if err != nil || habitLabel[habit] == "" || d.After(a.today()) {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	on, err := toggleHabit(a.db, date, habit)
	if err != nil {
		a.fail(w, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]bool{"on": on})
}

// --- Log a session ---

type logSet struct {
	No       int
	Kg, Reps string
}

type logEx struct {
	ID               int64
	Name, Last, Next string
	Why              string
	Sets             []logSet
}

type logData struct {
	Session, Label, Date string
	RPE                  int
	Existing             bool
	Exercises            []logEx
	RPEs                 []int
}

func (a *App) sessionParam(r *http.Request) (string, bool) {
	s := r.PathValue("session")
	return s, s == "upper" || s == "lower"
}

func (a *App) dateParam(r *http.Request) string {
	if d := r.FormValue("date"); d != "" {
		if _, err := time.ParseInLocation(dateFmt, d, a.loc); err == nil {
			return d
		}
	}
	return a.today().Format(dateFmt)
}

func (a *App) handleLogForm(w http.ResponseWriter, r *http.Request) {
	session, ok := a.sessionParam(r)
	if !ok {
		http.NotFound(w, r)
		return
	}
	date := a.dateParam(r)
	exs, err := exercisesFor(a.db, session)
	if err != nil {
		a.fail(w, err)
		return
	}
	wk, logged, err := workoutOn(a.db, date, session)
	if err != nil {
		a.fail(w, err)
		return
	}
	data := logData{Session: session, Label: sessionLabel[session], Date: date, Existing: wk != nil, RPEs: []int{1, 2, 3, 4, 5, 6, 7, 8, 9, 10}}
	if wk != nil {
		data.RPE = wk.RPE
	}
	for _, ex := range exs {
		h, err := history(a.db, ex.ID, date) // sessions before this date
		if err != nil {
			a.fail(w, err)
			return
		}
		var last []SetRec
		le := logEx{ID: ex.ID, Name: ex.Name, Last: "First time"}
		if len(h) > 0 {
			last = h[len(h)-1].Sets
			d, _ := time.ParseInLocation(dateFmt, h[len(h)-1].Date, a.loc)
			le.Last = setsText(last) + " · " + d.Format("2 Jan")
		}
		t := nextTarget(ex, last)
		le.Next, le.Why = targetText(t), t.Why
		if wk != nil {
			for _, s := range logged[ex.ID] {
				le.Sets = append(le.Sets, logSet{No: s.No, Kg: kg(s.Kg), Reps: strconv.Itoa(s.Reps)})
			}
		}
		for i := len(le.Sets); i < t.Sets; i++ {
			s := logSet{No: i + 1}
			if wk == nil && t.Known {
				s.Kg, s.Reps = kg(t.Kg), strconv.Itoa(t.Reps)
			}
			le.Sets = append(le.Sets, s)
		}
		data.Exercises = append(data.Exercises, le)
	}
	a.render(w, "log", page{Title: data.Label, Tab: "today", Data: data})
}

func (a *App) handleLogSave(w http.ResponseWriter, r *http.Request) {
	session, ok := a.sessionParam(r)
	if !ok {
		http.NotFound(w, r)
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	date := a.dateParam(r)
	if r.FormValue("delete") == "1" {
		if err := saveWorkout(a.db, date, session, 0, nil); err != nil {
			a.fail(w, err)
			return
		}
		http.Redirect(w, r, "/", http.StatusSeeOther)
		return
	}
	exs, err := exercisesFor(a.db, session)
	if err != nil {
		a.fail(w, err)
		return
	}
	sets := map[int64][]SetRec{}
	for _, ex := range exs {
		for n := 1; n <= 10; n++ {
			rs := strings.TrimSpace(r.FormValue(fmt.Sprintf("r_%d_%d", ex.ID, n)))
			if rs == "" {
				continue
			}
			reps, err := strconv.Atoi(rs)
			if err != nil || reps <= 0 {
				continue
			}
			ws := strings.Replace(strings.TrimSpace(r.FormValue(fmt.Sprintf("w_%d_%d", ex.ID, n))), ",", ".", 1)
			w, _ := strconv.ParseFloat(ws, 64) // empty = bodyweight
			sets[ex.ID] = append(sets[ex.ID], SetRec{No: len(sets[ex.ID]) + 1, Kg: w, Reps: reps})
		}
	}
	rpe, _ := strconv.Atoi(r.FormValue("rpe"))
	if err := saveWorkout(a.db, date, session, rpe, sets); err != nil {
		a.fail(w, err)
		return
	}
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

// --- Week ---

type chip struct {
	Kind, Key, Label, Date, URL string
	Done, Planned, Toggle       bool
}

type actView struct {
	Name, Detail string
	Planned      bool
}

type dayView struct {
	Label   string
	IsToday bool
	IsPast  bool
	Chips   []chip
	Acts    []actView
}

type weekData struct {
	Title, PrevURL, NextURL string
	IsCurrent               bool
	Totals                  []string
	Days                    []dayView
}

func hm(sec int) string {
	return fmt.Sprintf("%d:%02d", sec/3600, (sec%3600)/60)
}

func actViews(list []Activity) []actView {
	hasDone := false
	for _, a := range list {
		if !a.Planned {
			hasDone = true
		}
	}
	var out []actView
	for _, a := range list {
		if a.Planned && hasDone {
			continue // the coach's plan was ridden: show what was done
		}
		var parts []string
		if a.MovingS > 0 {
			parts = append(parts, hm(a.MovingS))
		}
		if a.Distance > 0 {
			parts = append(parts, fmt.Sprintf("%.0f km", a.Distance/1000))
		}
		if a.Load > 0 {
			parts = append(parts, fmt.Sprintf("load %d", a.Load))
		}
		out = append(out, actView{Name: a.Name, Detail: strings.Join(parts, " · "), Planned: a.Planned})
	}
	return out
}

func (a *App) handleWeek(w http.ResponseWriter, r *http.Request) {
	today := a.today()
	start := weekStart(today)
	if s := r.FormValue("start"); s != "" {
		if d, err := time.ParseInLocation(dateFmt, s, a.loc); err == nil {
			start = weekStart(d)
		}
	}
	end := start.AddDate(0, 0, 6)
	a.iv.EnsureWeek(r.Context(), start, today)
	from, to := start.Format(dateFmt), end.Format(dateFmt)

	plan, err := weekPlan(a.db)
	if err != nil {
		a.fail(w, err)
		return
	}
	habits, err := habitsBetween(a.db, from, to)
	if err != nil {
		a.fail(w, err)
		return
	}
	gyms, err := workoutsBetween(a.db, from, to)
	if err != nil {
		a.fail(w, err)
		return
	}
	acts, err := activitiesBetween(a.db, from, to)
	if err != nil {
		a.fail(w, err)
		return
	}

	data := weekData{
		PrevURL:   "/week?start=" + start.AddDate(0, 0, -7).Format(dateFmt),
		NextURL:   "/week?start=" + start.AddDate(0, 0, 7).Format(dateFmt),
		IsCurrent: start.Equal(weekStart(today)),
	}
	if start.Month() != end.Month() {
		data.Title = start.Format("2 Jan") + " – " + end.Format("2 Jan")
	} else {
		data.Title = start.Format("2") + "–" + end.Format("2 Jan")
	}

	target, count := map[string]int{}, map[string]int{}
	rideSec, rideLoad := 0, 0
	for i := 0; i < 7; i++ {
		d := start.AddDate(0, 0, i)
		ds := d.Format(dateFmt)
		dv := dayView{Label: d.Format("Mon 2"), IsToday: d.Equal(today), IsPast: d.Before(today)}
		planned := map[string]bool{}
		for _, it := range plan[int(d.Weekday())] {
			planned[it] = true
			target[gymOr(it)]++
		}
		logged := map[string]bool{}
		for _, s := range gyms[ds] {
			logged[s] = true
			count["gym"]++
		}
		for _, s := range []string{"upper", "lower"} {
			if planned[s] || logged[s] {
				dv.Chips = append(dv.Chips, chip{Kind: "gym", Key: s, Label: sessionLabel[s], Date: ds, Done: logged[s], Planned: planned[s], URL: "/log/" + s + "?date=" + ds})
			}
		}
		for _, h := range habitKeys {
			done := habits[ds][h]
			if done {
				count[h]++
			}
			if planned[h] || done || !d.After(today) {
				dv.Chips = append(dv.Chips, chip{Kind: "habit", Key: h, Label: habitLabel[h], Date: ds, Done: done, Planned: planned[h], Toggle: !d.After(today)})
			}
		}
		for _, ac := range acts[ds] {
			if !ac.Planned {
				rideSec += ac.MovingS
				rideLoad += ac.Load
			}
		}
		dv.Acts = actViews(acts[ds])
		data.Days = append(data.Days, dv)
	}
	data.Totals = []string{
		fmt.Sprintf("Training %s h · load %d", hm(rideSec), rideLoad),
		fmt.Sprintf("Gym %d/%d · Physio %d/%d · Foam %d/%d · Stretch %d/%d",
			count["gym"], target["gym"], count["physio"], target["physio"], count["foam"], target["foam"], count["stretch"], target["stretch"]),
	}
	a.render(w, "week", page{Title: "Week", Tab: "week", Data: data})
}

func gymOr(item string) string {
	if item == "upper" || item == "lower" {
		return "gym"
	}
	return item
}

// --- Progress ---

type progressOpt struct {
	ID       int64
	Name     string
	Selected bool
	Group    string
}

type progressRow struct {
	Date, Sets string
}

type progressData struct {
	Options  []progressOpt
	Name     string
	Chart    template.HTML
	Best     string
	Sessions []progressRow
}

func (a *App) handleProgress(w http.ResponseWriter, r *http.Request) {
	exs, err := allExercises(a.db)
	if err != nil {
		a.fail(w, err)
		return
	}
	if len(exs) == 0 {
		a.render(w, "progress", page{Title: "Progress", Tab: "progress", Data: progressData{}})
		return
	}
	sel := exs[0]
	if id, err := strconv.ParseInt(r.FormValue("ex"), 10, 64); err == nil {
		if e, err := exerciseByID(a.db, id); err == nil {
			sel = e
		} else if err != sql.ErrNoRows {
			a.fail(w, err)
			return
		}
	}
	data := progressData{Name: sel.Name}
	for _, e := range exs {
		data.Options = append(data.Options, progressOpt{ID: e.ID, Name: e.Name, Selected: e.ID == sel.ID, Group: sessionLabel[e.Session]})
	}
	h, err := history(a.db, sel.ID, "")
	if err != nil {
		a.fail(w, err)
		return
	}
	var pts []point
	bestKg, bestReps, bestDate := -1.0, 0, ""
	useKg := false
	for _, l := range h {
		for _, s := range l.Sets {
			if s.Kg > 0 {
				useKg = true
			}
		}
	}
	for _, l := range h {
		top := l.Sets[0]
		for _, s := range l.Sets {
			if s.Kg > top.Kg || (s.Kg == top.Kg && s.Reps > top.Reps) {
				top = s
			}
		}
		d, _ := time.ParseInLocation(dateFmt, l.Date, a.loc)
		y, label := top.Kg, kg(top.Kg)+"×"+strconv.Itoa(top.Reps)
		if !useKg {
			y, label = float64(top.Reps), strconv.Itoa(top.Reps)
		}
		pts = append(pts, point{Date: d, Y: y, Label: label})
		if top.Kg > bestKg || (top.Kg == bestKg && top.Reps > bestReps) {
			bestKg, bestReps, bestDate = top.Kg, top.Reps, d.Format("2 Jan")
		}
	}
	unit := "kg"
	if !useKg {
		unit = "reps"
	}
	data.Chart = lineChart(pts, unit)
	if bestDate != "" {
		data.Best = fmt.Sprintf("Best set: %s × %d (%s)", kg(bestKg), bestReps, bestDate)
		if !useKg {
			data.Best = fmt.Sprintf("Best set: %d reps (%s)", bestReps, bestDate)
		}
	}
	for i := len(h) - 1; i >= 0 && len(data.Sessions) < 8; i-- {
		d, _ := time.ParseInLocation(dateFmt, h[i].Date, a.loc)
		data.Sessions = append(data.Sessions, progressRow{Date: d.Format("Mon 2 Jan"), Sets: setsText(h[i].Sets)})
	}
	a.render(w, "progress", page{Title: "Progress", Tab: "progress", Data: data})
}

// --- Backup ---

// handleBackup streams a consistent copy of the database.
func (a *App) handleBackup(w http.ResponseWriter, r *http.Request) {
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
