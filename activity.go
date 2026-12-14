package main

import (
	"database/sql"
	"fmt"
	"math"
	"net/http"
	"strings"
	"time"
)

// --- One ride or run, from the local copy of intervals.icu ---

type statRow struct{ Label, Value string }

type activityData struct {
	Name, Type, DateLabel, Back, Link string
	Stats                             []statRow
}

func (a *App) handleActivity(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var date, typ, name string
	var moving, load, elapsed, avgW, npW, avgHR, maxHR, kj, cal, rpe sql.NullInt64
	var dist, elev, speed, intensity, cad, decoupling sql.NullFloat64
	err := a.db.QueryRow(`SELECT date, type, name, moving_s, load, distance_m, elapsed_s, elevation_m, avg_speed, avg_watts, np_watts,
		intensity, avg_hr, max_hr, cadence, kj, calories, decoupling, rpe FROM activities WHERE user_id=? AND id=?`, uid(r), id).
		Scan(&date, &typ, &name, &moving, &load, &dist, &elapsed, &elev, &speed, &avgW, &npW, &intensity, &avgHR, &maxHR, &cad, &kj, &cal, &decoupling, &rpe)
	if err == sql.ErrNoRows {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		a.fail(w, err)
		return
	}
	d, _ := time.ParseInLocation(dateFmt, date, a.loc)
	data := activityData{Name: name, Type: typ, DateLabel: d.Format("Monday 2 January 2006"), Back: dayURL(date),
		Link: "https://intervals.icu/activities/" + id}
	add := func(label, value string) { data.Stats = append(data.Stats, statRow{label, value}) }
	if moving.Valid && moving.Int64 > 0 {
		add("Moving time", hms(int(moving.Int64)))
	}
	if elapsed.Valid && elapsed.Int64 > moving.Int64+60 {
		add("Elapsed time", hms(int(elapsed.Int64)))
	}
	if dist.Valid && dist.Float64 > 0 {
		add("Distance", fmt.Sprintf("%.1f km", dist.Float64/1000))
	}
	if elev.Valid && elev.Float64 > 0 {
		add("Elevation", fmt.Sprintf("%.0f m", elev.Float64))
	}
	if speed.Valid && speed.Float64 > 0 {
		if strings.Contains(typ, "Run") || strings.Contains(typ, "Walk") || strings.Contains(typ, "Hike") {
			sec := 1000 / speed.Float64
			add("Pace", fmt.Sprintf("%d:%02d /km", int(sec)/60, int(math.Round(sec))%60))
		} else {
			add("Average speed", fmt.Sprintf("%.1f km/h", speed.Float64*3.6))
		}
	}
	if avgW.Valid && avgW.Int64 > 0 {
		add("Average power", fmt.Sprintf("%d W", avgW.Int64))
	}
	if npW.Valid && npW.Int64 > 0 {
		add("Normalized power", fmt.Sprintf("%d W", npW.Int64))
	}
	if intensity.Valid && intensity.Float64 > 0 {
		v := intensity.Float64
		if v > 3 { // intervals.icu gives a percentage
			v /= 100
		}
		add("Intensity factor", fmt.Sprintf("%.2f", v))
	}
	if load.Valid && load.Int64 > 0 {
		add("Training load", fmt.Sprint(load.Int64))
	}
	if avgHR.Valid && avgHR.Int64 > 0 {
		add("Average heart rate", fmt.Sprintf("%d bpm", avgHR.Int64))
	}
	if maxHR.Valid && maxHR.Int64 > 0 {
		add("Max heart rate", fmt.Sprintf("%d bpm", maxHR.Int64))
	}
	if decoupling.Valid && decoupling.Float64 != 0 {
		add("Aerobic decoupling", fmt.Sprintf("%.1f%%", decoupling.Float64))
	}
	if cad.Valid && cad.Float64 > 0 {
		add("Cadence", fmt.Sprintf("%.0f", cad.Float64))
	}
	if kj.Valid && kj.Int64 > 0 {
		add("Work", fmt.Sprintf("%d kJ", kj.Int64))
	}
	if cal.Valid && cal.Int64 > 0 {
		add("Calories", fmt.Sprint(cal.Int64))
	}
	if rpe.Valid && rpe.Int64 > 0 {
		add("RPE", fmt.Sprint(rpe.Int64))
	}
	a.render(w, r, "activity", page{Title: name, Tab: "today", Data: data})
}
