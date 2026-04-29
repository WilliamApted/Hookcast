package handler

import (
	"net/http"
	"strconv"
	"time"
)

// SettingsGet renders the settings page with the current runtime config.
func (a *App) SettingsGet(w http.ResponseWriter, r *http.Request) {
	a.render(w, r, "settings.html", map[string]any{
		"Config":     a.Config,
		"Addr":       a.Addr,
		"DataDir":    a.DataDir,
		"BufferSize": a.BufferSize,
		"Saved":      r.URL.Query().Get("saved") == "1",
	})
}

// SettingsPost updates runtime-tunable settings, persists them to config.json,
// and applies them immediately without a restart.
func (a *App) SettingsPost(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}

	replaySecs, _ := strconv.Atoi(r.FormValue("replay_min_interval"))
	if replaySecs < 0 {
		replaySecs = 0
	}
	failedMB, _ := strconv.ParseInt(r.FormValue("failed_max_mb"), 10, 64)
	if failedMB < 0 {
		failedMB = 0
	}

	a.Config.ReplayMinInterval = replaySecs
	a.Config.FailedMaxMB = failedMB
	if err := a.Config.Save(); err != nil {
		http.Error(w, "failed to save settings: "+err.Error(), http.StatusInternalServerError)
		return
	}

	// Apply immediately — no restart needed.
	a.SetReplayInterval(time.Duration(replaySecs) * time.Second)
	a.Store.SetFailedMaxMB(failedMB)

	http.Redirect(w, r, "/settings?saved=1", http.StatusSeeOther)
}
