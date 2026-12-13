# Training

A small, fast personal training tracker that installs on an iPhone home screen.

- **Today**: tick Physio, Foam roller and Stretch with one tap, and see the next planned gym session with a target for every exercise.
- **Log**: a gym session form pre-filled with the targets; change what differs and save.
- **Week**: Sunday to Saturday, like the intervals.icu calendar: rides (done and planned) from intervals.icu, gym sessions and recovery ticks, against the weekly plan.
- **Progress**: pick any exercise and see its heaviest set per session over time.

Stack: Go (standard library HTTP server and HTML templates), SQLite (`modernc.org/sqlite`, pure Go), plain CSS and ~50 lines of JavaScript, a web app manifest and a service worker. Caddy adds HTTPS. Everything is open source; one binary and one database file.

## Run it locally

```sh
go mod tidy          # first time: downloads the SQLite driver and writes go.sum
go run .             # http://localhost:8080, data in ./data/training.db
go test ./...
```

With no `APP_PASSCODE` the app has no login screen, so only do that on your own machine. A fresh database is seeded with the current programme, the weekly plan and the sessions in `seed/strength-log.csv`.

## Progression rule

For each exercise: keep the weight until every set matches your best set's reps, then add one step (2.5 kg by default, 2 kg on dumbbells, 1.25 kg on cables). Front Squat builds to 6 reps before adding weight, restarts at 4 reps after a step, and never goes above 80 kg. These live in the `exercises` table (`step_kg`, `rep_top`, `rep_after_step`, `max_kg`).

## Deploy (free, always on)

Any Linux server with Docker works. Oracle Cloud's Always Free tier is a good fit: it doesn't sleep, and it has a Jerusalem region.

1. **Server**: create an Always Free VM (Ubuntu; the Ampere A1 shape, or the AMD micro shape if A1 has no capacity). In its subnet's security list allow TCP 80 and 443, and on the VM: `sudo iptables -I INPUT -p tcp -m multiport --dports 80,443 -j ACCEPT && sudo netfilter-persistent save`.
2. **Docker**: `curl -fsSL https://get.docker.com | sh`, then `sudo usermod -aG docker $USER` and log in again.
3. **Domain**: get a free subdomain at duckdns.org and point it at the VM's public IP.
4. **App**:
   ```sh
   git clone <this repo> training && cd training
   cp .env.example .env && nano .env      # DOMAIN, APP_PASSCODE, APP_SECRET, INTERVALS_API_KEY
   docker compose up -d --build
   ```
5. **iPhone**: open `https://<your domain>` in Safari, sign in, then Share → Add to Home Screen.

Update after a change: `git pull && docker compose up -d --build`.

## Backups

The data is one SQLite file in the `data` volume.

```sh
docker compose exec -T app /training -backup /data/backup.db && docker compose cp app:/data/backup.db ./training-$(date +%F).db
```

Signed in, `https://<your domain>/backup.db` downloads a copy too. A daily host cron job running the first command is enough.

## Importing sets

`training -import-csv file.csv` imports rows of `date,session,exercise,set,weight_kg,reps,session_rpe` (session is `Upper` or `Lower`). Existing sessions are left alone.

## Layout

| File | What it does |
|---|---|
| `main.go` | config, startup, flags |
| `db.go` | schema, seed data, CSV import |
| `store.go` | queries |
| `progression.go` | next-target rule, next gym session |
| `intervals.go` | intervals.icu sync into a local cache (every 10 min) |
| `handlers.go` | routes and pages |
| `chart.go` | server-side SVG chart |
| `auth.go` | passcode login, signed cookie |
| `templates/`, `static/` | HTML, CSS, JS, manifest, service worker, icons |
| `driver_local.go` | dev-only SQLite driver over the system libsqlite3 (`-tags localsqlite`) |
