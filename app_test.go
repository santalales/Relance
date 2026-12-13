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

func TestNextTarget(t *testing.T) {
	fs := Exercise{Name: "Front Squat", Sets: 3, StepKg: 2.5, RepTop: 6, RepAfterStep: 4, MaxKg: 80}
	plain := Exercise{Name: "Calf Raise", Sets: 3, StepKg: 2.5}
	cases := []struct {
		name string
		ex   Exercise
		last []SetRec
		want string
	}{
		{"front squat builds reps first", fs, []SetRec{{1, 70, 5}, {2, 70, 5}, {3, 70, 5}}, "70 × 6"},
		{"front squat steps up at 6", fs, []SetRec{{1, 70, 6}, {2, 70, 6}, {3, 70, 6}}, "72.5 × 4"},
		{"front squat cap", fs, []SetRec{{1, 80, 6}, {2, 80, 6}, {3, 80, 6}}, "80 × 6"},
		{"all sets matched: add weight", plain, []SetRec{{1, 65, 15}, {2, 65, 15}, {3, 65, 15}}, "67.5 × 15"},
		{"missed reps: repeat", plain, []SetRec{{1, 30, 8}, {2, 30, 8}, {3, 30, 7}}, "30 × 8"},
		{"mixed weights: match the top", plain, []SetRec{{1, 50, 10}, {2, 60, 8}, {3, 52.5, 10}}, "60 × 8"},
		{"bodyweight adds a rep", plain, []SetRec{{1, 0, 8}, {2, 0, 8}, {3, 0, 8}}, "BW × 9"},
	}
	for _, c := range cases {
		if got := targetText(nextTarget(c.ex, c.last)); got != c.want {
			t.Errorf("%s: got %q, want %q", c.name, got, c.want)
		}
	}
	if nextTarget(plain, nil).Known {
		t.Error("no history should give an unknown target")
	}
}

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
	loc, _ := time.LoadLocation("Asia/Jerusalem")
	app := &App{cfg: Config{TZ: "Asia/Jerusalem"}, db: db, loc: loc, now: func() time.Time { return now }}
	app.pages = mustPages()
	app.iv = newIntervals(app.cfg, db)
	return app
}

func TestNextGymIsNearestUnlogged(t *testing.T) {
	loc, _ := time.LoadLocation("Asia/Jerusalem")
	// Sunday 13 Dec 2026: upper body was logged today, so next is Tuesday's lower body.
	app := testApp(t, time.Date(2026, 12, 13, 14, 0, 0, 0, loc))
	ng, err := nextGym(app.db, app.today())
	if err != nil {
		t.Fatal(err)
	}
	if ng == nil || ng.Session != "lower" || ng.Date.Format(dateFmt) != "2026-12-15" {
		t.Fatalf("got %+v, want lower on 2026-12-15", ng)
	}
}

func TestPages(t *testing.T) {
	loc, _ := time.LoadLocation("Asia/Jerusalem")
	app := testApp(t, time.Date(2026, 12, 13, 14, 0, 0, 0, loc))
	h := app.routes()
	get := func(path string) string {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest("GET", path, nil))
		if rec.Code != 200 {
			t.Fatalf("GET %s: %d %s", path, rec.Code, rec.Body.String())
		}
		return rec.Body.String()
	}
	if body := get("/"); !strings.Contains(body, "Lower body") || !strings.Contains(body, "70 × 6 · 3 sets") {
		t.Errorf("today page missing next session:\n%s", body)
	}
	if body := get("/week"); !strings.Contains(body, "Upper body") {
		t.Errorf("week page missing today's gym session")
	}
	if body := get("/progress"); !strings.Contains(body, "<svg") || !strings.Contains(body, "Front Squat") {
		t.Errorf("progress page missing chart")
	}
	if body := get("/log/lower?date=2026-12-15"); !strings.Contains(body, `value="70"`) {
		t.Errorf("log form not prefilled")
	}
	for _, p := range []string{"/manifest.webmanifest", "/sw.js", "/static/app.css", "/healthz"} {
		get(p)
	}

	// Toggle a habit on, then off.
	post := func(form url.Values) string {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest("POST", "/habit", strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		h.ServeHTTP(rec, req)
		return strings.TrimSpace(rec.Body.String())
	}
	f := url.Values{"date": {"2026-12-13"}, "habit": {"foam"}}
	if got := post(f); got != `{"on":true}` {
		t.Errorf("toggle on: %s", got)
	}
	if got := post(f); got != `{"on":false}` {
		t.Errorf("toggle off: %s", got)
	}
	// Future dates can't be ticked.
	rec := httptest.NewRecorder()
	req := httptest.NewRequest("POST", "/habit", strings.NewReader("date=2026-12-20&habit=foam"))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Errorf("future tick: got %d", rec.Code)
	}

	// Log Tuesday's lower body session; the next session moves to next Sunday.
	form := url.Values{"date": {"2026-12-15"}, "rpe": {"7"}}
	exs, _ := exercisesFor(app.db, "lower")
	for _, ex := range exs {
		for n := 1; n <= 3; n++ {
			form.Set("w_"+itoa(ex.ID)+"_"+itoa(int64(n)), "70")
			form.Set("r_"+itoa(ex.ID)+"_"+itoa(int64(n)), "6")
		}
	}
	rec = httptest.NewRecorder()
	req = httptest.NewRequest("POST", "/log/lower", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("save: %d %s", rec.Code, rec.Body.String())
	}
	ng, _ := nextGym(app.db, app.today())
	if ng == nil || ng.Session != "upper" || ng.Date.Format(dateFmt) != "2026-12-20" {
		t.Errorf("after logging lower: got %+v", ng)
	}
}

func TestAuth(t *testing.T) {
	loc, _ := time.LoadLocation("Asia/Jerusalem")
	app := testApp(t, time.Date(2026, 12, 13, 14, 0, 0, 0, loc))
	app.cfg.Passcode, app.cfg.Secret = "1234", "s3cret"
	h := app.routes()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/", nil))
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("unauthenticated GET /: %d", rec.Code)
	}
	rec = httptest.NewRecorder()
	req := httptest.NewRequest("POST", "/login", strings.NewReader("passcode=1234"))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	h.ServeHTTP(rec, req)
	cookies := rec.Result().Cookies()
	if rec.Code != http.StatusSeeOther || len(cookies) == 0 {
		t.Fatalf("login: %d", rec.Code)
	}
	rec = httptest.NewRecorder()
	req = httptest.NewRequest("GET", "/", nil)
	req.AddCookie(cookies[0])
	h.ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("signed-in GET /: %d", rec.Code)
	}
}

func itoa(v int64) string { return strconv.FormatInt(v, 10) }

func TestIntervalsSync(t *testing.T) {
	loc, _ := time.LoadLocation("Asia/Jerusalem")
	app := testApp(t, time.Date(2026, 12, 13, 14, 0, 0, 0, loc))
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
	app.iv.key, app.iv.base = "k", srv.URL
	if err := app.iv.Sync(t.Context(), "2026-12-06", "2026-12-19"); err != nil {
		t.Fatal(err)
	}
	acts, err := activitiesBetween(app.db, "2026-12-06", "2026-12-19")
	if err != nil {
		t.Fatal(err)
	}
	if len(acts["2026-12-12"]) != 1 || acts["2026-12-12"][0].Load != 221 {
		t.Errorf("ride not cached: %+v", acts)
	}
	if len(acts["2026-12-13"]) != 0 {
		t.Errorf("gym from intervals should be hidden: %+v", acts["2026-12-13"])
	}
	if len(acts["2026-12-14"]) != 1 || !acts["2026-12-14"][0].Planned {
		t.Errorf("planned workout missing: %+v", acts["2026-12-14"])
	}
	week := func(path string) string {
		rec := httptest.NewRecorder()
		app.routes().ServeHTTP(rec, httptest.NewRequest("GET", path, nil))
		return rec.Body.String()
	}
	if !strings.Contains(week("/week"), "DROPS Z4 4x5&#39;") {
		t.Errorf("week page missing the planned ride")
	}
	if !strings.Contains(week("/week?start=2026-12-06"), "load 221") {
		t.Errorf("last week's page missing the ride")
	}
}
