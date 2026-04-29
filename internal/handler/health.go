package handler

import (
	"encoding/json"
	"net/http"
)

// Healthz is a public (unauthenticated) endpoint for uptime monitors and
// orchestrators. Returns 200 OK as long as the process is running.
func (a *App) Healthz(w http.ResponseWriter, r *http.Request) {
	projects := a.Store.Projects()

	sourceCount := 0
	for _, p := range projects {
		sourceCount += len(a.Store.Sources(p.ID))
	}

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"ok":               true,
		"projects":         len(projects),
		"sources":          sourceCount,
		"pending_failures": a.Store.FailedCount(),
	})
}
