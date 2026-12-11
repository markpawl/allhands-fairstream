package main

import (
	"crypto/subtle"
	"log"
	"net/http"
)

// ownerOnly guards the artist's own surface: the dashboard and the revenue
// endpoints behind it. With no credentials configured the surface stays open,
// which is fine on a laptop and wrong on a public host, so say so in the log.
func (a *app) ownerOnly(next http.HandlerFunc) http.HandlerFunc {
	if a.dashUser == "" || a.dashPass == "" {
		return next
	}
	return func(w http.ResponseWriter, r *http.Request) {
		user, pass, ok := r.BasicAuth()
		if !ok ||
			subtle.ConstantTimeCompare([]byte(user), []byte(a.dashUser)) != 1 ||
			subtle.ConstantTimeCompare([]byte(pass), []byte(a.dashPass)) != 1 {
			w.Header().Set("WWW-Authenticate", `Basic realm="artist dashboard", charset="UTF-8"`)
			http.Error(w, "authentication required", http.StatusUnauthorized)
			return
		}
		next(w, r)
	}
}

func (a *app) warnOpenDashboard() {
	if a.dashUser == "" || a.dashPass == "" {
		log.Printf("dashboard and /admin are unauthenticated; set DASHBOARD_USER and DASHBOARD_PASSWORD before exposing this host")
	}
}
