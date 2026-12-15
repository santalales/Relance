# Training app — notes for Claude Code

Personal training tracker for Roy (road cyclist, Israel, Asia/Jerusalem). Goal context: ~4.0 W/kg FTP by summer 2027 without hurting his back; gym supports cycling, upper body only needs maintaining.

## What matters to Roy
- Fast and minimal. No extra panels, summaries or numbers he didn't ask for. iPhone home-screen web app first.
- Open source and free hosting only.
- The routine is split by kind (gym, mobility — physio counts as mobility —, stretch, foam), each with a times-a-week goal (`routine_kinds`). Each kind has workouts (sessions) of exercises, typed or picked from the library, done N times a week or on days. The editor is three pages: overview (goal per kind) → kind (workouts + counts) → workout (exercises). Keep it that way: no long single page. Each workout has a `mode`: `tick` (tapped done, a workout row without sets) or `sets` (weight and reps), chosen when it is created; defaults are sets for gym, tick for the rest. Gym and physio are separate, even on gym days.
- A tracking app, not a coach: no targets, progression suggestions or "why" hints. A new log starts from last time's sets.
- Tap-when-done workouts: a tap on the square done button (rounded corners) marks done as planned (no `workout_items` rows). "Change" in the opened card opens `/list/{id}?date=`: that day's exercises with an amount each, ✕ to remove, a dropdown to add; Save marks it done with exactly that list (`workout_items`). Unticking asks first ("Mark … as not done?") and deletes the workout and its items. No long press or right-click: phone and computer work the same way.
- Logging changes on the fly: in the log form exercises can be removed or added (from the library of the workout's kind) and sets added (Add Set, under the sets) or the last one removed (a ✕ on the last row only, like the exercise ✕), for that workout only. With JS both happen in place; the routine never changes from there. Those buttons post the form back with `op` and it is re-rendered with what was typed (works without JS).
- Today is the day page (`/?date=`, ‹ › and swipe). Any day can be logged or changed: past, today and later days alike. It shows only that day: what is left first ("To do"; "Not done" on a past day), then what was done ("Done"); on wide screens these are the left and right columns. A day-planned workout missed earlier this week counts as to do; never a later day's workout. "Log a workout" is the blue (primary) button at the end of the to-do column. Each workout is its own card, closed by default (name, status, and the done button or a Log button); tapping it opens its exercises and actions. No separate "exercise lists" panel and no `<details>` disclosure triangles (our own `.fold` cards instead). The "Log a workout" button opens `/extra`: first a form for a new workout, then a dropdown of the routine's workouts not yet done that day (`sessions.extra`: filed under the routine in force that day, never scheduled, edited in the editor or copied to a draft).
- Week tab shows one week only (starting Sunday or Monday: the `week_start` setting) in the app's own style: never a month, and not a copy of intervals.icu's calendar. A day only opens the day page: nothing is ticked from the week. Rides and runs show their type (`humanType`), in the day line and the week totals.
- Layout follows the screen: phone portrait is one column with tabs at the bottom; desktop (≥900px) has tabs on top; a phone sideways has tabs down the left side. Both wide layouts use two columns (`.cols`, log form, Progress) and seven days across on Week. Respect safe-area insets.
- No starting routine: a fresh database has only the exercise library. The sample routine and history live in the tests (`fixture_test.go`).
- Rides and runs: more detail on `/activity/{id}`, from the synced `activities` columns; a complement to intervals.icu, not a copy.
- Progress: for the exercise picked from a list, one chart with two lines: estimated 1RM (Epley, sets of 1–10 reps only) and volume load (Σ kg × reps; total reps for bodyweight). Never two y-axes: with both lines on, each is indexed to its first session (% change) and its real latest value is labelled at its end; one line alone uses its own unit. Chips above the chart show/hide each line (saved per user); colours are picked in Settings from `chartColors` (validated palette), never the same for both. Identity never by colour alone: 1RM solid with round dots, volume dashed with square dots. Keep the formulas grounded in the literature cited in README. The list is managed in Settings (chips to remove, search + category filter to add); defaults are Bench Press, Deadlift, Back Squat, Overhead Press, Pull-up.
- Exercises are grouped by one main muscle only (no secondary muscles).
- Never lose history when the routine changes: routines are versioned (draft → active → archived; "Use again" copies an archived one into the draft); workouts link to the session they were done under; exercise history is per library exercise across routines. Only the draft is editable (`inDraft`).
- Schema changes go in a new entry in `migrations` (db.go); never edit a released one.
- Multi-user: every routine, workout, Progress list, intervals.icu cache and setting has a `user_id`; every query filters by the signed-in user (`uid(r)`), and rows reached by id (sessions, items) are checked to be the user's before use. The exercise library is shared (`user_id` NULL) plus each user's own exercises (`visibleTo`). User 1 (`ownerID`) owns pre-accounts data and alone can download `/backup.db`.
- Front squat stays light (70–80 kg, 3–6 reps) because of his back. Never suggest heavy back squats or deadlifts.

## Brand
- The app is becoming Relance. The brand is written by Roy in Claude Chat: `docs/brand-identity.md` (what Relance is, the name, what it communicates, personality, colour, typography) and `docs/logo-brief.md` (the symbol, its influences, colour, uses, deliverables). UI work follows them.
- These docs hold Roy's text exactly: when he sends a new version, replace the file with it word for word, adding and leaving out nothing.
- You may suggest adding meaning to them, or point out where a code change makes them wrong (accent colours, fonts, icons, name), but only as a proposal: show Roy the exact text first. Commit it only once he approves, and only on the `brand-identity` branch.

## Stack and rules
- Go standard library only (net/http, html/template) plus `modernc.org/sqlite`. No frontend framework or build step; keep JS tiny and optional.
- Server-rendered pages; reads come from SQLite, never from the network. intervals.icu is synced into the `activities` / `events` tables in the background (`intervals.go`).
- Bump `assetVersion` in handlers.go (and the list in static/sw.js) when CSS/JS/icons change.
- Weeks start on Sunday unless the user picks Monday in Settings (`week_start` = "1"): use `weekStart(d, a.firstDay(u))` and `dayPos`, never a fixed Sunday. Dates are stored as `YYYY-MM-DD` strings in local time.
- Durations show as hh:mm:ss (`hms`).
- Unsaved routine changes (the draft) can be discarded from the Routine page, and are dropped an hour after their last edit (`draftLife`, `routines.edited_at`).

## Git
- Branch names are short and say what the work is (e.g. `day-page-cards`), never generated ones. Merge into `main` only when Roy says so, then delete the branch (local and on GitHub).
- `brand-identity` is a long-lived branch for brand updates: never delete it after merging.

## Commands
- `go run .` — run locally on :8080; the first visit creates the first account (no code needed while `SIGNUP_CODE` is empty).
- `go test ./...` — tests (due workouts, pages, extras, routine versions, progress measures, auth); `DEMO_DB=path go test -run DemoDB` writes a database with sample data to look at.
- `go build -tags localsqlite` — build against the system libsqlite3 when Go modules can't be downloaded.
- Deploy: push to `main`; GitHub Actions tests and builds the image to ghcr.io, then on the server `git pull && docker compose pull && docker compose up -d --no-build` (see README). `--no-build` makes compose fail instead of compiling if the server has a stale checkout. Never build on the server: it is a 1 GB AMD micro VM and the SQLite driver doesn't compile in that RAM. The Go version in the Dockerfile must satisfy `go.mod`.
