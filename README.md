# Training

A small, fast personal training tracker that installs on an iPhone home screen.

- **Today**: tick each mobility, stretch or foam-roller routine with one tap, and see the next gym session with a target for every exercise.
- **Log**: a gym session form pre-filled with the targets; change what differs and save.
- **Week**: Sunday to Saturday, like the intervals.icu calendar: rides (done and planned) from intervals.icu, gym sessions and recovery ticks, against the weekly plan.
- **Progress**: pick an exercise and see its heaviest set per session over time. The list starts as Bench Press, Deadlift, Back Squat, Overhead Press and Pull-up; change it in Settings.
- **Routine**: edited in three short steps. 1) How many times a week for each type: Gym, Mobility (physio included), Stretching, Foam rolling. 2) Tap a type to list its workouts and how often each happens (one workout can happen twice a week). 3) Tap a workout for its exercises: type one or pick from the library; gym exercises have sets, target reps and an optional weight cap, the others a free amount such as "3 × 12". A workout can also be pinned to days instead of a count.
- **Settings**: light, dark or system theme; the Progress list (tap to remove, search or filter by category to add); connections (intervals.icu now, Strava and Garmin later); backup download.

## Routine changes keep your history

A routine is never changed once it's in use. "Edit routine" works on a copy; "Save and use from today" archives the old version (with an end date) and starts the new one. Workouts stay linked to the session they were done under, so old weeks still show what was planned then, and an exercise's history (and its next target) carries over to any routine that includes it.

Stack: Go (standard library HTTP server and HTML templates), SQLite (`modernc.org/sqlite`, pure Go), plain CSS and ~50 lines of JavaScript, a web app manifest and a service worker. Caddy adds HTTPS. Everything is open source; one binary and one database file.

## Run it locally

```sh
go run .             # http://localhost:8080, data in ./data/training.db
go test ./...
```

With no `APP_PASSCODE` the app has no login screen, so only do that on your own machine. A fresh database is seeded with the current programme, the weekly plan and the sessions in `seed/strength-log.csv`.

## Progression rule

For each exercise in a session: keep the weight until every set reaches the target reps, then add the exercise's weight step (2.5 kg by default, 2 kg on dumbbells, 1.25 kg on cables), never above the optional max kg. Bodyweight lifts add a rep instead.

## Deploy (free, always on)

Any Linux server with Docker works. Oracle Cloud's Always Free tier is a good fit: it doesn't sleep, and it has a Jerusalem region.

The server never compiles anything. Every push to `main` makes GitHub Actions run the tests and build the image (`.github/workflows/image.yml`), which it publishes as `ghcr.io/santalales/training-app:latest`; the server only pulls it. That is what makes the 1 GB AMD micro VM enough.

1. **Server**: create an Always Free VM (Ubuntu; the Ampere A1 shape, or the AMD micro shape if A1 has no capacity). In its subnet's security list allow TCP 80 and 443, and on the VM: `sudo iptables -I INPUT -p tcp -m multiport --dports 80,443 -j ACCEPT && sudo netfilter-persistent save`.
2. **Docker**: `curl -fsSL https://get.docker.com | sh`, then `sudo usermod -aG docker $USER` and log in again.
3. **Domain**: get a free subdomain at duckdns.org and point it at the VM's public IP.
4. **App**:
   ```sh
   git clone <this repo> training && cd training
   cp .env.example .env && nano .env      # DOMAIN, APP_PASSCODE, APP_SECRET
   docker login ghcr.io -u santalales     # once; the password is a GitHub token with only read:packages
   docker compose pull && docker compose up -d --no-build
   ```
5. **iPhone**: open `https://<your domain>` in Safari, sign in, then Share → Add to Home Screen.
6. **intervals.icu**: in the app, Settings → Connections, paste your athlete ID and API key.

Update after a change: push to `main`, wait for the **image** workflow to go green on GitHub, then on the server `git pull && docker compose pull && docker compose up -d --no-build`.

## Backups

The data is one SQLite file in the `data` volume.

```sh
docker compose exec -T app /training -backup /data/backup.db && docker compose cp app:/data/backup.db ./training-$(date +%F).db
```

Signed in, `https://<your domain>/backup.db` downloads a copy too. A daily host cron job running the first command is enough.

## Importing sets

`training -import-csv file.csv` imports rows of `date,session,exercise,set,weight_kg,reps,session_rpe`. The session name is matched to a session of the routine in force on that date (`Upper` matches `Upper body`). Existing workouts are left alone.

## Layout

| File | What it does |
|---|---|
| `main.go` | config, startup, flags |
| `db.go` | migrations, exercise library, seed routine, CSV import |
| `store.go` | queries |
| `progression.go` | next-target rule, next gym session |
| `intervals.go` | intervals.icu sync into a local cache (every 10 min) |
| `handlers.go` | routes and pages |
| `routine.go` | routine versions (draft, active, archived) and the builder |
| `settings.go` | theme, Progress exercises, connections |
| `chart.go` | server-side SVG chart |
| `auth.go` | passcode login, signed cookie |
| `templates/`, `static/` | HTML, CSS, JS, manifest, service worker, icons |
| `driver_local.go` | dev-only SQLite driver over the system libsqlite3 (`-tags localsqlite`) |
