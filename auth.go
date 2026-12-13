package main

import (
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"net/http"
	"strings"
	"time"
)

const authCookie = "tr_auth"

func (a *App) authToken() string {
	m := hmac.New(sha256.New, []byte(a.cfg.Secret))
	m.Write([]byte("signed-in"))
	return hex.EncodeToString(m.Sum(nil))
}

func (a *App) signedIn(r *http.Request) bool {
	if a.cfg.Passcode == "" {
		return true
	}
	c, err := r.Cookie(authCookie)
	return err == nil && hmac.Equal([]byte(c.Value), []byte(a.authToken()))
}

// requireAuth sends anyone without the cookie to /login. Static files,
// the manifest and the service worker stay public so the home-screen icon
// and offline shell work.
func (a *App) requireAuth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := r.URL.Path
		public := p == "/login" || p == "/healthz" || p == "/sw.js" || p == "/manifest.webmanifest" || strings.HasPrefix(p, "/static/")
		if public || a.signedIn(r) {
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

func (a *App) handleLogin(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodGet {
		a.render(w, "login", page{Title: "Sign in"})
		return
	}
	pass := r.FormValue("passcode")
	if a.cfg.Passcode == "" || subtle.ConstantTimeCompare([]byte(pass), []byte(a.cfg.Passcode)) != 1 {
		time.Sleep(time.Second) // slow down guessing
		w.WriteHeader(http.StatusUnauthorized)
		a.render(w, "login", page{Title: "Sign in", Error: "Wrong passcode."})
		return
	}
	secure := r.TLS != nil || r.Header.Get("X-Forwarded-Proto") == "https"
	http.SetCookie(w, &http.Cookie{
		Name:     authCookie,
		Value:    a.authToken(),
		Path:     "/",
		MaxAge:   400 * 24 * 3600,
		HttpOnly: true,
		Secure:   secure,
		SameSite: http.SameSiteLaxMode,
	})
	http.Redirect(w, r, "/", http.StatusSeeOther)
}
