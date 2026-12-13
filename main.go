// Command training is a small, fast personal training tracker:
// gym sessions with progression targets, daily recovery ticks
// (physio, foam roller, stretch) and a week view that includes
// rides from intervals.icu. One binary, one SQLite file.
package main

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"embed"
	"encoding/hex"
	"errors"
	"flag"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"
	_ "time/tzdata" // the container image has no zoneinfo
)

//go:embed templates/*.html
var templateFS embed.FS

//go:embed static
var staticFS embed.FS

//go:embed seed/strength-log.csv
var seedCSV []byte

// Config comes from environment variables (see .env.example).
type Config struct {
	Addr         string // ADDR, default :8080
	DBPath       string // DB_PATH, default data/training.db
	Passcode     string // APP_PASSCODE; empty disables the login screen (local use only)
	Secret       string // APP_SECRET; signs the login cookie
	TZ           string // TZ_NAME, default Asia/Jerusalem
	IntervalsKey string // INTERVALS_API_KEY; empty disables the intervals.icu sync
	AthleteID    string // INTERVALS_ATHLETE_ID
}

// App holds everything the handlers need.
type App struct {
	cfg   Config
	db    *sql.DB
	loc   *time.Location
	pages map[string]*pageTemplate
	iv    *Intervals
	now   func() time.Time
}

func env(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

func loadConfig() Config {
	c := Config{
		Addr:         env("ADDR", ":8080"),
		DBPath:       env("DB_PATH", "data/training.db"),
		Passcode:     os.Getenv("APP_PASSCODE"),
		Secret:       os.Getenv("APP_SECRET"),
		TZ:           env("TZ_NAME", "Asia/Jerusalem"),
		IntervalsKey: os.Getenv("INTERVALS_API_KEY"),
		AthleteID:    env("INTERVALS_ATHLETE_ID", "i423989"),
	}
	if c.Secret == "" && c.Passcode != "" {
		sum := sha256.Sum256([]byte("training-app:" + c.Passcode))
		c.Secret = hex.EncodeToString(sum[:])
	}
	return c
}

func main() {
	importPath := flag.String("import-csv", "", "import a strength-log CSV (date,session,exercise,set,weight_kg,reps,session_rpe) and exit")
	backupPath := flag.String("backup", "", "write a consistent copy of the database to this path and exit")
	flag.Parse()

	cfg := loadConfig()
	loc, err := time.LoadLocation(cfg.TZ)
	if err != nil {
		log.Fatalf("time zone %q: %v", cfg.TZ, err)
	}

	db, err := openDB(cfg.DBPath)
	if err != nil {
		log.Fatalf("open database: %v", err)
	}
	defer db.Close()
	if err := migrate(db); err != nil {
		log.Fatalf("migrate: %v", err)
	}
	if err := seed(db); err != nil {
		log.Fatalf("seed: %v", err)
	}

	if *backupPath != "" {
		if _, err := db.Exec(`VACUUM INTO ?`, *backupPath); err != nil {
			log.Fatal(err)
		}
		log.Printf("backup written to %s", *backupPath)
		return
	}
	if *importPath != "" {
		data, err := os.ReadFile(*importPath)
		if err != nil {
			log.Fatal(err)
		}
		n, err := importCSV(db, data)
		if err != nil {
			log.Fatal(err)
		}
		log.Printf("imported %d sets", n)
		return
	}

	app := &App{cfg: cfg, db: db, loc: loc, now: time.Now}
	app.pages = mustPages()
	app.iv = newIntervals(cfg, db)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if app.iv.Enabled() {
		go app.iv.Loop(ctx, app.today)
	} else {
		log.Print("INTERVALS_API_KEY not set: rides won't show in the week view")
	}
	if cfg.Passcode == "" {
		log.Print("APP_PASSCODE not set: the app is open to anyone who can reach it")
	}

	srv := &http.Server{
		Addr:              cfg.Addr,
		Handler:           app.routes(),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       120 * time.Second,
	}
	go func() {
		<-ctx.Done()
		sctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(sctx)
	}()
	log.Printf("listening on %s", cfg.Addr)
	if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		log.Fatal(err)
	}
}

// today is the current date in the app's time zone, at midnight.
func (a *App) today() time.Time {
	n := a.now().In(a.loc)
	return time.Date(n.Year(), n.Month(), n.Day(), 0, 0, 0, 0, a.loc)
}
