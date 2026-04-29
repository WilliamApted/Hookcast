// Package auth handles password verification and signed session cookies.
//
// Session model: a single cookie "hookcast_session" whose value is
//
//	base64(username) "." base64(unix_expiry) "." base64(hmac_sha256(key, username "." expiry))
//
// HMAC is over the URL-safe base64 payload to keep the cookie text-safe and
// avoid ambiguity around separator characters.
package auth

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"
)

const (
	cookieName    = "hookcast_session"
	sessionMaxAge = 7 * 24 * time.Hour
)

// Manager issues and validates session cookies.
type Manager struct {
	key      []byte
	username string
	secure   bool // set true in production behind TLS
}

// New builds a Manager. expectedUser is the only username accepted by Validate.
// secureCookie should be true when serving over HTTPS.
func New(key []byte, expectedUser string, secureCookie bool) *Manager {
	return &Manager{key: key, username: expectedUser, secure: secureCookie}
}

// Issue writes a fresh session cookie for the configured admin user.
func (m *Manager) Issue(w http.ResponseWriter) {
	exp := time.Now().Add(sessionMaxAge)
	value := m.sign(m.username, exp)
	http.SetCookie(w, &http.Cookie{
		Name:     cookieName,
		Value:    value,
		Path:     "/",
		Expires:  exp,
		HttpOnly: true,
		Secure:   m.secure,
		SameSite: http.SameSiteStrictMode,
	})
}

// Clear removes the session cookie.
func (m *Manager) Clear(w http.ResponseWriter) {
	http.SetCookie(w, &http.Cookie{
		Name:     cookieName,
		Value:    "",
		Path:     "/",
		Expires:  time.Unix(0, 0),
		MaxAge:   -1,
		HttpOnly: true,
		Secure:   m.secure,
		SameSite: http.SameSiteStrictMode,
	})
}

// Validate returns the authenticated username or an error.
func (m *Manager) Validate(r *http.Request) (string, error) {
	c, err := r.Cookie(cookieName)
	if err != nil {
		return "", err
	}
	parts := strings.Split(c.Value, ".")
	if len(parts) != 3 {
		return "", errors.New("malformed session")
	}
	userB, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return "", err
	}
	expB, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return "", err
	}
	exp, err := strconv.ParseInt(string(expB), 10, 64)
	if err != nil {
		return "", err
	}
	if time.Now().Unix() > exp {
		return "", errors.New("session expired")
	}
	gotMAC, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil {
		return "", err
	}
	wantMAC := m.mac(parts[0] + "." + parts[1])
	if !hmac.Equal(gotMAC, wantMAC) {
		return "", errors.New("bad signature")
	}
	user := string(userB)
	if user != m.username {
		return "", errors.New("user mismatch")
	}
	return user, nil
}

// RequireAuth wraps next with a redirect to /login if the session is missing.
func (m *Manager) RequireAuth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, err := m.Validate(r); err != nil {
			http.Redirect(w, r, "/login", http.StatusSeeOther)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (m *Manager) sign(user string, exp time.Time) string {
	u := base64.RawURLEncoding.EncodeToString([]byte(user))
	e := base64.RawURLEncoding.EncodeToString([]byte(strconv.FormatInt(exp.Unix(), 10)))
	mac := base64.RawURLEncoding.EncodeToString(m.mac(u + "." + e))
	return u + "." + e + "." + mac
}

func (m *Manager) mac(payload string) []byte {
	h := hmac.New(sha256.New, m.key)
	h.Write([]byte(payload))
	return h.Sum(nil)
}
