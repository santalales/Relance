# Functional: how Relance works underneath

Loaded from CLAUDE.md. Stack, data and behaviour rules. What the app does is in `features.md`; how it looks is in `ui.md`.

## Stack
- Go standard library only (net/http, html/template) plus `modernc.org/sqlite`. No frontend framework or build step; keep JS tiny and optional.
- Server-rendered pages; reads come from SQLite, never from the network. intervals.icu is synced into the `activities` / `events` tables in the background (`intervals.go`).
- Forms work without JS. The log form's remove/add exercise and add/remove set buttons post the form back with `op` and it is re-rendered with what was typed; with JS both happen in place.
- Open source and free hosting only.

## Data
- Never lose history when the routine changes: routines are versioned (draft → active → archived; "Use again" copies an archived one into the draft); workouts link to the session they were done under; exercise history is per library exercise across routines. Only the draft is editable (`inDraft`).
- Drafts are dropped an hour after their last edit (`draftLife`, `routines.edited_at`).
- Extra workouts are `sessions.extra`: filed under the routine in force that day, never scheduled.
- Schema changes go in a new entry in `migrations` (db.go); never edit a released one.

## Users
- Every routine, workout, Progress list, intervals.icu cache and setting has a `user_id`; every query filters by the signed-in user (`uid(r)`), and rows reached by id (sessions, items) are checked to be the user's before use.
- The exercise library is shared (`user_id` NULL) plus each user's own exercises (`visibleTo`).
- User 1 (`ownerID`) owns pre-accounts data and alone can download `/backup.db`.

## Dates
- Weeks start on Sunday unless the user picks Monday in Settings (`week_start` = "1"): use `weekStart(d, a.firstDay(u))` and `dayPos`, never a fixed Sunday.
- Dates are stored as `YYYY-MM-DD` strings in the server's local time (`TZ_NAME`, default Asia/Jerusalem).
