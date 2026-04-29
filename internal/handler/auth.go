package handler

import (
	"net/http"

	"hookcast/internal/config"
)

// LoginGet renders the login form.
func (a *App) LoginGet(w http.ResponseWriter, r *http.Request) {
	a.render(w, r, "login.html", nil)
}

// LoginPost validates credentials and issues a session cookie.
func (a *App) LoginPost(cfg *config.Config) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseForm(); err != nil {
			http.Error(w, "bad form", http.StatusBadRequest)
			return
		}
		user := r.PostFormValue("username")
		pass := r.PostFormValue("password")
		if user != cfg.AdminUsername || !cfg.VerifyPassword(pass) {
			a.render(w, r, "login.html", map[string]any{"Error": "Invalid credentials"})
			return
		}
		a.Auth.Issue(w)
		http.Redirect(w, r, "/", http.StatusSeeOther)
	}
}

// Logout clears the session cookie.
func (a *App) Logout(w http.ResponseWriter, r *http.Request) {
	a.Auth.Clear(w)
	http.Redirect(w, r, "/login", http.StatusSeeOther)
}
