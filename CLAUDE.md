# Training app — notes for Claude Code

Personal training tracker for Roy (road cyclist, Israel, Asia/Jerusalem). Goal context: ~4.0 W/kg FTP by summer 2027 without hurting his back; gym supports cycling, upper body only needs maintaining.

## What matters to Roy
- Fast and minimal. No extra panels, summaries or numbers he didn't ask for. iPhone home-screen web app first.
- Open source and free hosting only.
- The routine is split by kind (gym, mobility — physio counts as mobility —, stretch, foam), each with a times-a-week goal (`routine_kinds`). Each kind has workouts (sessions) of exercises, typed or picked from the library, done N times a week or on days. The editor is three pages: overview (goal per kind) → kind (workouts + counts) → workout (exercises). Keep it that way: no long single page. Non-gym lists are ticked done per day (a workout row without sets). Gym and physio are separate, even on gym days.
- "Next gym session" shows only the nearest session still to do (overdue first, then planned days, then "any day" sessions).
- Progress: one chart for the exercise picked from a list. The list is managed in Settings (chips to remove, search + category filter to add); defaults are Bench Press, Deadlift, Back Squat, Overhead Press, Pull-up.
- Exercises are grouped by one main muscle only (no secondary muscles).
- Never lose history when the routine changes: routines are versioned (draft → active → archived); workouts link to the session they were done under; exercise history is per library exercise across routines. Only the draft is editable (`inDraft`).
- Schema changes go in a new entry in `migrations` (db.go); never edit a released one.
- Multi-user: every routine, workout, Progress list, intervals.icu cache and setting has a `user_id`; every query filters by the signed-in user (`uid(r)`), and rows reached by id (sessions, items) are checked to be the user's before use. The exercise library is shared (`user_id` NULL) plus each user's own exercises (`visibleTo`). User 1 (`ownerID`) owns pre-accounts data and alone can download `/backup.db`.
- Front squat stays light (70–80 kg, 3–6 reps) because of his back. Never suggest heavy back squats or deadlifts.

## Stack and rules
- Go standard library only (net/http, html/template) plus `modernc.org/sqlite`. No frontend framework or build step; keep JS tiny and optional.
- Server-rendered pages; reads come from SQLite, never from the network. intervals.icu is synced into the `activities` / `events` tables in the background (`intervals.go`).
- Bump `assetVersion` in handlers.go (and the list in static/sw.js) when CSS/JS/icons change.
- Weeks run Sunday to Saturday. Dates are stored as `YYYY-MM-DD` strings in local time.

## Commands
- `go run .` — run locally on :8080; the first visit creates the first account (no code needed while `SIGNUP_CODE` is empty).
- `go test ./...` — tests (progression rule, next session, pages, auth).
- `go build -tags localsqlite` — build against the system libsqlite3 when Go modules can't be downloaded.
- Deploy: push to `main`; GitHub Actions tests and builds the image to ghcr.io, then on the server `git pull && docker compose pull && docker compose up -d --no-build` (see README). `--no-build` makes compose fail instead of compiling if the server has a stale checkout. Never build on the server: it is a 1 GB AMD micro VM and the SQLite driver doesn't compile in that RAM. The Go version in the Dockerfile must satisfy `go.mod`.
