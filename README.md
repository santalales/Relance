# Relance

A small, fast personal training tracker that installs on an iPhone home screen.

- **Today** (a page for any day: ‹ › or swipe): what is left to do first, then what was done (side by side on a computer): rides and runs, workouts with their sets, and what is planned that day (plus a day-planned workout missed earlier in the week). Each workout is a closed card with its name, status and its Log or Done button; tap it to see its exercises. On a tap-when-done list, a tap on Log marks it done as planned (the button turns into a green Done); "Change" in the opened card logs what was actually done that day: remove or add exercises and change the amounts. The "Log a workout" button logs a new workout, or (from a dropdown) any workout of the routine, on that day.
- **Log**: a workout's exercises set by set, starting from what was done last time; change what differs and save. Remove an exercise, add one, add a set or remove the last one (its ✕), for that day only; the routine stays as it is. Tracking only: no targets or suggestions.
- **Week**: one week, starting Sunday or Monday (Settings): rides and runs with their type (done and planned), workouts and ticks, and the week's totals by type. Tap a day to open it; tap a ride on its day to see its power, heart rate, elevation and so on.
- **Phone or desktop**: one column with tabs at the bottom on a phone; tabs on top and two columns on a desktop; tabs down the side when a phone is turned sideways. The week shows seven days across on wide screens.
- **Progress**: pick an exercise and see its estimated 1RM (Epley, from sets of 1–10 reps) or its volume (its best single set, kg × reps) per session, on one chart; tap a line's chip to hide or show it (with both shown, each is drawn as the change since its first session so they share one axis). Hover a point for its date and value; tap one to see that day's sets under the chart (the latest session is shown until you do). Pick each line's colour in Settings. The list starts as Bench Press, Deadlift, Back Squat, Overhead Press and Pull-up; change it in Settings.
- **Routine**: edited in three short steps. 1) How many times a week for each type: Gym, Mobility (physio included), Stretching, Foam rolling. 2) Tap a type to list its workouts and how often each happens (one workout can happen twice a week). 3) Tap a workout for its exercises: type one or pick from the library. Each workout is either tapped done or logged with sets and reps (planned sets × reps, or a free amount such as "3 × 12" for tap-when-done lists). A workout can also be pinned to days instead of a count.
- **Settings**: light, dark or system theme; the Progress list (tap to remove, search or filter by category to add); connections (intervals.icu now, Strava and Garmin later); backup download.

## Routine changes keep your history

A routine is never changed once it's in use. "Edit routine" works on a copy (which can be discarded, and is dropped an hour after its last edit); "Save and use from today" archives the old version (with an end date) and starts the new one. Workouts stay linked to the session they were done under, so old weeks still show what was planned then, and an exercise's history carries over to any routine that includes it. "Use again" on a previous routine opens a copy of it to check and save from today.

A workout done outside the plan is kept as an *extra* session of the routine in force that day: it has its own name, type and exercises, but is never scheduled or copied into a new routine.

Stack: Go (standard library HTTP server and HTML templates), SQLite (`modernc.org/sqlite`, pure Go), plain CSS and ~50 lines of JavaScript, a web app manifest and a service worker. Caddy adds HTTPS. Everything is open source; one binary and one database file.

## Run it locally

```sh
go run .             # http://localhost:8080, data in ./data/training.db
go test ./...
```

The first visit asks you to create an account (no sign-up code is needed locally while `SIGNUP_CODE` is empty and there are no accounts yet). A fresh database has the exercise library but no routine: build one under Routine. (`seed/strength-log.csv` is the test history; `go test` uses it with a sample routine.)

## Accounts

Each person signs in with a name and password and sees only their own routine, workouts, Progress list, intervals.icu connection and settings. The built-in exercise library is shared; exercises someone adds are theirs.

- **Creating an account** needs the `SIGNUP_CODE` from `.env`. Without one, only the first account can be created.
- **The first account** (the owner) owns everything that was in the database before accounts existed, and is the only one that can download the whole-database backup.
- Passwords are stored as PBKDF2-SHA256 hashes; a sign-in lasts 400 days per device. Sign out is in Settings.

## Progress charts

- **Estimated 1RM**: the best set of each session by the Epley equation, kg × (1 + reps/30). Only sets of 1 to 10 reps count, since prediction equations lose accuracy above 10 (Reynolds, Gordon & Robergs 2006, JSCR 20(3); LeSuer et al. 1997, JSCR 11(4)). The equations assume a set taken to failure, so a set stopped short gives a conservative value.
- **Volume**: the volume load (kg × reps) of the session's best single set, so a session reads by its heaviest work rather than by how many sets were done. Volume load, kg × reps, is the usual practical measure of resistance-training work (McBride et al. 2009, JSCR 23(1); Scott et al. 2016, Sports Med 46(5)); here it is taken per set, not summed. Bodyweight exercises show the most reps in a set instead.

## Deploy (free, always on)

Any Linux server with Docker works. Oracle Cloud's Always Free tier is a good fit: it doesn't sleep, and it has a Jerusalem region.

The server never compiles anything. Every push to `main` makes GitHub Actions run the tests and build the image (`.github/workflows/image.yml`), which it publishes as `ghcr.io/santalales/training-app:latest`; the server only pulls it. That is what makes the 1 GB AMD micro VM enough.

1. **Server**: create an Always Free VM (Ubuntu; the Ampere A1 shape, or the AMD micro shape if A1 has no capacity). In its subnet's security list allow TCP 80 and 443, and on the VM: `sudo iptables -I INPUT -p tcp -m multiport --dports 80,443 -j ACCEPT && sudo netfilter-persistent save`.
2. **Docker**: `curl -fsSL https://get.docker.com | sh`, then `sudo usermod -aG docker $USER` and log in again.
3. **Domain**: get a free subdomain at duckdns.org and point it at the VM's public IP.
4. **App**:
   ```sh
   git clone <this repo> training && cd training
   cp .env.example .env && nano .env      # DOMAIN, SIGNUP_CODE
   docker login ghcr.io -u santalales     # once; the password is a GitHub token with only read:packages
   docker compose pull && docker compose up -d --no-build
   ```
5. **iPhone**: open `https://<your domain>` in Safari, create your account (with the sign-up code), then Share → Add to Home Screen.
6. **intervals.icu**: in the app, Settings → Connections, paste your athlete ID and API key.

Update after a change: push to `main`. Once the automatic updates below are set up, the server updates itself when the **image** workflow goes green. Without them, run `./deploy.sh` on the server (it pulls the code and image and restarts the app).

### Automatic updates

After the image is built, the workflow's `deploy` job connects to the server over SSH and runs `deploy.sh`. Its key can do nothing else: the server's `authorized_keys` forces that one command. Until the secrets below exist, the job is skipped. One-time setup, on the server:

```sh
cd ~/training && git pull                 # gets deploy.sh
ssh-keygen -t ed25519 -N '' -C github-deploy -f ~/deploy_key
echo "command=\"$HOME/training/deploy.sh\",restrict $(cat ~/deploy_key.pub)" >> ~/.ssh/authorized_keys
cat ~/deploy_key                          # → secret DEPLOY_KEY
echo "$(grep ^DOMAIN= .env | cut -d= -f2) $(cut -d' ' -f1,2 /etc/ssh/ssh_host_ed25519_key.pub)"   # → secret DEPLOY_KNOWN_HOSTS
rm ~/deploy_key ~/deploy_key.pub
```

Then on GitHub, Settings → Secrets and variables → Actions, add four repository secrets: `DEPLOY_HOST` (the domain), `DEPLOY_USER` (the server user, e.g. `ubuntu`), `DEPLOY_KEY` and `DEPLOY_KNOWN_HOSTS` (the two outputs above). Port 22 must stay open in the VM's security list, as it is by default.

## Backups

The data is one SQLite file in the `data` volume.

```sh
docker compose exec -T app /training -backup /data/backup.db && docker compose cp app:/data/backup.db ./training-$(date +%F).db
```

Signed in as the owner, `https://<your domain>/backup.db` downloads a copy too (it holds every account's data). A daily host cron job running the first command is enough.

## Importing sets

`training -import-csv file.csv [-user name]` imports rows of `date,session,exercise,set,weight_kg,reps,session_rpe` into one account (the first account by default). The session name is matched to a session of that account's routine in force on that date (`Upper` matches `Upper body`). Existing workouts are left alone.

## Layout

| File | What it does |
|---|---|
| `main.go` | config, startup, flags |
| `db.go` | migrations, exercise library, CSV import |
| `store.go` | queries |
| `format.go` | weights, sets, weeks |
| `day.go` | the day page (Today) and what is due |
| `week.go` | the week |
| `extra.go` | workouts done outside the plan |
| `activity.go` | ride and run detail |
| `progress.go` | estimated 1RM and volume |
| `intervals.go` | intervals.icu sync into a local cache (every 10 min) |
| `handlers.go` | routes and pages |
| `logform.go` | the log form and its on-the-fly changes |
| `listform.go` | a tap-when-done list logged with that day's changes |
| `routine.go` | routine versions (draft, active, archived) and the builder |
| `settings.go` | theme, Progress exercises, connections |
| `chart.go` | server-side SVG chart |
| `auth.go` | accounts: sign-up, sign-in, sign-out |
| `templates/`, `static/` | HTML, CSS, JS, manifest, service worker, icons |
| `driver_local.go` | dev-only SQLite driver over the system libsqlite3 (`-tags localsqlite`) |
