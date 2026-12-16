package main

import (
	"math"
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
	seedFixture(t, db)
	app := &App{cfg: Config{TZ: "Asia/Jerusalem"}, db: db, loc: jlm, now: func() time.Time { return now }}
	app.pages = mustPages()
	app.iv = newIntervals(db)
	// The first account owns the seeded routine and history.
	if id, err := createUser(db, "roy", "password1"); err != nil || id != ownerID {
		t.Fatalf("owner account: %d %v", id, err)
	}
	return app
}

// as returns the app's handler with a user signed in.
func as(t *testing.T, app *App, id int64) http.Handler {
	t.Helper()
	token := "test-token-" + strconv.FormatInt(id, 10)
	if _, err := app.db.Exec(`INSERT OR IGNORE INTO logins (token_hash, user_id, expires_at) VALUES (?,?,?)`,
		tokenHash(token), id, time.Now().Add(time.Hour).UTC().Format(time.RFC3339)); err != nil {
		t.Fatal(err)
	}
	h := app.routes()
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.AddCookie(&http.Cookie{Name: authCookie, Value: token})
		h.ServeHTTP(w, r)
	})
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
	r, err := activeRoutine(app.db, ownerID)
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

func dueNames(t *testing.T, app *App, d time.Time) string {
	t.Helper()
	act, _ := activeRoutine(app.db, ownerID)
	due, err := dueSets(app.db, ownerID, act, d, app.today(), app.firstDay(ownerID))
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, s := range due {
		names = append(names, s.Name)
	}
	return strings.Join(names, ",")
}

func TestDueSets(t *testing.T) {
	// Sunday 13 Dec: upper body is planned today; Tuesday's lower body isn't shown yet.
	app := testApp(t, at(2026, 12, 13))
	if got := dueNames(t, app, app.today()); got != "Upper body" {
		t.Fatalf("today: got %q", got)
	}
	if got := dueNames(t, app, at(2026, 12, 15)); got != "Lower body" {
		t.Fatalf("Tuesday: got %q", got)
	}
	if got := dueNames(t, app, at(2026, 12, 14)); got != "" {
		t.Fatalf("Monday: got %q", got)
	}
	// Wednesday 16 Dec with Tuesday's session not logged: it shows as missed, today.
	app.now = func() time.Time { return at(2026, 12, 16) }
	if got := dueNames(t, app, app.today()); got != "Lower body" {
		t.Fatalf("Wednesday: got %q", got)
	}
}

func TestPagesAndLogging(t *testing.T) {
	app := testApp(t, at(2026, 12, 13))
	h := as(t, app, ownerID)
	body := get(t, h, "/")
	if !strings.Contains(body, "Upper body") || !strings.Contains(body, "0/3 this week") || !strings.Contains(body, "Crab walk with band") {
		t.Errorf("today page:\n%s", body)
	}
	if strings.Contains(body, "Lower body</h2>") {
		t.Errorf("today shows Tuesday's workout")
	}
	if strings.Contains(body, "+2.5 kg") || strings.Contains(body, "Aim for") {
		t.Errorf("today page still coaches")
	}
	if body := get(t, h, "/?date=2026-12-15"); !strings.Contains(body, "Lower body</h2>") || !strings.Contains(body, "Planned") {
		t.Errorf("Tuesday's page:\n%s", body)
	}
	if body := get(t, h, "/week"); !strings.Contains(body, "Gym 1/2") || !strings.Contains(body, "Mobility 0/3") {
		t.Errorf("week page totals missing:\n%s", body)
	}
	if body := get(t, h, "/progress"); !strings.Contains(body, "Bench Press") || !strings.Contains(body, "Nothing logged yet") {
		t.Errorf("progress page:\n%s", body)
	}
	lower := sessionNamed(t, app, "Lower body")
	if body := get(t, h, "/log/"+strconv.FormatInt(lower.ID, 10)+"?date=2026-12-15"); !strings.Contains(body, `value="70"`) {
		t.Errorf("log form not prefilled")
	}
	for _, p := range []string{"/routine", "/settings", "/manifest.webmanifest", "/sw.js", "/static/app.css", "/healthz"} {
		get(t, h, p)
	}

	// Ticks: on, off, no future dates, no gym sessions.
	physio := strconv.FormatInt(sessionNamed(t, app, "Physio").ID, 10)
	f := url.Values{"date": {"2026-12-13"}, "session": {physio}}
	if got := strings.TrimSpace(call(t, h, "POST", "/done", f).Body.String()); got != `{"on":true}` {
		t.Errorf("tick: %s", got)
	}
	if body := get(t, h, "/"); !strings.Contains(body, "1/3 this week") {
		t.Errorf("tick not counted")
	}
	if got := strings.TrimSpace(call(t, h, "POST", "/done", f).Body.String()); got != `{"on":false}` {
		t.Errorf("untick: %s", got)
	}
	// Any day can be logged, later days too.
	if got := strings.TrimSpace(call(t, h, "POST", "/done", url.Values{"date": {"2026-12-20"}, "session": {physio}}).Body.String()); got != `{"on":true}` {
		t.Errorf("future tick: %s", got)
	}
	if body := get(t, h, "/?date=2026-12-20"); !strings.Contains(body, `href="/extra?date=2026-12-20"`) || !strings.Contains(body, `data-date="2026-12-20"`) {
		t.Errorf("a later day can't be logged")
	}
	call(t, h, "POST", "/done", url.Values{"date": {"2026-12-20"}, "session": {physio}})
	if rec := call(t, h, "POST", "/done", url.Values{"date": {"not-a-date"}, "session": {physio}}); rec.Code != http.StatusBadRequest {
		t.Errorf("bad date: %d", rec.Code)
	}
	if rec := call(t, h, "POST", "/done", url.Values{"date": {"2026-12-13"}, "session": {strconv.FormatInt(sessionNamed(t, app, "Upper body").ID, 10)}}); rec.Code != http.StatusBadRequest {
		t.Errorf("gym tick: %d", rec.Code)
	}

	// Log Tuesday's lower body; the next session moves to next Sunday's upper.
	form := url.Values{"date": {"2026-12-15"}, "rpe": {"7"}}
	for _, se := range lower.Exercises {
		form.Add("ex", strconv.FormatInt(se.Exercise.ID, 10))
		form.Set("n_"+strconv.FormatInt(se.Exercise.ID, 10), "3")
		for n := 1; n <= 3; n++ {
			form.Set("w_"+strconv.FormatInt(se.Exercise.ID, 10)+"_"+strconv.Itoa(n), "70")
			form.Set("r_"+strconv.FormatInt(se.Exercise.ID, 10)+"_"+strconv.Itoa(n), "6")
		}
	}
	if rec := call(t, h, "POST", "/log/"+strconv.FormatInt(lower.ID, 10), form); rec.Code != http.StatusSeeOther {
		t.Fatalf("save: %d %s", rec.Code, rec.Body.String())
	}
	if body := get(t, h, "/?date=2026-12-15"); !strings.Contains(body, "70 × 6/6/6") || !strings.Contains(body, ">Done<") {
		t.Errorf("logged workout not on its day")
	}
	app.now = func() time.Time { return at(2026, 12, 16) }
	if got := dueNames(t, app, app.today()); got != "" {
		t.Errorf("after logging lower: got %q", got)
	}
}

// Changing the routine keeps the old one, its workouts and the history.
func TestRoutineVersioning(t *testing.T) {
	app := testApp(t, at(2026, 12, 20))
	h := as(t, app, ownerID)
	oldLower := sessionNamed(t, app, "Lower body")

	if rec := call(t, h, "POST", "/routine/draft", url.Values{}); rec.Code != http.StatusSeeOther {
		t.Fatalf("draft: %d", rec.Code)
	}
	get(t, h, "/routine/edit")
	dr, _ := draftRoutine(app.db, ownerID)
	if dr == nil || len(dr.Sessions) != 5 {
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
	call(t, h, "POST", "/routine/edit/session/"+sid, url.Values{"name": {"Legs"}, "schedule": {"days"}, "per_week": {"1"}, "days": {"2", "4"}})
	var bulgarian int64
	_ = app.db.QueryRow(`SELECT id FROM exercises WHERE name='Bulgarian Split Squat'`).Scan(&bulgarian)
	call(t, h, "POST", "/routine/edit/session/"+sid+"/add", url.Values{"ex": {strconv.FormatInt(bulgarian, 10)}})
	get(t, h, "/routine/edit/session/"+sid+"/add")
	// The three editor steps render.
	if body := get(t, h, "/routine/edit"); !strings.Contains(body, "Upper body, Legs") {
		t.Errorf("overview missing gym workouts:\n%s", body)
	}
	if body := get(t, h, "/routine/edit/gym"); !strings.Contains(body, "Goal: 2 a week") {
		t.Errorf("gym page:\n%s", body)
	}
	if body := get(t, h, "/routine/edit/session/"+sid); !strings.Contains(body, "Front Squat") {
		t.Errorf("workout page")
	}
	// Goal per type, and one workout done twice a week from the +/- on the type page.
	call(t, h, "POST", "/routine/edit/target", url.Values{"kind": {"gym"}, "per_week": {"3"}})
	var upper int64
	_ = app.db.QueryRow(`SELECT s.id FROM sessions s JOIN routines r ON r.id=s.routine_id WHERE r.status='draft' AND s.name='Upper body'`).Scan(&upper)
	if rec := call(t, h, "POST", "/routine/edit/session/"+strconv.FormatInt(upper, 10)+"/count", url.Values{"per_week": {"2"}}); rec.Header().Get("Location") != "/routine/edit/gym" {
		t.Errorf("count: %d %s", rec.Code, rec.Header().Get("Location"))
	}
	call(t, h, "POST", "/routine/edit/session/"+sid+"/new-exercise", url.Values{"name": {"Copenhagen Plank"}, "muscle": {"Core"}, "step": {"0"}})
	// A new mobility list, 2 times a week, with a typed exercise that isn't in the library.
	rec := call(t, h, "POST", "/routine/edit/session/add", url.Values{"kind": {"mobility"}, "name": {"Mobility"}})
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("add list: %d", rec.Code)
	}
	var mob int64
	_ = app.db.QueryRow(`SELECT s.id FROM sessions s JOIN routines r ON r.id=s.routine_id WHERE r.status='draft' AND s.kind='mobility' ORDER BY s.id DESC LIMIT 1`).Scan(&mob)
	ms := strconv.FormatInt(mob, 10)
	call(t, h, "POST", "/routine/edit/session/"+ms, url.Values{"name": {"Mobility"}, "schedule": {"week"}, "per_week": {"2"}})
	call(t, h, "POST", "/routine/edit/session/"+ms+"/quick-add", url.Values{"name": {"Cat-cow"}})
	call(t, h, "POST", "/routine/edit/session/"+ms+"/quick-add", url.Values{"name": {"Couch-to-floor flow"}})
	// Typing an unknown gym exercise goes to the form that asks for its muscle.
	if rec := call(t, h, "POST", "/routine/edit/session/"+sid+"/quick-add", url.Values{"name": {"Sissy Squat"}}); !strings.Contains(rec.Header().Get("Location"), "new=Sissy") {
		t.Errorf("unknown gym exercise: %d %s", rec.Code, rec.Header().Get("Location"))
	}
	get(t, h, "/routine/edit")

	if rec := call(t, h, "POST", "/routine/edit/activate", url.Values{}); rec.Code != http.StatusSeeOther {
		t.Fatalf("activate: %d", rec.Code)
	}
	act, _ := activeRoutine(app.db, ownerID)
	legs := sessionNamed(t, app, "Legs")
	if act.Start != "2026-12-20" || legs.Target() != 2 || len(legs.Days) != 2 || len(legs.Exercises) != 6 {
		t.Fatalf("new routine wrong: start %s, legs %+v", act.Start, legs)
	}
	mobility := sessionNamed(t, app, "Mobility")
	if mobility.Kind != "mobility" || mobility.Target() != 2 || len(mobility.Exercises) != 2 {
		t.Fatalf("mobility list wrong: %+v", mobility)
	}
	if up := sessionNamed(t, app, "Upper body"); up.Schedule != "week" || up.Target() != 2 || act.Targets["gym"] != 3 {
		t.Fatalf("counts wrong: upper %+v, gym goal %d", up, act.Targets["gym"])
	}
	if body := get(t, h, "/"); !strings.Contains(body, "0/2 this week") {
		t.Errorf("mobility not on Today")
	}
	past, _ := pastRoutines(app.db, ownerID)
	if len(past) != 1 || past[0].End != "2026-12-20" {
		t.Fatalf("old routine not archived: %+v", past)
	}
	// Old workouts still point at the old sessions and show in the week they were done.
	if body := get(t, h, "/week?start=2026-12-06"); !strings.Contains(body, "Lower body") {
		t.Errorf("old week lost its session")
	}
	// Front squat history carries over to the new routine's log form.
	if body := get(t, h, "/log/"+strconv.FormatInt(legs.ID, 10)+"?date=2026-12-22"); !strings.Contains(body, `value="70"`) {
		t.Errorf("history lost across routines")
	}
	if body := get(t, h, "/routine"); !strings.Contains(body, "Previous routines") || !strings.Contains(body, "Use again") {
		t.Errorf("routine page missing history")
	}
	// Going back to the old routine: a copy becomes the draft, then the active one.
	if rec := call(t, h, "POST", "/routine/restore/"+strconv.FormatInt(past[0].ID, 10), url.Values{}); rec.Code != http.StatusSeeOther {
		t.Fatalf("restore: %d", rec.Code)
	}
	app.now = func() time.Time { return at(2026, 12, 27) }
	call(t, h, "POST", "/routine/edit/activate", url.Values{})
	sessionNamed(t, app, "Lower body")
	// (The routine in between had nothing logged, so it was simply replaced.)
	if past, _ := pastRoutines(app.db, ownerID); len(past) != 1 || past[0].Start != "2026-12-01" {
		t.Errorf("the old routine and its history should be kept: %+v", past)
	}
	// A workout can be switched to tap-when-done.
	call(t, h, "POST", "/routine/draft", url.Values{})
	dr, _ = draftRoutine(app.db, ownerID)
	call(t, h, "POST", "/routine/edit/session/"+strconv.FormatInt(dr.Sessions[0].ID, 10)+"/mode", url.Values{"mode": {"tick"}})
	if dr, _ = draftRoutine(app.db, ownerID); dr.Sessions[0].Mode != "tick" {
		t.Errorf("mode not saved")
	}
	// A restore of someone else's routine is refused.
	anaID, _ := createUser(app.db, "ana", "password2")
	if rec := call(t, as(t, app, anaID), "POST", "/routine/restore/"+strconv.FormatInt(past[0].ID, 10), url.Values{}); rec.Code != http.StatusNotFound {
		t.Errorf("ana restored roy's routine: %d", rec.Code)
	}
}

func TestSettings(t *testing.T) {
	app := testApp(t, at(2026, 12, 13))
	h := as(t, app, ownerID)
	call(t, h, "POST", "/settings/theme", url.Values{"theme": {"dark"}})
	if body := get(t, h, "/"); !strings.Contains(body, `data-theme="dark"`) {
		t.Errorf("theme not applied")
	}
	// Remove Bench Press, add Front Squat: it shows with its chart.
	id := func(name string) string {
		var v int64
		_ = app.db.QueryRow(`SELECT id FROM exercises WHERE kind='gym' AND name=?`, name).Scan(&v)
		return strconv.FormatInt(v, 10)
	}
	call(t, h, "POST", "/settings/progress", url.Values{"remove": {id("Bench Press")}})
	call(t, h, "POST", "/settings/progress", url.Values{"add": {id("Front Squat")}})
	list, _ := progressList(app.db, ownerID)
	if len(list) != 5 || list[0].Name != "Deadlift" || list[4].Name != "Front Squat" {
		t.Errorf("progress list: %+v", list)
	}
	if body := get(t, h, "/progress?ex="+id("Front Squat")); !strings.Contains(body, "<svg") || strings.Contains(body, ">Bench Press<") {
		t.Errorf("progress page after edit")
	}
	if body := get(t, h, "/settings"); !strings.Contains(body, `data-cat="legs"`) {
		t.Errorf("settings missing categories")
	}
}

func TestAuth(t *testing.T) {
	app := testApp(t, at(2026, 12, 13))
	h := app.routes()
	if rec := call(t, h, "GET", "/", nil); rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/login" {
		t.Fatalf("unauthenticated GET /: %d", rec.Code)
	}
	if rec := call(t, h, "POST", "/done", url.Values{}); rec.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated POST: %d", rec.Code)
	}
	if rec := call(t, h, "POST", "/login", url.Values{"name": {"roy"}, "password": {"wrong-one"}}); rec.Code != http.StatusUnauthorized {
		t.Fatalf("wrong password: %d", rec.Code)
	}
	rec := call(t, h, "POST", "/login", url.Values{"name": {"Roy"}, "password": {"password1"}})
	cookies := rec.Result().Cookies()
	if rec.Code != http.StatusSeeOther || len(cookies) == 0 {
		t.Fatalf("login: %d", rec.Code)
	}
	withCookie := func(method, path string) int {
		req := httptest.NewRequest(method, path, nil)
		req.AddCookie(cookies[0])
		rr := httptest.NewRecorder()
		h.ServeHTTP(rr, req)
		return rr.Code
	}
	if code := withCookie("GET", "/"); code != 200 {
		t.Fatalf("signed-in GET /: %d", code)
	}
	if code := withCookie("POST", "/logout"); code != http.StatusSeeOther {
		t.Fatalf("logout: %d", code)
	}
	if code := withCookie("GET", "/"); code != http.StatusSeeOther {
		t.Fatalf("after logout GET /: %d", code)
	}

	// Without SIGNUP_CODE, no account after the first.
	if rec := call(t, h, "POST", "/signup", url.Values{"name": {"ana"}, "password": {"password2"}}); rec.Code != http.StatusForbidden {
		t.Fatalf("signup without code configured: %d", rec.Code)
	}
	app.cfg.SignupCode = "join-me"
	if rec := call(t, h, "POST", "/signup", url.Values{"name": {"ana"}, "password": {"password2"}, "code": {"nope"}}); rec.Code != http.StatusBadRequest {
		t.Fatalf("signup with wrong code: %d", rec.Code)
	}
	if rec := call(t, h, "POST", "/signup", url.Values{"name": {"ROY"}, "password": {"password2"}, "code": {"join-me"}}); rec.Code != http.StatusBadRequest {
		t.Fatalf("taken name: %d", rec.Code)
	}
	if rec := call(t, h, "POST", "/signup", url.Values{"name": {"ana"}, "password": {"short"}, "code": {"join-me"}}); rec.Code != http.StatusBadRequest {
		t.Fatalf("short password: %d", rec.Code)
	}
	rec = call(t, h, "POST", "/signup", url.Values{"name": {"ana"}, "password": {"password2"}, "code": {"join-me"}})
	if rec.Code != http.StatusSeeOther || len(rec.Result().Cookies()) == 0 {
		t.Fatalf("signup: %d %s", rec.Code, rec.Body.String())
	}
}

// A second account sees none of the owner's data and can't change it.
func TestUsersAreSeparate(t *testing.T) {
	app := testApp(t, at(2026, 12, 13))
	roy := as(t, app, ownerID)
	call(t, roy, "POST", "/settings/intervals", url.Values{"athlete": {"i999999"}, "key": {"secret-key"}})
	call(t, roy, "POST", "/settings/theme", url.Values{"theme": {"dark"}})

	anaID, err := createUser(app.db, "ana", "password2")
	if err != nil {
		t.Fatal(err)
	}
	ana := as(t, app, anaID)
	if body := get(t, ana, "/"); !strings.Contains(body, "No routine yet") || strings.Contains(body, "Lower body") || strings.Contains(body, `data-theme="dark"`) {
		t.Errorf("ana's today page shows roy's data:\n%s", body)
	}
	if body := get(t, ana, "/settings"); strings.Contains(body, "i999999") || strings.Contains(body, "Connected") || strings.Contains(body, "backup") || !strings.Contains(body, "Signed in as ana") {
		t.Errorf("ana's settings:\n%s", body)
	}
	if body := get(t, ana, "/progress"); !strings.Contains(body, "Bench Press") || !strings.Contains(body, "Nothing logged yet") {
		t.Errorf("ana's progress page")
	}
	if body := get(t, ana, "/week?start=2026-12-06"); strings.Contains(body, "Lower body") || strings.Contains(body, "Upper body") {
		t.Errorf("ana sees roy's workouts")
	}
	lower := strconv.FormatInt(sessionNamed(t, app, "Lower body").ID, 10)
	physio := strconv.FormatInt(sessionNamed(t, app, "Physio").ID, 10)
	if rec := call(t, ana, "GET", "/log/"+lower, nil); rec.Code != http.StatusNotFound {
		t.Errorf("ana opened roy's session: %d", rec.Code)
	}
	if rec := call(t, ana, "POST", "/log/"+lower, url.Values{"delete": {"1"}, "date": {"2026-12-13"}}); rec.Code != http.StatusNotFound {
		t.Errorf("ana changed roy's log: %d", rec.Code)
	}
	if rec := call(t, ana, "POST", "/done", url.Values{"date": {"2026-12-13"}, "session": {physio}}); rec.Code != http.StatusBadRequest {
		t.Errorf("ana ticked roy's session: %d", rec.Code)
	}
	if rec := call(t, ana, "GET", "/backup.db", nil); rec.Code != http.StatusNotFound {
		t.Errorf("ana downloaded the database: %d", rec.Code)
	}

	// Roy's draft can't be edited by ana; ana's own routine works.
	call(t, roy, "POST", "/routine/draft", url.Values{})
	dr, _ := draftRoutine(app.db, ownerID)
	royDraft := strconv.FormatInt(dr.Sessions[0].ID, 10)
	if rec := call(t, ana, "POST", "/routine/edit/session/"+royDraft, url.Values{"name": {"Hacked"}}); rec.Code != http.StatusBadRequest {
		t.Errorf("ana edited roy's draft: %d", rec.Code)
	}
	call(t, ana, "POST", "/routine/draft", url.Values{})
	call(t, ana, "POST", "/routine/edit/session/add", url.Values{"kind": {"mobility"}, "name": {"Morning"}})
	anaDraft, _ := draftRoutine(app.db, anaID)
	if anaDraft == nil || len(anaDraft.Sessions) != 1 {
		t.Fatalf("ana's draft: %+v", anaDraft)
	}
	ms := strconv.FormatInt(anaDraft.Sessions[0].ID, 10)
	call(t, ana, "POST", "/routine/edit/session/"+ms+"/quick-add", url.Values{"name": {"Ana's own drill"}})
	call(t, ana, "POST", "/routine/edit/activate", url.Values{})
	if body := get(t, ana, "/"); !strings.Contains(body, "Morning") || !strings.Contains(body, "Ana&#39;s own drill") {
		t.Errorf("ana's routine not on her today page:\n%s", body)
	}
	if dr, _ := draftRoutine(app.db, ownerID); dr == nil || dr.Sessions[0].Name == "Hacked" {
		t.Errorf("roy's draft changed")
	}
	// Ana's own exercise isn't in roy's library.
	lib, _ := libraryExercises(app.db, ownerID, "mobility")
	for _, e := range lib {
		if e.Name == "Ana's own drill" {
			t.Errorf("ana's exercise leaked into roy's library")
		}
	}
	if body := get(t, roy, "/"); !strings.Contains(body, "Upper body") || strings.Contains(body, "Morning") {
		t.Errorf("roy's today page changed")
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
			_, _ = w.Write([]byte(`[{"id":"i1","start_date_local":"2026-12-12T06:11:33","type":"Ride","name":"Morning Ride","moving_time":12067,"icu_training_load":221,"distance":98816.57,"icu_weighted_avg_watts":231.4,"icu_intensity":78.5,"average_heartrate":141,"total_elevation_gain":1203,"icu_joules":2501000},
			{"id":"i2","start_date_local":"2026-12-13T08:41:07","type":"WeightTraining","name":"Strength Training","moving_time":4226,"icu_training_load":26}]`))
		case strings.HasSuffix(r.URL.Path, "/events"):
			_, _ = w.Write([]byte(`[{"id":99,"start_date_local":"2026-12-14T00:00:00","category":"WORKOUT","type":"Ride","name":"DROPS Z4 4x5'","moving_time":4500,"icu_training_load":70},
			{"id":100,"start_date_local":"2026-12-14T00:00:00","category":"NOTE","name":"note"}]`))
		}
	}))
	defer srv.Close()
	app.iv.base = srv.URL
	h := as(t, app, ownerID)
	// Connect from Settings; that syncs straight away.
	call(t, h, "POST", "/settings/intervals", url.Values{"athlete": {"i423989"}, "key": {"k"}})
	if !app.iv.Enabled(ownerID) {
		t.Fatal("not connected")
	}
	if err := app.iv.Sync(t.Context(), ownerID, "2026-12-06", "2026-12-19"); err != nil {
		t.Fatal(err)
	}
	acts, _ := activitiesBetween(app.db, ownerID, "2026-12-06", "2026-12-19")
	if len(acts["2026-12-12"]) != 1 || acts["2026-12-12"][0].Load != 221 {
		t.Errorf("ride not cached: %+v", acts)
	}
	if len(acts["2026-12-13"]) != 0 {
		t.Errorf("gym from intervals should be hidden")
	}
	if !strings.Contains(get(t, h, "/week"), "DROPS Z4 4x5&#39;") {
		t.Errorf("week page missing the planned ride")
	}
	if body := get(t, h, "/week?start=2026-12-06"); !strings.Contains(body, "Ride 03:21:07 · load 221") || !strings.Contains(body, "Ride · 03:21:07") {
		t.Errorf("last week's page missing the ride and its type:\n%s", body)
	}
	if body := get(t, h, "/?date=2026-12-12"); !strings.Contains(body, `href="/activity/i1"`) {
		t.Errorf("day page doesn't link the ride")
	}
	if body := get(t, h, "/?date=2026-12-14"); !strings.Contains(body, `href="https://intervals.icu/calendar/2026-12-14" target="_blank"`) {
		t.Errorf("day page doesn't link the planned ride to intervals.icu")
	}
	body := get(t, h, "/activity/i1")
	for _, want := range []string{"231 W", "0.79", "141 bpm", "1203 m", "2501 kJ", "98.8 km", "03:21:07"} {
		if !strings.Contains(body, want) {
			t.Errorf("activity page missing %q", want)
		}
	}
	if rec := call(t, as(t, app, mustUser(t, app, "ana")), "GET", "/activity/i1", nil); rec.Code != http.StatusNotFound {
		t.Errorf("ana opened roy's ride: %d", rec.Code)
	}
	if !strings.Contains(get(t, h, "/settings"), "Connected") {
		t.Errorf("settings should show connected")
	}
}

// Workouts outside the plan: a new one with sets, a new ticked one, and a
// planned workout on another day.
func TestExtraWorkouts(t *testing.T) {
	app := testApp(t, at(2026, 12, 14))
	h := as(t, app, ownerID)
	get(t, h, "/extra?date=2026-12-14")
	rec := call(t, h, "POST", "/extra", url.Values{"date": {"2026-12-14"}, "kind": {"gym"}, "mode": {"sets"}, "name": {"Hotel gym"}})
	loc := rec.Header().Get("Location")
	if rec.Code != http.StatusSeeOther || !strings.HasPrefix(loc, "/extra/") {
		t.Fatalf("create: %d %s", rec.Code, loc)
	}
	get(t, h, loc)
	var bench int64
	_ = app.db.QueryRow(`SELECT id FROM exercises WHERE name='Bench Press'`).Scan(&bench)
	sid := strings.Split(loc, "/")[2]
	rec = call(t, h, "POST", "/extra/"+sid+"/add?date=2026-12-14", url.Values{"ex": {strconv.FormatInt(bench, 10)}})
	if rec.Header().Get("Location") != "/log/"+sid+"?date=2026-12-14" {
		t.Fatalf("add: %s", rec.Header().Get("Location"))
	}
	if body := get(t, h, "/log/"+sid+"?date=2026-12-14"); !strings.Contains(body, "Bench Press") || !strings.Contains(body, "Add exercise") {
		t.Errorf("log form for extra")
	}
	b := strconv.FormatInt(bench, 10)
	call(t, h, "POST", "/log/"+sid, url.Values{"date": {"2026-12-14"}, "ex": {b}, "n_" + b: {"1"}, "w_" + b + "_1": {"60"}, "r_" + b + "_1": {"8"}})
	call(t, h, "POST", "/extra", url.Values{"date": {"2026-12-14"}, "kind": {"stretch"}, "mode": {"tick"}, "name": {"Evening stretch"}})
	body := get(t, h, "/?date=2026-12-14")
	if !strings.Contains(body, "Hotel gym") || !strings.Contains(body, "60 × 8") || !strings.Contains(body, "Evening stretch") {
		t.Errorf("extras not on the day:\n%s", body)
	}
	// The extra never becomes part of the plan.
	act, _ := activeRoutine(app.db, ownerID)
	for _, s := range act.Sessions {
		if s.Name == "Hotel gym" {
			t.Errorf("extra session in the routine")
		}
	}
	if !strings.Contains(body, `href="/extra?date=2026-12-14"`) {
		t.Errorf("no Log a workout button")
	}
	if page := get(t, h, "/extra?date=2026-12-14"); !strings.Contains(page, "<option value=\""+strconv.FormatInt(sessionNamed(t, app, "Lower body").ID, 10)+"\">Lower body") || !strings.Contains(page, "Foam roller") {
		t.Errorf("routine workouts not offered:\n%s", page)
	}
	lowerID := strconv.FormatInt(sessionNamed(t, app, "Lower body").ID, 10)
	if rec := call(t, h, "POST", "/extra/routine", url.Values{"date": {"2026-12-14"}, "session": {lowerID}}); rec.Header().Get("Location") != "/log/"+lowerID+"?date=2026-12-14" {
		t.Errorf("routine workout from the list: %s", rec.Header().Get("Location"))
	}
	// A list from the routine is marked done from that page, back to the day.
	foam := strconv.FormatInt(sessionNamed(t, app, "Foam roller").ID, 10)
	if rec := call(t, h, "POST", "/done", url.Values{"date": {"2026-12-14"}, "session": {foam}, "back": {"day"}}); rec.Header().Get("Location") != "/?date=2026-12-14" {
		t.Errorf("done from the log page: %d %s", rec.Code, rec.Header().Get("Location"))
	}
	if page := get(t, h, "/extra?date=2026-12-14"); strings.Contains(page, "Foam roller") {
		t.Errorf("a list done that day is still offered")
	}
	// Another account can't reach it.
	anaID, _ := createUser(app.db, "ana", "password2")
	if rec := call(t, as(t, app, anaID), "GET", "/extra/"+sid+"/add", nil); rec.Code != http.StatusNotFound {
		t.Errorf("ana opened roy's extra: %d", rec.Code)
	}
	if rec := call(t, h, "POST", "/extra", url.Values{"date": {"2026-12-20"}, "kind": {"gym"}, "mode": {"sets"}}); rec.Code != http.StatusSeeOther {
		t.Errorf("later-day extra: %d", rec.Code)
	}
}

func mustUser(t *testing.T, app *App, name string) int64 {
	t.Helper()
	id, err := createUser(app.db, name, "password2")
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func TestProgressMeasures(t *testing.T) {
	cases := []struct {
		s    SetRec
		want float64
	}{{SetRec{Kg: 100, Reps: 1}, 100}, {SetRec{Kg: 75, Reps: 6}, 90}, {SetRec{Kg: 60, Reps: 10}, 80}, {SetRec{Kg: 50, Reps: 12}, 0}, {SetRec{Kg: 0, Reps: 8}, 0}}
	for _, c := range cases {
		if got := e1RM(c.s); math.Abs(got-c.want) > 1e-9 {
			t.Errorf("e1RM(%+v) = %v, want %v", c.s, got, c.want)
		}
	}
	// Volume is the best single set by kg × reps, not the session's sum.
	if load, from := bestSet([]SetRec{{1, 70, 6}, {2, 75, 5}, {3, 80, 3}}, true); load != 420 || from.Kg != 70 {
		t.Errorf("volume: %v %+v", load, from)
	}
	if load, from := bestSet([]SetRec{{1, 0, 8}, {2, 0, 12}, {3, 0, 10}}, false); load != 12 || from.Reps != 12 {
		t.Errorf("bodyweight volume: %v %+v", load, from)
	}
}

func TestHumanType(t *testing.T) {
	for in, want := range map[string]string{"VirtualRide": "Virtual ride", "Ride": "Ride", "TrailRun": "Trail run", "": "Activity"} {
		if got := humanType(in); got != want {
			t.Errorf("humanType(%q) = %q", in, got)
		}
	}
}

// While logging: drop a planned exercise, add one, add a set, remove the last; the routine stays.
func TestLogChangesOnTheFly(t *testing.T) {
	app := testApp(t, at(2026, 12, 15))
	h := as(t, app, ownerID)
	lower := sessionNamed(t, app, "Lower body")
	path := "/log/" + strconv.FormatInt(lower.ID, 10)
	id := func(name string) string {
		var v int64
		_ = app.db.QueryRow(`SELECT id FROM exercises WHERE kind='gym' AND name=?`, name).Scan(&v)
		return strconv.FormatInt(v, 10)
	}
	fs, calf, rdl := id("Front Squat"), id("Calf Raise"), id("Romanian Deadlift")
	form := url.Values{"date": {"2026-12-15"}, "ex": {fs, calf}, "n_" + fs: {"2"}, "n_" + calf: {"1"},
		"w_" + fs + "_1": {"72.5"}, "r_" + fs + "_1": {"5"}, "w_" + fs + "_2": {"72.5"}, "r_" + fs + "_2": {"4"},
		"w_" + calf + "_1": {"60"}, "r_" + calf + "_1": {"15"}}
	// Remove calf raise: the form comes back without it, typed values kept.
	form.Set("op", "drop:"+calf)
	body := call(t, h, "POST", path, form).Body.String()
	if strings.Contains(body, `name="ex" value="`+calf+`"`) || !strings.Contains(body, `value="72.5"`) {
		t.Errorf("drop:\n%s", body)
	}
	// Add a set and an exercise.
	form.Set("op", "set:"+fs)
	if body := call(t, h, "POST", path, form).Body.String(); !strings.Contains(body, `name="r_`+fs+`_3"`) {
		t.Errorf("add set")
	}
	// Remove the last set (without JS the form posts back).
	form.Set("n_"+fs, "3")
	form.Set("op", "unset:"+fs)
	body = call(t, h, "POST", path, form).Body.String()
	if strings.Contains(body, `name="r_`+fs+`_3"`) || !strings.Contains(body, `name="r_`+fs+`_2" value="4"`) {
		t.Errorf("remove the last set:\n%s", body)
	}
	form.Set("n_"+fs, "2")
	form.Set("op", "add")
	form.Set("add", rdl)
	if body := call(t, h, "POST", path, form).Body.String(); !strings.Contains(body, `name="ex" value="`+rdl+`"`) {
		t.Errorf("add exercise")
	}
	// Save Front Squat and RDL only.
	form.Del("op")
	form["ex"] = []string{fs, rdl}
	form.Set("n_"+rdl, "1")
	form.Set("w_"+rdl+"_1", "60")
	form.Set("r_"+rdl+"_1", "8")
	if rec := call(t, h, "POST", path, form); rec.Code != http.StatusSeeOther {
		t.Fatalf("save: %d", rec.Code)
	}
	body = get(t, h, path+"?date=2026-12-15")
	if !strings.Contains(body, "Romanian Deadlift") || strings.Contains(body, `name="ex" value="`+calf+`"`) || !strings.Contains(body, `value="4"`) {
		t.Errorf("saved workout:\n%s", body)
	}
	if got := len(sessionNamed(t, app, "Lower body").Exercises); got != 4 {
		t.Errorf("routine changed: %d exercises", got)
	}
	// Someone else's exercise can't be logged.
	anaID := mustUser(t, app, "ana2")
	res, _ := app.db.Exec(`INSERT INTO exercises (user_id, name, kind, muscle, step_kg, custom) VALUES (?, 'Ana lift', 'gym', 'Back', 2.5, 1)`, anaID)
	ana, _ := res.LastInsertId()
	a := strconv.FormatInt(ana, 10)
	call(t, h, "POST", path, url.Values{"date": {"2026-12-15"}, "ex": {a}, "n_" + a: {"1"}, "w_" + a + "_1": {"10"}, "r_" + a + "_1": {"5"}})
	var n int
	_ = app.db.QueryRow(`SELECT count(*) FROM sets WHERE exercise_id=?`, ana).Scan(&n)
	if n != 0 {
		t.Errorf("logged another user's exercise")
	}
}

// A tap-when-done list logged with that day's changes.
func TestListChanges(t *testing.T) {
	app := testApp(t, at(2026, 12, 13))
	h := as(t, app, ownerID)
	physio := sessionNamed(t, app, "Physio")
	pid := strconv.FormatInt(physio.ID, 10)
	path := "/list/" + pid + "?date=2026-12-13"
	if body := get(t, h, path); !strings.Contains(body, "Crab walk with band") || !strings.Contains(body, `value="3 × 20"`) {
		t.Fatalf("change page:\n%s", body)
	}
	if body := get(t, h, "/"); !strings.Contains(body, `href="/list/`+pid+`?date=2026-12-13"`) {
		t.Errorf("day page has no Change link")
	}
	crab := strconv.FormatInt(physio.Exercises[0].Exercise.ID, 10)
	bird := ""
	var v int64
	_ = app.db.QueryRow(`SELECT id FROM exercises WHERE kind='mobility' AND name='Bird dog'`).Scan(&v)
	bird = strconv.FormatInt(v, 10)
	// Add an exercise: the page comes back with it.
	form := url.Values{"ex": {crab}, "d_" + crab: {"2 × 20"}, "op": {"add"}, "add": {bird}}
	if body := call(t, h, "POST", path, form).Body.String(); !strings.Contains(body, "Bird dog") || !strings.Contains(body, `value="2 × 20"`) {
		t.Errorf("add:\n%s", body)
	}
	// Save crab walk (changed) and bird dog only.
	form = url.Values{"ex": {crab, bird}, "d_" + crab: {"2 × 20"}, "d_" + bird: {"3 × 10"}}
	if rec := call(t, h, "POST", path, form); rec.Code != http.StatusSeeOther {
		t.Fatalf("save: %d", rec.Code)
	}
	body := get(t, h, "/")
	if !strings.Contains(body, "1/3 this week") || !strings.Contains(body, "changed") || !strings.Contains(body, "3 × 10") || strings.Contains(body, "Stability-Ball Back Extension</span><span class=\"muted\">3 × 12") {
		t.Errorf("day page after a changed list:\n%s", body)
	}
	if rt, _ := activeRoutine(app.db, ownerID); len(rt.Of("mobility")[0].Exercises) != 4 {
		t.Errorf("routine changed")
	}
	// Untick: the day's changes go with it.
	call(t, h, "POST", "/done", url.Values{"date": {"2026-12-13"}, "session": {pid}})
	var n int
	_ = app.db.QueryRow(`SELECT count(*) FROM workout_items`).Scan(&n)
	if n != 0 {
		t.Errorf("items left after untick: %d", n)
	}
	// Refused: another user, a gym workout, a future day.
	ana := as(t, app, mustUser(t, app, "ana"))
	if rec := call(t, ana, "GET", path, nil); rec.Code != http.StatusNotFound {
		t.Errorf("ana opened roy's list: %d", rec.Code)
	}
	if rec := call(t, h, "GET", "/list/"+strconv.FormatInt(sessionNamed(t, app, "Upper body").ID, 10), nil); rec.Code != http.StatusNotFound {
		t.Errorf("gym workout as a list: %d", rec.Code)
	}
	if rec := call(t, h, "POST", "/list/"+pid+"?date=2026-12-20", url.Values{"ex": {crab}}); rec.Code != http.StatusSeeOther {
		t.Errorf("later day: %d", rec.Code)
	}
}

// Weeks can start on Monday: the week page and "missed this week" follow it.
func TestWeekStartsMonday(t *testing.T) {
	app := testApp(t, at(2026, 12, 16)) // Wednesday
	h := as(t, app, ownerID)
	call(t, h, "POST", "/settings/week-start", url.Values{"week_start": {"1"}})
	if body := get(t, h, "/week"); !strings.Contains(body, "14–20 Dec") {
		t.Errorf("week page doesn't start on Monday")
	}
	// Sunday's upper body was logged on the 13th, last week now; Tuesday's lower body is missed.
	if got := dueNames(t, app, app.today()); got != "Lower body" {
		t.Errorf("due: %q", got)
	}
	if body := get(t, h, "/settings"); !strings.Contains(body, `name="week_start" value="1" checked`) {
		t.Errorf("settings doesn't show Monday")
	}
	if d := weekStart(at(2026, 12, 13), 1); d.Format(dateFmt) != "2026-12-07" {
		t.Errorf("Monday week of Sunday 13 Dec: %s", d.Format(dateFmt))
	}
}

// Unsaved routine changes can be discarded, and are dropped an hour after the last edit.
func TestDraftExpires(t *testing.T) {
	app := testApp(t, at(2026, 12, 14))
	h := as(t, app, ownerID)
	call(t, h, "POST", "/routine/draft", url.Values{})
	if body := get(t, h, "/routine"); !strings.Contains(body, "Discard changes") {
		t.Errorf("no discard on the routine page")
	}
	// An edit 50 minutes later keeps it alive for another hour.
	app.now = func() time.Time { return at(2026, 12, 14).Add(50 * time.Minute) }
	call(t, h, "POST", "/routine/edit/name", url.Values{"name": {"Winter"}})
	app.now = func() time.Time { return at(2026, 12, 14).Add(100 * time.Minute) }
	if dr, _ := draftRoutine(app.db, ownerID); dr == nil {
		t.Fatal("draft gone too early")
	}
	get(t, h, "/routine")
	if dr, _ := draftRoutine(app.db, ownerID); dr == nil {
		t.Errorf("draft edited 50 minutes ago was dropped")
	}
	app.now = func() time.Time { return at(2026, 12, 14).Add(3 * time.Hour) }
	if body := get(t, h, "/routine"); strings.Contains(body, "Discard changes") {
		t.Errorf("stale draft still shown")
	}
	if dr, _ := draftRoutine(app.db, ownerID); dr != nil {
		t.Errorf("stale draft kept")
	}
	if act, _ := activeRoutine(app.db, ownerID); act == nil || act.Name != "Upper / Lower" {
		t.Errorf("active routine touched")
	}
}

// The day lists what is left first, then what was done.
func TestDayTodoFirst(t *testing.T) {
	app := testApp(t, at(2026, 12, 13))
	h := as(t, app, ownerID)
	body := get(t, h, "/")
	todo, done, physio, upper := strings.Index(body, ">To do<"), strings.Index(body, ">Done</h3>"), strings.Index(body, "<h2>Physio</h2>"), strings.Index(body, "<h2>Upper body</h2>")
	if todo < 0 || done < 0 || !(todo < physio && physio < done && done < upper) {
		t.Errorf("order: to do %d, physio %d, done %d, upper %d", todo, physio, done, upper)
	}
}

// One chart: both lines on by default (indexed on one axis), each can be
// hidden; the latest session's full data under it; colours are the user's.
func TestProgressChart(t *testing.T) {
	app := testApp(t, at(2026, 12, 13))
	h := as(t, app, ownerID)
	var fs int64
	_ = app.db.QueryRow(`SELECT id FROM exercises WHERE kind='gym' AND name='Front Squat'`).Scan(&fs)
	ex := strconv.FormatInt(fs, 10)
	call(t, h, "POST", "/settings/progress", url.Values{"add": {ex}})
	body := get(t, h, "/progress?ex="+ex)
	if !strings.Contains(body, "% vs first") || !strings.Contains(body, `class="series c-blue"`) || !strings.Contains(body, `class="series c-orange dashed"`) {
		t.Errorf("two lines on one indexed axis:\n%s", body)
	}
	// Points carry date and value; one card per session, only the latest shown; no formula text.
	if !strings.Contains(body, `data-key="`) || strings.Contains(body, "Epley") || !strings.Contains(body, `<span class="sub">Latest</span>`) ||
		strings.Count(body, `class="card dayinfo"`) != strings.Count(body, `class="card dayinfo" data-key="20`) {
		t.Errorf("point data and day cards:\n%s", body)
	}
	// Hide volume: the 1RM line alone, in kg.
	if rec := call(t, h, "POST", "/progress/line", url.Values{"line": {"volume"}, "ex": {ex}}); rec.Header().Get("Location") != "/progress?ex="+ex {
		t.Errorf("toggle: %s", rec.Header().Get("Location"))
	}
	body = get(t, h, "/progress?ex="+ex)
	if strings.Contains(body, "% vs first") || strings.Contains(body, `class="series c-orange`) || !strings.Contains(body, " kg</text>") {
		t.Errorf("volume hidden:\n%s", body)
	}
	call(t, h, "POST", "/progress/line", url.Values{"line": {"e1rm"}, "ex": {ex}})
	if body := get(t, h, "/progress?ex="+ex); !strings.Contains(body, "Tap a line above") {
		t.Errorf("both hidden")
	}
	// Picking the other line's colour swaps the two.
	call(t, h, "POST", "/settings/line-color", url.Values{"line": {"e1rm"}, "color": {"orange"}})
	if a, b := app.lineColor(ownerID, "e1rm"), app.lineColor(ownerID, "volume"); a != "orange" || b != "blue" {
		t.Errorf("colours: %s %s", a, b)
	}
	if rec := call(t, h, "POST", "/settings/line-color", url.Values{"line": {"e1rm"}, "color": {"red; x"}}); rec.Code != http.StatusBadRequest {
		t.Errorf("bad colour: %d", rec.Code)
	}
}
