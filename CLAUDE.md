# Relance (training app) — notes for Claude Code

Relance is a strength and conditioning tracker for anyone who does strength and conditioning work. Roy, a cyclist, develops it and owns the project: he decides on merges and the brand.

The rules are split in three files, all loaded here. Put a new rule in the one it belongs to, and keep each rule in one file only:
- UI (how it looks and is laid out, buttons, layout per screen size, brand): @docs/claude/ui.md
- Features (what each screen and part of the app does): @docs/claude/features.md
- Functional (stack, data, users, dates, how it works underneath): @docs/claude/functional.md

## Always
- The app is for any user, not tailored to one person. No one's personal training (goals, injuries, weights, exercises to avoid) goes into the code, its defaults or these notes.
- A tracking app, not a coach: no targets, progression suggestions or "why" hints.

## Git
- Branch names are short and say what the work is (e.g. `day-page-cards`), never generated ones. Merge into `main` only when Roy says so, then delete the branch (local and on GitHub).
- `brand-identity` is a long-lived branch for brand updates: never delete it after merging.

## Commands
- `go run .` — run locally on :8080; the first visit creates the first account (no code needed while `SIGNUP_CODE` is empty).
- `go test ./...` — tests (due workouts, pages, extras, routine versions, progress measures, auth); `DEMO_DB=path go test -run DemoDB` writes a database with sample data to look at (sign in as roy / password1).
- `go build -tags localsqlite` — build against the system libsqlite3 when Go modules can't be downloaded.
- Deploy: push to `main`; GitHub Actions tests and builds the image to ghcr.io, then its `deploy` job runs `deploy.sh` on the server over SSH (`git pull && docker compose pull && docker compose up -d --no-build`; see README, "Automatic updates"). The SSH key is forced to that one command. `--no-build` makes compose fail instead of compiling if the server has a stale checkout. Never build on the server: it is a 1 GB AMD micro VM and the SQLite driver doesn't compile in that RAM. The Go version in the Dockerfile must satisfy `go.mod`.
