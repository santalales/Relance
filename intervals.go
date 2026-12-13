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

// Intervals keeps a local copy of intervals.icu activities and planned
// workouts, so pages render from SQLite and never wait on the network.
type Intervals struct {
	key, athlete string
	base         string
	db           *sql.DB
	http         *http.Client
}

func newIntervals(cfg Config, db *sql.DB) *Intervals {
	return &Intervals{key: cfg.IntervalsKey, athlete: cfg.AthleteID, base: "https://intervals.icu", db: db, http: &http.Client{Timeout: 20 * time.Second}}
}

func (iv *Intervals) Enabled() bool { return iv.key != "" }

func (iv *Intervals) get(ctx context.Context, path string, q url.Values, out any) error {
	u := iv.base + "/api/v1/athlete/" + url.PathEscape(iv.athlete) + path + "?" + q.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return err
	}
	req.SetBasicAuth("API_KEY", iv.key)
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

// Sync replaces the cached activities and planned workouts for from..to.
func (iv *Intervals) Sync(ctx context.Context, from, to string) error {
	q := url.Values{"oldest": {from}, "newest": {to}}
	var acts []ivActivity
	if err := iv.get(ctx, "/activities", q, &acts); err != nil {
		return err
	}
	var evs []ivEvent
	if err := iv.get(ctx, "/events", q, &evs); err != nil {
		return err
	}
	tx, err := iv.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`DELETE FROM activities WHERE date BETWEEN ? AND ?`, from, to); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM events WHERE date BETWEEN ? AND ?`, from, to); err != nil {
		return err
	}
	for _, a := range acts {
		if a.ID == "" {
			continue
		}
		if _, err := tx.Exec(`INSERT OR REPLACE INTO activities (id, date, type, name, moving_s, load, distance_m) VALUES (?,?,?,?,?,?,?)`,
			a.ID, day(a.Start), a.Type, a.Name, intOrNil(a.Moving), roundOrNil(a.Load), floatOrNil(a.Distance)); err != nil {
			return err
		}
	}
	for _, e := range evs {
		if e.Category != "WORKOUT" {
			continue
		}
		if _, err := tx.Exec(`INSERT OR REPLACE INTO events (id, date, type, name, moving_s, load) VALUES (?,?,?,?,?,?)`,
			e.ID.String(), day(e.Start), e.Type, e.Name, intOrNil(e.Moving), roundOrNil(e.Load)); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(`INSERT OR REPLACE INTO meta (key, value) VALUES (?, ?)`, "synced:"+from+":"+to, strconv.FormatInt(time.Now().Unix(), 10)); err != nil {
		return err
	}
	return tx.Commit()
}

// window is the range the background loop keeps fresh.
func syncWindow(today time.Time) (time.Time, time.Time) {
	return weekStart(today).AddDate(0, 0, -7), weekStart(today).AddDate(0, 0, 20)
}

// Loop refreshes the recent window now and every 10 minutes.
func (iv *Intervals) Loop(ctx context.Context, today func() time.Time) {
	t := time.NewTicker(10 * time.Minute)
	defer t.Stop()
	for {
		from, to := syncWindow(today())
		sctx, cancel := context.WithTimeout(ctx, 30*time.Second)
		if err := iv.Sync(sctx, from.Format(dateFmt), to.Format(dateFmt)); err != nil {
			log.Printf("intervals.icu sync: %v", err)
		}
		cancel()
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// EnsureWeek fetches an older week once, on demand, when it is outside the
// background window and has never been synced.
func (iv *Intervals) EnsureWeek(ctx context.Context, start, today time.Time) {
	if !iv.Enabled() {
		return
	}
	from, _ := syncWindow(today)
	end := start.AddDate(0, 0, 6)
	if !end.Before(from) {
		return
	}
	key := "synced:" + start.Format(dateFmt) + ":" + end.Format(dateFmt)
	var v string
	if err := iv.db.QueryRow(`SELECT value FROM meta WHERE key=?`, key).Scan(&v); err == nil {
		return
	}
	sctx, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	if err := iv.Sync(sctx, start.Format(dateFmt), end.Format(dateFmt)); err != nil {
		log.Printf("intervals.icu week sync: %v", err)
	}
}
