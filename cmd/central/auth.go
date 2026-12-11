package main

import (
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/markpawl/allhands-fairstream/internal/auth"
)

const (
	sessionCookie = "sid"
	sessionTTL    = 30 * 24 * time.Hour
)

type user struct {
	ID    string `json:"id"`
	Email string `json:"email"`
}

// register creates a listener account. This is the thin, local implementation:
// the users/credentials split means a hosted identity provider can be added
// beside it without migrating anyone.
func (a *app) register(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Email    string `json:"email"`
		Password string `json:"password"`
	}
	if !decode(w, r, &in) {
		return
	}

	email := strings.ToLower(strings.TrimSpace(in.Email))
	if !strings.Contains(email, "@") || len(email) < 5 {
		fail(w, http.StatusBadRequest, "a valid email is required")
		return
	}
	if len(in.Password) < 8 {
		fail(w, http.StatusBadRequest, "password must be at least 8 characters")
		return
	}

	hash, err := auth.HashPassword(in.Password)
	if err != nil {
		fail(w, http.StatusInternalServerError, "could not hash password")
		return
	}

	userID := newID()
	_, err = a.store.db.Exec(`
		INSERT INTO users (id, email, created_at) VALUES (?, ?, ?)`,
		userID, email, time.Now().UnixMilli())
	if err != nil {
		if strings.Contains(strings.ToLower(err.Error()), "unique") {
			fail(w, http.StatusConflict, "that email is already registered")
			return
		}
		fail(w, http.StatusInternalServerError, err.Error())
		return
	}

	if _, err := a.store.db.Exec(`
		INSERT INTO credentials (id, user_id, kind, secret_hash, created_at) VALUES (?, ?, 'password', ?, ?)`,
		newID(), userID, hash, time.Now().UnixMilli()); err != nil {
		fail(w, http.StatusInternalServerError, err.Error())
		return
	}

	a.startSession(w, userID)
	writeJSON(w, http.StatusOK, user{ID: userID, Email: email})
}

func (a *app) login(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Email    string `json:"email"`
		Password string `json:"password"`
	}
	if !decode(w, r, &in) {
		return
	}
	email := strings.ToLower(strings.TrimSpace(in.Email))

	var userID, hash string
	err := a.store.db.QueryRow(`
		SELECT u.id, c.secret_hash FROM users u
		JOIN credentials c ON c.user_id = u.id AND c.kind = 'password'
		WHERE u.email = ?`, email).Scan(&userID, &hash)
	if errors.Is(err, sql.ErrNoRows) {
		fail(w, http.StatusUnauthorized, "email or password is incorrect")
		return
	}
	if err != nil {
		fail(w, http.StatusInternalServerError, err.Error())
		return
	}
	if !auth.VerifyPassword(in.Password, hash) {
		fail(w, http.StatusUnauthorized, "email or password is incorrect")
		return
	}

	a.startSession(w, userID)
	writeJSON(w, http.StatusOK, user{ID: userID, Email: email})
}

func (a *app) startSession(w http.ResponseWriter, userID string) {
	token, hash, err := auth.NewToken()
	if err != nil {
		fail(w, http.StatusInternalServerError, "could not start session")
		return
	}
	now := time.Now()
	if _, err := a.store.db.Exec(`
		INSERT INTO sessions (id, user_id, created_at, expires_at) VALUES (?, ?, ?, ?)`,
		hash, userID, now.UnixMilli(), now.Add(sessionTTL).UnixMilli()); err != nil {
		fail(w, http.StatusInternalServerError, "could not start session")
		return
	}

	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookie,
		Value:    token,
		Path:     "/",
		HttpOnly: true,
		Secure:   a.cookieSecure,
		SameSite: http.SameSiteLaxMode,
		Expires:  now.Add(sessionTTL),
	})
}

func (a *app) logout(w http.ResponseWriter, r *http.Request) {
	if c, err := r.Cookie(sessionCookie); err == nil {
		_, _ = a.store.db.Exec(`DELETE FROM sessions WHERE id = ?`, auth.HashToken(c.Value))
	}
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookie,
		Value:    "",
		Path:     "/",
		HttpOnly: true,
		Secure:   a.cookieSecure,
		SameSite: http.SameSiteLaxMode,
		MaxAge:   -1,
	})
	writeJSON(w, http.StatusOK, map[string]string{"status": "signed out"})
}

func (a *app) currentUser(r *http.Request) (user, bool) {
	c, err := r.Cookie(sessionCookie)
	if err != nil || c.Value == "" {
		return user{}, false
	}

	var u user
	err = a.store.db.QueryRow(`
		SELECT u.id, u.email FROM sessions s JOIN users u ON u.id = s.user_id
		WHERE s.id = ? AND s.expires_at > ?`,
		auth.HashToken(c.Value), time.Now().UnixMilli()).Scan(&u.ID, &u.Email)
	if err != nil {
		return user{}, false
	}
	return u, true
}

// requireUser wraps a handler that needs a signed-in listener.
func (a *app) requireUser(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		u, ok := a.currentUser(r)
		if !ok {
			fail(w, http.StatusUnauthorized, "sign in to continue")
			return
		}
		next(w, r.WithContext(withUser(r.Context(), u)))
	}
}

func newID() string {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b)
}
