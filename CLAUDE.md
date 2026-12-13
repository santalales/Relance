# Training app — notes for Claude Code

Personal training tracker for Roy (road cyclist, Israel, Asia/Jerusalem). Goal context: ~4.0 W/kg FTP by summer 2027 without hurting his back; gym supports cycling, upper body only needs maintaining.

## What matters to Roy
- Fast and minimal. No extra panels, summaries or numbers he didn't ask for. iPhone home-screen web app first.
- Open source and free hosting only.
- Recovery items (physio, foam roller, stretch) are ticked per day. Gym and physio are separate items, even on gym days.
- "Next gym session" shows only the nearest planned session that isn't logged yet in that week.
- Progress: one chart for the exercise picked from a list.
- Front squat stays light (70–80 kg, 3–6 reps) because of his back. Never suggest heavy back squats or deadlifts.

## Stack and rules
- Go standard library only (net/http, html/template) plus `modernc.org/sqlite`. No frontend framework or build step; keep JS tiny and optional.
- Server-rendered pages; reads come from SQLite, never from the network. intervals.icu is synced into the `activities` / `events` tables in the background (`intervals.go`).
- Bump `assetVersion` in handlers.go (and the list in static/sw.js) when CSS/JS/icons change.
- Weeks run Sunday to Saturday. Dates are stored as `YYYY-MM-DD` strings in local time.

## Commands
- `go run .` — run locally on :8080 (no login when `APP_PASSCODE` is empty).
- `go test ./...` — tests (progression rule, next session, pages, auth).
- `go build -tags localsqlite` — build against the system libsqlite3 when Go modules can't be downloaded.
- Deploy: `docker compose up -d --build` on the server (see README).
