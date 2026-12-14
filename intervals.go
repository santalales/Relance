package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"strconv"
	"time"
)

// Intervals keeps a local copy of each user's intervals.icu activities and
// planned workouts, so pages render from SQLite and never wait on the network.
//
// Each user enters their own API key and athlete id in Settings; they are
// stored in that user's settings and never shown back.
type Intervals struct {
	base string
	db   *sql.DB
	http *http.Client
}

func newIntervals(db *sql.DB) *Intervals {
	return &Intervals{base: "https://intervals.icu", db: db, http: &http.Client{Timeout: 20 * time.Second}}
}

// creds returns the user's API key and athlete id.
func (iv *Intervals) creds(uid int64) (key, athlete string) {
	return getSetting(iv.db, uid, "intervals_key"), getSetting(iv.db, uid, "intervals_athlete")
}

func (iv *Intervals) Enabled(uid int64) bool {
	key, athlete := iv.creds(uid)
	return key != "" && athlete != ""
}

func (iv *Intervals) get(ctx context.Context, uid int64, path string, q url.Values, out any) error {
	key, athlete := iv.creds(uid)
	u := iv.base + "/api/v1/athlete/" + url.PathEscape(athlete) + path + "?" + q.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return err
	}
	req.SetBasicAuth("API_KEY", key)
	resp, err := iv.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("intervals.icu %s: %s", path, resp.Status)
	}
	return json.NewDecoder(resp.Body).Decode(out)
}

type ivActivity struct {
	ID       string   `json:"id"`
	Start    string   `json:"start_date_local"`
	Type     string   `json:"type"`
	Name     string   `json:"name"`
	Moving   *int     `json:"moving_time"`
	Load     *float64 `json:"icu_training_load"`
	Distance *float64 `json:"distance"`
	// Detail for the activity page.
	Elapsed    *float64 `json:"elapsed_time"`
	Elevation  *float64 `json:"total_elevation_gain"`
	AvgSpeed   *float64 `json:"average_speed"`
	AvgWatts   *float64 `json:"icu_average_watts"`
	NPWatts    *float64 `json:"icu_weighted_avg_watts"`
	Intensity  *float64 `json:"icu_intensity"`
	AvgHR      *float64 `json:"average_heartrate"`
	MaxHR      *float64 `json:"max_heartrate"`
	Cadence    *float64 `json:"average_cadence"`
	Joules     *float64 `json:"icu_joules"`
	Calories   *float64 `json:"calories"`
	Decoupling *float64 `json:"decoupling"`
	RPE        *float64 `json:"icu_rpe"`
}

type ivEvent struct {
	ID       json.Number `json:"id"`
	Start    string      `json:"start_date_local"`
	Category string      `json:"category"`
	Type     string      `json:"type"`
	Name     string      `json:"name"`
	Moving   *int        `json:"moving_time"`
	Load     *float64    `json:"icu_training_load"`
}

func intOrNil(p *int) any {
	if p == nil {
		return nil
	}
	return *p
}

func roundOrNil(p *float64) any {
	if p == nil {
		return nil
	}
	return int(*p + 0.5)
}

func floatOrNil(p *float64) any {
	if p == nil {
		return nil
	}
	return *p
}

func day(s string) string {
	if len(s) >= 10 {
		return s[:10]
	}
	return s
}

// Sync replaces the user's cached activities and planned workouts for from..to.
func (iv *Intervals) Sync(ctx context.Context, uid int64, from, to string) error {
	q := url.Values{"oldest": {from}, "newest": {to}}
	var acts []ivActivity
	if err := iv.get(ctx, uid, "/activities", q, &acts); err != nil {
		return err
	}
	var evs []ivEvent
	if err := iv.get(ctx, uid, "/events", q, &evs); err != nil {
		return err
	}
	tx, err := iv.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`DELETE FROM activities WHERE user_id=? AND date BETWEEN ? AND ?`, uid, from, to); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM events WHERE user_id=? AND date BETWEEN ? AND ?`, uid, from, to); err != nil {
		return err
	}
	for _, a := range acts {
		if a.ID == "" {
			continue
		}
		var kj *float64
		if a.Joules != nil {
			v := *a.Joules / 1000
			kj = &v
		}
		if _, err := tx.Exec(`INSERT OR REPLACE INTO activities (user_id, id, date, type, name, moving_s, load, distance_m,
			elapsed_s, elevation_m, avg_speed, avg_watts, np_watts, intensity, avg_hr, max_hr, cadence, kj, calories, decoupling, rpe)
			VALUES (?,?,?,?,?,?,?,?, ?,?,?,?,?,?,?,?,?,?,?,?,?)`,
			uid, a.ID, day(a.Start), a.Type, a.Name, intOrNil(a.Moving), roundOrNil(a.Load), floatOrNil(a.Distance),
			roundOrNil(a.Elapsed), floatOrNil(a.Elevation), floatOrNil(a.AvgSpeed), roundOrNil(a.AvgWatts), roundOrNil(a.NPWatts),
			floatOrNil(a.Intensity), roundOrNil(a.AvgHR), roundOrNil(a.MaxHR), floatOrNil(a.Cadence), roundOrNil(kj),
			roundOrNil(a.Calories), floatOrNil(a.Decoupling), roundOrNil(a.RPE)); err != nil {
			return err
		}
	}
	for _, e := range evs {
		if e.Category != "WORKOUT" {
			continue
		}
		if _, err := tx.Exec(`INSERT OR REPLACE INTO events (user_id, id, date, type, name, moving_s, load) VALUES (?,?,?,?,?,?,?)`,
			uid, e.ID.String(), day(e.Start), e.Type, e.Name, intOrNil(e.Moving), roundOrNil(e.Load)); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(`INSERT OR REPLACE INTO settings (user_id, key, value) VALUES (?, ?, ?)`, uid, "synced:"+from+":"+to, strconv.FormatInt(time.Now().Unix(), 10)); err != nil {
		return err
	}
	if _, err := tx.Exec(`INSERT OR REPLACE INTO settings (user_id, key, value) VALUES (?, 'intervals_last_sync', ?)`, uid, time.Now().UTC().Format(time.RFC3339)); err != nil {
		return err
	}
	return tx.Commit()
}

// window is the range the background loop keeps fresh.
func syncWindow(today time.Time) (time.Time, time.Time) {
	return weekStart(today, 0).AddDate(0, 0, -7), weekStart(today, 0).AddDate(0, 0, 20)
}

// SyncRecent refreshes the user's window around today and records any error.
func (iv *Intervals) SyncRecent(ctx context.Context, uid int64, today time.Time) error {
	if !iv.Enabled(uid) {
		return nil
	}
	from, to := syncWindow(today)
	sctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	err := iv.Sync(sctx, uid, from.Format(dateFmt), to.Format(dateFmt))
	msg := ""
	if err != nil {
		log.Printf("intervals.icu sync (user %d): %v", uid, err)
		msg = err.Error()
	}
	_ = setSetting(iv.db, uid, "intervals_last_error", msg)
	return err
}

// connectedUsers lists the users who have entered intervals.icu credentials.
func (iv *Intervals) connectedUsers() []int64 {
	rows, err := iv.db.Query(`SELECT user_id FROM settings WHERE key='intervals_key'`)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []int64
	for rows.Next() {
		var id int64
		if rows.Scan(&id) == nil {
			out = append(out, id)
		}
	}
	return out
}

// Loop refreshes every connected user's recent window now and every 10 minutes.
func (iv *Intervals) Loop(ctx context.Context, today func() time.Time) {
	t := time.NewTicker(10 * time.Minute)
	defer t.Stop()
	for {
		for _, uid := range iv.connectedUsers() {
			_ = iv.SyncRecent(ctx, uid, today())
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// EnsureWeek fetches an older week once, on demand, when it is outside the
// background window and has never been synced.
func (iv *Intervals) EnsureWeek(ctx context.Context, uid int64, start, today time.Time) {
	if !iv.Enabled(uid) {
		return
	}
	from, _ := syncWindow(today)
	end := start.AddDate(0, 0, 6)
	if !end.Before(from) {
		return
	}
	key := "synced:" + start.Format(dateFmt) + ":" + end.Format(dateFmt)
	var v string
	if err := iv.db.QueryRow(`SELECT value FROM settings WHERE user_id=? AND key=?`, uid, key).Scan(&v); err == nil {
		return
	}
	sctx, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	if err := iv.Sync(sctx, uid, start.Format(dateFmt), end.Format(dateFmt)); err != nil {
		log.Printf("intervals.icu week sync: %v", err)
	}
}
