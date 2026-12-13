package main

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

var jlm, _ = time.LoadLocation("Asia/Jerusalem")

func at(y int, m time.Month, d int) time.Time { return time.Date(y, m, d, 14, 0, 0, 0, jlm) }

func testApp(t *testing.T, now time.Time) *App {
	t.Helper()
	db, err := openDB(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	if err := migrate(db); err != nil {
		t.Fatal(err)
	}
	if err := seed(db); err != nil {
		t.Fatal(err)
	}
	app := &App{cfg: Config{TZ: "Asia/Jerusalem"}, db: db, loc: jlm, now: func() time.Time { return now }}
	app.pages = mustPages()
	app.iv = newIntervals(app.cfg, db)
	return app
}

func call(t *testing.T, h http.Handler, method, path string, form url.Values) *httptest.ResponseRecorder {
	t.Helper()
	var req *http.Request
	if form != nil {
		req = httptest.NewRequest(method, path, strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	} else {
		req = httptest.NewRequest(method, path, nil)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func get(t *testing.T, h http.Handler, path string) string {
	t.Helper()
	rec := call(t, h, "GET", path, nil)
	if rec.Code != 200 {
		t.Fatalf("GET %s: %d %s", path, rec.Code, rec.Body.String())
	}
	return rec.Body.String()
}

func sessionNamed(t *testing.T, app *App, name string) Session {
	t.Helper()
	r, err := activeRoutine(app.db)
	if err != nil || r == nil {
		t.Fatalf("active routine: %v", err)
	}
	for _, s := range r.Sessions {
		if s.Name == name {
			return s
		}
	}
	t.Fatalf("no session %q", name)
	return Session{}
}

func TestNextTarget(t *testing.T) {
	fs := SessionExercise{Exercise: Exercise{Name: "Front Squat", StepKg: 2.5}, Sets: 3, Reps: 6, MaxKg: 80}
	calf := SessionExercise{Exercise: Exercise{Name: "Calf Raise", StepKg: 2.5}, Sets: 3, Reps: 15}
	row := SessionExercise{Exercise: Exercise{Name: "Row", StepKg: 2.5}, Sets: 3, Reps: 8}
	pull := SessionExercise{Exercise: Exercise{Name: "Pull-up", StepKg: 2.5}, Sets: 3, Reps: 8}
	cases := []struct {
		name string
		se   SessionExercise
		last []SetRec
		want string
	}{
		{"builds reps to the target", fs, []SetRec{{1, 70, 5}, {2, 70, 5}, {3, 70, 5}}, "70 × 6"},
		{"steps up at the target", fs, []SetRec{{1, 70, 6}, {2, 70, 6}, {3, 70, 6}}, "72.5 × 6"},
		{"respects the cap", fs, []SetRec{{1, 80, 6}, {2, 80, 6}, {3, 80, 6}}, "80 × 6"},
		{"all sets hit: add weight", calf, []SetRec{{1, 65, 15}, {2, 65, 15}, {3, 65, 15}}, "67.5 × 15"},
		{"mixed weights: match the top", row, []SetRec{{1, 50, 10}, {2, 60, 8}, {3, 52.5, 10}}, "60 × 8"},
		{"bodyweight adds a rep", pull, []SetRec{{1, 0, 8}, {2, 0, 8}, {3, 0, 8}}, "BW × 9"},
		{"fewer sets than planned: repeat", calf, []SetRec{{1, 65, 15}, {2, 65, 15}}, "65 × 15"},
	}
	for _, c := range cases {
		if got := targetText(nextTarget(c.se, c.last)); got != c.want {
			t.Errorf("%s: got %q, want %q", c.name, got, c.want)
		}
	}
}

func TestNextGym(t *testing.T) {
	// Sunday 13 Dec: upper body was logged today, so next is Tuesday's lower body.
	app := testApp(t, at(2026, 12, 13))
	act, _ := activeRoutine(app.db)
	ng, err := nextGym(app.db, act, app.today())
	if err != nil {
		t.Fatal(err)
	}
	if ng == nil || ng.Session.Name != "Lower body" || ng.Date.Format(dateFmt) != "2026-12-15" || ng.Overdue {
		t.Fatalf("got %+v, want Lower body on 2026-12-15", ng)
	}
	// Wednesday 16 Dec with Tuesday's session not logged: it shows as missed, today.
	app.now = func() time.Time { return at(2026, 12, 16) }
	ng, _ = nextGym(app.db, act, app.today())
	if ng == nil || ng.Session.Name != "Lower body" || !ng.Overdue {
		t.Fatalf("got %+v, want overdue Lower body", ng)
	}
}

func TestPagesAndLogging(t *testing.T) {
	app := testApp(t, at(2026, 12, 13))
	h := app.routes()
	if body := get(t, h, "/"); !strings.Contains(body, "Lower body") || !strings.Contains(body, "70 × 6 · 3 sets") || !strings.Contains(body, "0/3 this week") {
		t.Errorf("today page:\n%s", body)
	}
	if body := get(t, h, "/week"); !strings.Contains(body, "Upper body 1/1") {
		t.Errorf("week page totals missing:\n%s", body)
	}
	if body := get(t, h, "/progress"); !strings.Contains(body, "<svg") || !strings.Contains(body, `<optgroup label="Quads">`) {
		t.Errorf("progress page:\n%s", body)
	}
	lower := sessionNamed(t, app, "Lower body")
	if body := get(t, h, "/log/"+strconv.FormatInt(lower.ID, 10)+"?date=2026-12-15"); !strings.Contains(body, `value="70"`) {
		t.Errorf("log form not prefilled")
	}
	for _, p := range []string{"/routine", "/settings", "/manifest.webmanifest", "/sw.js", "/static/app.css", "/healthz"} {
		get(t, h, p)
	}

	// Recovery: tick, untick, and no ticking the future.
	physio := app.mustItem(t, "Physio")
	f := url.Values{"date": {"2026-12-13"}, "item": {physio}}
	if got := strings.TrimSpace(call(t, h, "POST", "/recovery", f).Body.String()); got != `{"on":true}` {
		t.Errorf("tick: %s", got)
	}
	if body := get(t, h, "/"); !strings.Contains(body, "1/3 this week") {
		t.Errorf("tick not counted")
	}
	if got := strings.TrimSpace(call(t, h, "POST", "/recovery", f).Body.String()); got != `{"on":false}` {
		t.Errorf("untick: %s", got)
	}
	if rec := call(t, h, "POST", "/recovery", url.Values{"date": {"2026-12-20"}, "item": {physio}}); rec.Code != http.StatusBadRequest {
		t.Errorf("future tick: %d", rec.Code)
	}

	// Log Tuesday's lower body; the next session moves to next Sunday's upper.
	form := url.Values{"date": {"2026-12-15"}, "rpe": {"7"}}
	for _, se := range lower.Exercises {
		for n := 1; n <= 3; n++ {
			form.Set("w_"+strconv.FormatInt(se.Exercise.ID, 10)+"_"+strconv.Itoa(n), "70")
			form.Set("r_"+strconv.FormatInt(se.Exercise.ID, 10)+"_"+strconv.Itoa(n), "6")
		}
	}
	if rec := call(t, h, "POST", "/log/"+strconv.FormatInt(lower.ID, 10), form); rec.Code != http.StatusSeeOther {
		t.Fatalf("save: %d %s", rec.Code, rec.Body.String())
	}
	act, _ := activeRoutine(app.db)
	ng, _ := nextGym(app.db, act, app.today())
	if ng == nil || ng.Session.Name != "Upper body" || ng.Date.Format(dateFmt) != "2026-12-20" {
		t.Errorf("after logging lower: got %+v", ng)
	}
}

func (a *App) mustItem(t *testing.T, name string) string {
	var id int64
	if err := a.db.QueryRow(`SELECT id FROM recovery_items WHERE name=?`, name).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return strconv.FormatInt(id, 10)
}

// Changing the routine keeps the old one, its workouts and the history.
func TestRoutineVersioning(t *testing.T) {
	app := testApp(t, at(2026, 12, 20))
	h := app.routes()
	oldLower := sessionNamed(t, app, "Lower body")

	if rec := call(t, h, "POST", "/routine/draft", url.Values{}); rec.Code != http.StatusSeeOther {
		t.Fatalf("draft: %d", rec.Code)
	}
	get(t, h, "/routine/edit")
	dr, _ := draftRoutine(app.db)
	if dr == nil || len(dr.Sessions) != 2 {
		t.Fatalf("draft not copied: %+v", dr)
	}
	// Edits only reach the draft.
	if rec := call(t, h, "POST", "/routine/edit/session/"+strconv.FormatInt(oldLower.ID, 10), url.Values{"name": {"Hacked"}}); rec.Code != http.StatusBadRequest {
		t.Errorf("editing the active routine should be refused: %d", rec.Code)
	}
	var newLower Session
	for _, s := range dr.Sessions {
		if s.Name == "Lower body" {
			newLower = s
		}
	}
	sid := strconv.FormatInt(newLower.ID, 10)
	call(t, h, "POST", "/routine/edit/session/"+sid, url.Values{"name": {"Legs"}, "per_week": {"1"}, "days": {"2", "4"}})
	var bulgarian int64
	_ = app.db.QueryRow(`SELECT id FROM exercises WHERE name='Bulgarian Split Squat'`).Scan(&bulgarian)
	call(t, h, "POST", "/routine/edit/session/"+sid+"/add", url.Values{"ex": {strconv.FormatInt(bulgarian, 10)}})
	get(t, h, "/routine/edit/session/"+sid+"/add")
	call(t, h, "POST", "/routine/edit/recovery/add", url.Values{"name": {"Mobility"}})
	call(t, h, "POST", "/routine/edit/session/"+sid+"/new-exercise", url.Values{"name": {"Copenhagen Plank"}, "muscle": {"Core"}, "step": {"0"}})

	if rec := call(t, h, "POST", "/routine/edit/activate", url.Values{}); rec.Code != http.StatusSeeOther {
		t.Fatalf("activate: %d", rec.Code)
	}
	act, _ := activeRoutine(app.db)
	legs := sessionNamed(t, app, "Legs")
	if act.Start != "2026-12-20" || legs.PerWeek != 2 || len(legs.Days) != 2 || len(legs.Exercises) != 6 {
		t.Fatalf("new routine wrong: start %s, legs %+v", act.Start, legs)
	}
	past, _ := pastRoutines(app.db)
	if len(past) != 1 || past[0].End != "2026-12-20" {
		t.Fatalf("old routine not archived: %+v", past)
	}
	// Old workouts still point at the old sessions and show in the week they were done.
	if body := get(t, h, "/week?start=2026-12-06"); !strings.Contains(body, "Lower body") {
		t.Errorf("old week lost its session")
	}
	// Front squat history carries over to the new routine's target.
	var fs SessionExercise
	for _, se := range legs.Exercises {
		if se.Exercise.Name == "Front Squat" {
			fs = se
		}
	}
	last, _, _ := lastSets(app.db, fs.Exercise.ID, "")
	if targetText(nextTarget(fs, last)) != "70 × 6" {
		t.Errorf("history lost across routines")
	}
	if body := get(t, h, "/routine"); !strings.Contains(body, "Previous routines") {
		t.Errorf("routine page missing history")
	}
}

func TestSettings(t *testing.T) {
	app := testApp(t, at(2026, 12, 13))
	h := app.routes()
	call(t, h, "POST", "/settings/theme", url.Values{"theme": {"dark"}})
	if body := get(t, h, "/"); !strings.Contains(body, `data-theme="dark"`) {
		t.Errorf("theme not applied")
	}
	// Show only Front Squat in Progress.
	var fs int64
	_ = app.db.QueryRow(`SELECT id FROM exercises WHERE name='Front Squat'`).Scan(&fs)
	call(t, h, "POST", "/settings/progress", url.Values{"show": {strconv.FormatInt(fs, 10)}})
	body := get(t, h, "/progress")
	if !strings.Contains(body, "Front Squat") || strings.Contains(body, "Calf Raise") {
		t.Errorf("progress picker not filtered")
	}
}

func TestAuth(t *testing.T) {
	app := testApp(t, at(2026, 12, 13))
	app.cfg.Passcode, app.cfg.Secret = "1234", "s3cret"
	h := app.routes()
	if rec := call(t, h, "GET", "/", nil); rec.Code != http.StatusSeeOther {
		t.Fatalf("unauthenticated GET /: %d", rec.Code)
	}
	rec := call(t, h, "POST", "/login", url.Values{"passcode": {"1234"}})
	cookies := rec.Result().Cookies()
	if rec.Code != http.StatusSeeOther || len(cookies) == 0 {
		t.Fatalf("login: %d", rec.Code)
	}
	req := httptest.NewRequest("GET", "/", nil)
	req.AddCookie(cookies[0])
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	if rr.Code != 200 {
		t.Fatalf("signed-in GET /: %d", rr.Code)
	}
}

func TestIntervalsSync(t *testing.T) {
	app := testApp(t, at(2026, 12, 13))
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if u, p, _ := r.BasicAuth(); u != "API_KEY" || p != "k" {
			w.WriteHeader(401)
			return
		}
		switch {
		case strings.HasSuffix(r.URL.Path, "/activities"):
			_, _ = w.Write([]byte(`[{"id":"i1","start_date_local":"2026-12-12T06:11:33","type":"Ride","name":"Morning Ride","moving_time":12067,"icu_training_load":221,"distance":98816.57},
			{"id":"i2","start_date_local":"2026-12-13T08:41:07","type":"WeightTraining","name":"Strength Training","moving_time":4226,"icu_training_load":26}]`))
		case strings.HasSuffix(r.URL.Path, "/events"):
			_, _ = w.Write([]byte(`[{"id":99,"start_date_local":"2026-12-14T00:00:00","category":"WORKOUT","type":"Ride","name":"DROPS Z4 4x5'","moving_time":4500,"icu_training_load":70},
			{"id":100,"start_date_local":"2026-12-14T00:00:00","category":"NOTE","name":"note"}]`))
		}
	}))
	defer srv.Close()
	app.iv.base = srv.URL
	h := app.routes()
	// Connect from Settings; that syncs straight away.
	call(t, h, "POST", "/settings/intervals", url.Values{"athlete": {"i423989"}, "key": {"k"}})
	if !app.iv.Enabled() {
		t.Fatal("not connected")
	}
	if err := app.iv.Sync(t.Context(), "2026-12-06", "2026-12-19"); err != nil {
		t.Fatal(err)
	}
	acts, _ := activitiesBetween(app.db, "2026-12-06", "2026-12-19")
	if len(acts["2026-12-12"]) != 1 || acts["2026-12-12"][0].Load != 221 {
		t.Errorf("ride not cached: %+v", acts)
	}
	if len(acts["2026-12-13"]) != 0 {
		t.Errorf("gym from intervals should be hidden")
	}
	if !strings.Contains(get(t, h, "/week"), "DROPS Z4 4x5&#39;") {
		t.Errorf("week page missing the planned ride")
	}
	if !strings.Contains(get(t, h, "/week?start=2026-12-06"), "load 221") {
		t.Errorf("last week's page missing the ride")
	}
	if !strings.Contains(get(t, h, "/settings"), "Connected") {
		t.Errorf("settings should show connected")
	}
}
