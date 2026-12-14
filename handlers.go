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

// assetVersion busts browser caches when static files change
// (keep static/sw.js in step).
const assetVersion = "4"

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

var pageNames = []string{"today", "log", "week", "progress", "login", "signup", "routine", "routine_edit", "routine_kind", "routine_session", "pick", "settings"}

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

	mux.HandleFunc("GET /{$}", a.handleToday)
	mux.HandleFunc("POST /done", a.handleDone)
	mux.HandleFunc("GET /log/{id}", a.handleLogForm)
	mux.HandleFunc("POST /log/{id}", a.handleLogSave)
	mux.HandleFunc("GET /week", a.handleWeek)
	mux.HandleFunc("GET /progress", a.handleProgress)
	mux.HandleFunc("GET /backup.db", a.handleBackup)
	a.routineEditRoutes(mux)
	a.settingsRoutes(mux)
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

// weekCounts counts the user's sessions done in the week holding d, by kind and name.
func (a *App) weekCounts(u int64, d time.Time) (map[string]int, error) {
	ws := weekStart(d)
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

// --- Today ---

type tickButton struct {
	SessionID     int64
	Label, Date   string
	Done, Planned bool
	Count, Target int
	Items         []SessionExercise
}

type exRow struct {
	Name, Last, Next, Why string
}

type nextView struct {
	Label, When, URL string
	Overdue          bool
	Rows             []exRow
}

type todayData struct {
	DateLabel string
	Ticks     []tickButton
	Acts      []actView
	Next      *nextView
	NoRoutine bool
}

func whenLabel(d, today time.Time) string {
	if d.IsZero() {
		return "This week"
	}
	switch int(d.Sub(today).Hours() / 24) {
	case 0:
		return "Today"
	case 1:
		return "Tomorrow"
	}
	return d.Format("Mon 2 Jan")
}

func (a *App) handleToday(w http.ResponseWriter, r *http.Request) {
	u := uid(r)
	today := a.today()
	ds := today.Format(dateFmt)
	act, err := activeRoutine(a.db, u)
	if err != nil {
		a.fail(w, err)
		return
	}
	data := todayData{DateLabel: today.Format("Monday 2 January"), NoRoutine: act == nil}
	if act != nil {
		doneToday, err := workoutsBetween(a.db, u, ds, ds)
		if err != nil {
			a.fail(w, err)
			return
		}
		isDone := map[int64]bool{}
		for _, wk := range doneToday[ds] {
			isDone[wk.SessionID] = true
		}
		counts, err := a.weekCounts(u, today)
		if err != nil {
			a.fail(w, err)
			return
		}
		for _, s := range act.Sessions {
			if s.IsGym() {
				continue
			}
			data.Ticks = append(data.Ticks, tickButton{SessionID: s.ID, Label: s.Name, Date: ds, Done: isDone[s.ID],
				Planned: s.PlannedOn(int(today.Weekday())), Count: counts[sessionKey(s.Kind, s.Name)], Target: s.Target(), Items: s.Exercises})
		}
		ng, err := nextGym(a.db, u, act, today)
		if err != nil {
			a.fail(w, err)
			return
		}
		if ng != nil {
			nv := &nextView{Label: ng.Session.Name, When: whenLabel(ng.Date, today), Overdue: ng.Overdue,
				URL: fmt.Sprintf("/log/%d?date=%s", ng.Session.ID, ds)}
			if ng.Overdue {
				nv.When = "Missed earlier this week"
			}
			for _, se := range ng.Session.Exercises {
				last, _, err := lastSets(a.db, u, se.Exercise.ID, "")
				if err != nil {
					a.fail(w, err)
					return
				}
				t := nextTarget(se, last)
				nv.Rows = append(nv.Rows, exRow{Name: se.Exercise.Name, Last: setsText(last), Next: fmt.Sprintf("%s · %d sets", targetText(t), t.Sets), Why: t.Why})
			}
			data.Next = nv
		}
	}
	acts, err := activitiesBetween(a.db, u, ds, ds)
	if err != nil {
		a.fail(w, err)
		return
	}
	data.Acts = actViews(acts[ds])
	a.render(w, r, "today", page{Title: "Today", Tab: "today", Data: data})
}

// handleDone ticks a mobility, stretch or foam-roller routine for a date.
func (a *App) handleDone(w http.ResponseWriter, r *http.Request) {
	date := r.FormValue("date")
	sid, err := strconv.ParseInt(r.FormValue("session"), 10, 64)
	d, derr := time.ParseInLocation(dateFmt, date, a.loc)
	if err != nil || derr != nil || d.After(a.today()) {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	u := uid(r)
	var kind string
	if a.db.QueryRow(`SELECT s.kind FROM sessions s JOIN routines rt ON rt.id = s.routine_id WHERE s.id=? AND rt.user_id=?`, sid, u).Scan(&kind) != nil || kind == "gym" {
		http.Error(w, "unknown session", http.StatusBadRequest)
		return
	}
	on, err := toggleDone(a.db, u, date, sid)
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
	ID                    int64
	Name, Last, Next, Why string
	Sets                  []logSet
}

type logData struct {
	SessionID   int64
	Label, Date string
	RPE         int
	Existing    bool
	Exercises   []logEx
	RPEs        []int
}

func (a *App) dateParam(r *http.Request) string {
	if d := r.FormValue("date"); d != "" {
		if _, err := time.ParseInLocation(dateFmt, d, a.loc); err == nil {
			return d
		}
	}
	return a.today().Format(dateFmt)
}

func (a *App) sessionParam(w http.ResponseWriter, r *http.Request) (*Session, bool) {
	id, ok := pathID(r)
	if !ok {
		http.NotFound(w, r)
		return nil, false
	}
	s, err := sessionByID(a.db, uid(r), id)
	if err == sql.ErrNoRows || (err == nil && !s.IsGym()) {
		http.NotFound(w, r)
		return nil, false
	}
	if err != nil {
		a.fail(w, err)
		return nil, false
	}
	return s, true
}

func (a *App) handleLogForm(w http.ResponseWriter, r *http.Request) {
	s, ok := a.sessionParam(w, r)
	if !ok {
		return
	}
	u := uid(r)
	date := a.dateParam(r)
	wk, logged, err := workoutOn(a.db, u, date, s.ID)
	if err != nil {
		a.fail(w, err)
		return
	}
	data := logData{SessionID: s.ID, Label: s.Name, Date: date, Existing: wk != nil, RPEs: []int{1, 2, 3, 4, 5, 6, 7, 8, 9, 10}}
	if wk != nil {
		data.RPE = wk.RPE
	}
	for _, se := range s.Exercises {
		last, lastDate, err := lastSets(a.db, u, se.Exercise.ID, date) // sessions before this date
		if err != nil {
			a.fail(w, err)
			return
		}
		le := logEx{ID: se.Exercise.ID, Name: se.Exercise.Name, Last: "First time"}
		if len(last) > 0 {
			d, _ := time.ParseInLocation(dateFmt, lastDate, a.loc)
			le.Last = setsText(last) + " · " + d.Format("2 Jan")
		}
		t := nextTarget(se, last)
		le.Next, le.Why = targetText(t), t.Why
		if wk != nil {
			for _, st := range logged[se.Exercise.ID] {
				le.Sets = append(le.Sets, logSet{No: st.No, Kg: kg(st.Kg), Reps: strconv.Itoa(st.Reps)})
			}
		}
		for i := len(le.Sets); i < t.Sets; i++ {
			st := logSet{No: i + 1}
			if wk == nil {
				if t.Known {
					st.Kg = kg(t.Kg)
				}
				st.Reps = strconv.Itoa(t.Reps)
			}
			le.Sets = append(le.Sets, st)
		}
		data.Exercises = append(data.Exercises, le)
	}
	a.render(w, r, "log", page{Title: data.Label, Tab: "today", Data: data})
}

func (a *App) handleLogSave(w http.ResponseWriter, r *http.Request) {
	s, ok := a.sessionParam(w, r)
	if !ok {
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	date := a.dateParam(r)
	if r.FormValue("delete") == "1" {
		if err := saveWorkout(a.db, uid(r), date, s.ID, 0, nil); err != nil {
			a.fail(w, err)
			return
		}
		http.Redirect(w, r, "/", http.StatusSeeOther)
		return
	}
	sets := map[int64][]SetRec{}
	for _, se := range s.Exercises {
		id := se.Exercise.ID
		for n := 1; n <= 10; n++ {
			reps, err := strconv.Atoi(strings.TrimSpace(r.FormValue(fmt.Sprintf("r_%d_%d", id, n))))
			if err != nil || reps <= 0 {
				continue
			}
			ws := strings.Replace(strings.TrimSpace(r.FormValue(fmt.Sprintf("w_%d_%d", id, n))), ",", ".", 1)
			wv, _ := strconv.ParseFloat(ws, 64) // empty = bodyweight
			sets[id] = append(sets[id], SetRec{No: len(sets[id]) + 1, Kg: wv, Reps: reps})
		}
	}
	rpe, _ := strconv.Atoi(r.FormValue("rpe"))
	if err := saveWorkout(a.db, uid(r), date, s.ID, rpe, sets); err != nil {
		a.fail(w, err)
		return
	}
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

// --- Week ---

type chip struct {
	Kind, Label, Date, URL string
	SessionID              int64
	Done, Planned, Toggle  bool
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
	u := uid(r)
	today := a.today()
	start := weekStart(today)
	if s := r.FormValue("start"); s != "" {
		if d, err := time.ParseInLocation(dateFmt, s, a.loc); err == nil {
			start = weekStart(d)
		}
	}
	end := start.AddDate(0, 0, 6)
	a.iv.EnsureWeek(r.Context(), u, start, today)
	from, to := start.Format(dateFmt), end.Format(dateFmt)

	logged, err := workoutsBetween(a.db, u, from, to)
	if err != nil {
		a.fail(w, err)
		return
	}
	acts, err := activitiesBetween(a.db, u, from, to)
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

	// The routine in force on each day (past weeks show what was planned then).
	routines := map[string]*Routine{}
	cache := map[int64]*Routine{}
	for i := 0; i < 7; i++ {
		ds := start.AddDate(0, 0, i).Format(dateFmt)
		id, err := routineIDOn(a.db, u, ds)
		if err != nil {
			a.fail(w, err)
			return
		}
		if id == 0 {
			continue
		}
		if cache[id] == nil {
			if cache[id], err = loadRoutine(a.db, u, `id=?`, id); err != nil {
				a.fail(w, err)
				return
			}
		}
		routines[ds] = cache[id]
	}

	done := map[string]int{}
	rideSec, rideLoad := 0, 0
	for i := 0; i < 7; i++ {
		d := start.AddDate(0, 0, i)
		ds := d.Format(dateFmt)
		wd := int(d.Weekday())
		canTick := !d.After(today)
		dv := dayView{Label: d.Format("Mon 2"), IsToday: d.Equal(today), IsPast: d.Before(today)}

		doneToday := map[string]Workout{}
		for _, wk := range logged[ds] {
			doneToday[sessionKey(wk.Kind, wk.SessionName)] = wk
			done[sessionKey(wk.Kind, wk.SessionName)]++
		}
		shown := map[string]bool{}
		if rt := routines[ds]; rt != nil {
			for _, s := range rt.Sessions {
				key := sessionKey(s.Kind, s.Name)
				wk, isDone := doneToday[key]
				planned := s.PlannedOn(wd)
				if s.IsGym() {
					if !planned && !isDone {
						continue
					}
					url := fmt.Sprintf("/log/%d?date=%s", s.ID, ds)
					if isDone {
						url = fmt.Sprintf("/log/%d?date=%s", wk.SessionID, ds)
					}
					dv.Chips = append(dv.Chips, chip{Kind: "gym", Label: s.Name, Date: ds, URL: url, Done: isDone, Planned: planned})
				} else {
					if !planned && !isDone && !canTick {
						continue
					}
					sid := s.ID
					if isDone {
						sid = wk.SessionID
					}
					dv.Chips = append(dv.Chips, chip{Kind: s.Kind, Label: s.Name, Date: ds, SessionID: sid, Done: isDone, Planned: planned, Toggle: canTick})
				}
				shown[key] = true
			}
		}
		for _, wk := range logged[ds] { // done under a session no longer in the routine
			if shown[sessionKey(wk.Kind, wk.SessionName)] {
				continue
			}
			c := chip{Kind: wk.Kind, Label: wk.SessionName, Date: ds, SessionID: wk.SessionID, Done: true, Toggle: canTick}
			if wk.Kind == "gym" {
				c.URL, c.Toggle = fmt.Sprintf("/log/%d?date=%s", wk.SessionID, ds), false
			}
			dv.Chips = append(dv.Chips, c)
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

	// Totals against the routine in force at the end of the week.
	ref := routines[to]
	if ref == nil {
		ref = routines[from]
	}
	data.Totals = []string{fmt.Sprintf("Training %s h · load %d", hm(rideSec), rideLoad)}
	if ref != nil {
		byKind := map[string]int{}
		for key, n := range done {
			byKind[strings.SplitN(key, "|", 2)[0]] += n
		}
		var parts []string
		for _, k := range kinds {
			if t := ref.Targets[k.Key]; t > 0 || byKind[k.Key] > 0 {
				parts = append(parts, fmt.Sprintf("%s %d/%d", k.Label, byKind[k.Key], t))
			}
		}
		data.Totals = append(data.Totals, strings.Join(parts, " · "))
	}
	a.render(w, r, "week", page{Title: "Week", Tab: "week", Data: data})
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
	u := uid(r)
	list, err := progressList(a.db, u)
	if err != nil {
		a.fail(w, err)
		return
	}
	data := progressData{}
	if len(list) == 0 {
		a.render(w, r, "progress", page{Title: "Progress", Tab: "progress", Data: data})
		return
	}
	sel := list[0]
	if id, err := strconv.ParseInt(r.FormValue("ex"), 10, 64); err == nil {
		for _, e := range list {
			if e.ID == id {
				sel = e
			}
		}
	}
	data.Name = sel.Name
	for _, e := range list {
		data.Options = append(data.Options, progressOpt{ID: e.ID, Name: e.Name, Selected: e.ID == sel.ID})
	}
	h, err := history(a.db, u, sel.ID, "")
	if err != nil {
		a.fail(w, err)
		return
	}
	useKg := false
	for _, l := range h {
		for _, s := range l.Sets {
			if s.Kg > 0 {
				useKg = true
			}
		}
	}
	var pts []point
	bestKg, bestReps, bestDate := -1.0, 0, ""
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
	a.render(w, r, "progress", page{Title: "Progress", Tab: "progress", Data: data})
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
