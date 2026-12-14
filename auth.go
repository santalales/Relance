package main

import (
	"context"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// Accounts: a name and a password (PBKDF2-SHA256). Signing in stores a
// random token in a cookie; the logins table keeps only its SHA-256, so a
// copy of the database can't be used to sign in.

const (
	authCookie  = "tr_session"
	loginTTL    = 400 * 24 * time.Hour // browsers cap cookies at 400 days
	pbkdf2Iters = 200_000              // ~0.5 s on the 1/8-OCPU server; sign-in is rare
	minPassword = 8
)

type User struct {
	ID   int64
	Name string
}

type userKey struct{}

// currentUser is the signed-in user; requireAuth guarantees one on every
// page that isn't public.
func currentUser(r *http.Request) *User {
	u, _ := r.Context().Value(userKey{}).(*User)
	return u
}

// uid is the signed-in user's id.
func uid(r *http.Request) int64 {
	if u := currentUser(r); u != nil {
		return u.ID
	}
	return 0
}

func hashPassword(pw string) (string, error) {
	salt := make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		return "", err
	}
	key, err := pbkdf2.Key(sha256.New, pw, salt, pbkdf2Iters, 32)
	if err != nil {
		return "", err
	}
	b64 := base64.RawStdEncoding
	return fmt.Sprintf("pbkdf2-sha256$%d$%s$%s", pbkdf2Iters, b64.EncodeToString(salt), b64.EncodeToString(key)), nil
}

func checkPassword(stored, pw string) bool {
	parts := strings.Split(stored, "$")
	if len(parts) != 4 || parts[0] != "pbkdf2-sha256" {
		return false
	}
	iters, err := strconv.Atoi(parts[1])
	b64 := base64.RawStdEncoding
	salt, err2 := b64.DecodeString(parts[2])
	want, err3 := b64.DecodeString(parts[3])
	if err != nil || err2 != nil || err3 != nil || iters < 1 {
		return false
	}
	got, err := pbkdf2.Key(sha256.New, pw, salt, iters, len(want))
	return err == nil && subtle.ConstantTimeCompare(got, want) == 1
}

func tokenHash(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

func userCount(db *sql.DB) int {
	var n int
	_ = db.QueryRow(`SELECT count(*) FROM users`).Scan(&n)
	return n
}

// createUser adds an account. The first account gets id 1 (ownerID) and
// so owns the data that existed before accounts did.
func createUser(db *sql.DB, name, password string) (int64, error) {
	hash, err := hashPassword(password)
	if err != nil {
		return 0, err
	}
	now := time.Now().UTC().Format(time.RFC3339)
	var res sql.Result
	if userCount(db) == 0 {
		res, err = db.Exec(`INSERT INTO users (id, name, pass_hash, created_at) VALUES (?,?,?,?)`, ownerID, name, hash, now)
	} else {
		res, err = db.Exec(`INSERT INTO users (name, pass_hash, created_at) VALUES (?,?,?)`, name, hash, now)
	}
	if err != nil {
		return 0, err
	}
	id, _ := res.LastInsertId()
	return id, setupUser(db, id)
}

// startLogin signs the user in on this device.
func (a *App) startLogin(w http.ResponseWriter, r *http.Request, id int64) error {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return err
	}
	token := hex.EncodeToString(b)
	now := time.Now().UTC()
	_, _ = a.db.Exec(`DELETE FROM logins WHERE expires_at < ?`, now.Format(time.RFC3339))
	if _, err := a.db.Exec(`INSERT INTO logins (token_hash, user_id, expires_at) VALUES (?,?,?)`,
		tokenHash(token), id, now.Add(loginTTL).Format(time.RFC3339)); err != nil {
		return err
	}
	http.SetCookie(w, &http.Cookie{
		Name:     authCookie,
		Value:    token,
		Path:     "/",
		MaxAge:   int(loginTTL.Seconds()),
		HttpOnly: true,
		Secure:   r.TLS != nil || r.Header.Get("X-Forwarded-Proto") == "https",
		SameSite: http.SameSiteLaxMode,
	})
	return nil
}

func (a *App) userFromCookie(r *http.Request) *User {
	c, err := r.Cookie(authCookie)
	if err != nil || c.Value == "" {
		return nil
	}
	u := &User{}
	err = a.db.QueryRow(`SELECT u.id, u.name FROM logins l JOIN users u ON u.id = l.user_id WHERE l.token_hash=? AND l.expires_at > ?`,
		tokenHash(c.Value), time.Now().UTC().Format(time.RFC3339)).Scan(&u.ID, &u.Name)
	if err != nil {
		return nil
	}
	return u
}

// requireAuth sends anyone not signed in to /login. Static files, the
// manifest and the service worker stay public so the home-screen icon and
// offline shell work.
func (a *App) requireAuth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := r.URL.Path
		public := p == "/login" || p == "/signup" || p == "/healthz" || p == "/sw.js" || p == "/manifest.webmanifest" || strings.HasPrefix(p, "/static/")
		if u := a.userFromCookie(r); u != nil {
			next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), userKey{}, u)))
			return
		}
		if public {
			next.ServeHTTP(w, r)
			return
		}
		if r.Method == http.MethodGet {
			http.Redirect(w, r, "/login", http.StatusSeeOther)
			return
		}
		http.Error(w, "sign in first", http.StatusUnauthorized)
	})
}

type authData struct {
	Name      string
	CanSignup bool // the sign-up page is open (first account, or a sign-up code is set)
	NeedCode  bool
}

// signupOpen: with SIGNUP_CODE set, every new account needs it (the first
// one too, so a stranger can't claim the owner account on a fresh server).
// Without it, only the first account can be created (handy locally).
func (a *App) signupOpen() (open, needCode bool) {
	if a.cfg.SignupCode != "" {
		return true, true
	}
	return userCount(a.db) == 0, false
}

func (a *App) handleLogin(w http.ResponseWriter, r *http.Request) {
	open, _ := a.signupOpen()
	d := authData{CanSignup: open}
	if r.Method != http.MethodPost {
		if userCount(a.db) == 0 {
			http.Redirect(w, r, "/signup", http.StatusSeeOther)
			return
		}
		a.render(w, r, "login", page{Title: "Sign in", Data: d})
		return
	}
	d.Name = strings.TrimSpace(r.FormValue("name"))
	var id int64
	var hash string
	err := a.db.QueryRow(`SELECT id, pass_hash FROM users WHERE name = ? COLLATE NOCASE`, d.Name).Scan(&id, &hash)
	if err != nil || !checkPassword(hash, r.FormValue("password")) {
		time.Sleep(time.Second) // slow down guessing
		w.WriteHeader(http.StatusUnauthorized)
		a.render(w, r, "login", page{Title: "Sign in", Error: "Wrong name or password.", Data: d})
		return
	}
	if err := a.startLogin(w, r, id); err != nil {
		a.fail(w, err)
		return
	}
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

func (a *App) handleSignup(w http.ResponseWriter, r *http.Request) {
	open, needCode := a.signupOpen()
	d := authData{CanSignup: open, NeedCode: needCode}
	if !open {
		w.WriteHeader(http.StatusForbidden)
		a.render(w, r, "signup", page{Title: "Create account", Error: "New accounts are closed.", Data: d})
		return
	}
	if r.Method != http.MethodPost {
		a.render(w, r, "signup", page{Title: "Create account", Data: d})
		return
	}
	d.Name = strings.TrimSpace(r.FormValue("name"))
	pw := r.FormValue("password")
	fail := func(msg string) {
		w.WriteHeader(http.StatusBadRequest)
		a.render(w, r, "signup", page{Title: "Create account", Error: msg, Data: d})
	}
	if needCode && subtle.ConstantTimeCompare([]byte(r.FormValue("code")), []byte(a.cfg.SignupCode)) != 1 {
		time.Sleep(time.Second)
		fail("Wrong sign-up code.")
		return
	}
	if d.Name == "" || len(d.Name) > 40 {
		fail("Pick a name of up to 40 characters.")
		return
	}
	if len(pw) < minPassword {
		fail(fmt.Sprintf("Use at least %d characters for the password.", minPassword))
		return
	}
	var taken int
	_ = a.db.QueryRow(`SELECT count(*) FROM users WHERE name = ? COLLATE NOCASE`, d.Name).Scan(&taken)
	if taken > 0 {
		fail("That name is taken.")
		return
	}
	id, err := createUser(a.db, d.Name, pw)
	if err != nil {
		a.fail(w, err)
		return
	}
	if err := a.startLogin(w, r, id); err != nil {
		a.fail(w, err)
		return
	}
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

func (a *App) handleLogout(w http.ResponseWriter, r *http.Request) {
	if c, err := r.Cookie(authCookie); err == nil {
		_, _ = a.db.Exec(`DELETE FROM logins WHERE token_hash=?`, tokenHash(c.Value))
	}
	http.SetCookie(w, &http.Cookie{Name: authCookie, Value: "", Path: "/", MaxAge: -1, HttpOnly: true, SameSite: http.SameSiteLaxMode})
	// Drop pages the service worker cached for this user.
	w.Header().Set("Clear-Site-Data", `"cache"`)
	http.Redirect(w, r, "/login", http.StatusSeeOther)
}
