# Relance (training app) — notes for Claude Code

Personal training tracker for Roy (road cyclist, Israel, Asia/Jerusalem). Goal context: ~4.0 W/kg FTP by summer 2027 without hurting his back; gym supports cycling, upper body only needs maintaining.

The rules are split in three files, all loaded here. Put a new rule in the one it belongs to, and keep each rule in one file only:
- UI (how it looks and is laid out, buttons, layout per screen size, brand): @docs/claude/ui.md
- Features (what each screen and part of the app does): @docs/claude/features.md
- Functional (stack, data, users, dates, how it works underneath): @docs/claude/functional.md

## Always
- A tracking app, not a coach: no targets, progression suggestions or "why" hints.
- Front squat stays light (70–80 kg, 3–6 reps) because of his back. Never suggest heavy back squats or deadlifts.

## Git
- Branch names are short and say what the work is (e.g. `day-page-cards`), never generated ones. Merge into `main` only when Roy says so, then delete the branch (local and on GitHub).
- `brand-identity` is a long-lived branch for brand updates: never delete it after merging.

## Commands
- `go run .` — run locally on :8080; the first visit creates the first account (no code needed while `SIGNUP_CODE` is empty).
- `go test ./...` — tests (due workouts, pages, extras, routine versions, progress measures, auth); `DEMO_DB=path go test -run DemoDB` writes a database with sample data to look at (sign in as roy / password1).
- `go build -tags localsqlite` — build against the system libsqlite3 when Go modules can't be downloaded.
- Deploy: push to `main`; GitHub Actions tests and builds the image to ghcr.io, then on the server `git pull && docker compose pull && docker compose up -d --no-build` (see README). `--no-build` makes compose fail instead of compiling if the server has a stale checkout. Never build on the server: it is a 1 GB AMD micro VM and the SQLite driver doesn't compile in that RAM. The Go version in the Dockerfile must satisfy `go.mod`.
