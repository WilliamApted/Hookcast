package handler

import (
	"errors"
	"net/http"
	"strconv"
	"time"

	"hookcast/internal/forwarder"
	"hookcast/internal/store"
)

// SourcesList renders /projects/{pid}/sources – every source in a project.
func (a *App) SourcesList(w http.ResponseWriter, r *http.Request) {
	pid := r.PathValue("pid")
	project, ok := a.Store.Project(pid)
	if !ok {
		http.NotFound(w, r)
		return
	}
	a.render(w, r, "project_sources.html", map[string]any{
		"Project":       project,
		"Sources":       a.Store.ProjectSourcesSnapshot(pid),
		"BufferEnabled": a.Store.BufferEnabled(),
		"BaseURL":       a.publicBaseURL(r),
	})
}

// SourcesPartial returns just the sources table for htmx polling.
func (a *App) SourcesPartial(w http.ResponseWriter, r *http.Request) {
	pid := r.PathValue("pid")
	if _, ok := a.Store.Project(pid); !ok {
		http.NotFound(w, r)
		return
	}
	a.renderPartial(w, "sources_table.html", map[string]any{
		"Project":       store.Project{ID: pid},
		"Sources":       a.Store.ProjectSourcesSnapshot(pid),
		"BufferEnabled": a.Store.BufferEnabled(),
		"BaseURL":       a.publicBaseURL(r),
	})
}

// SourcesCreate handles POST /projects/{pid}/sources.
func (a *App) SourcesCreate(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	pid := r.PathValue("pid")
	if _, ok := a.Store.Project(pid); !ok {
		http.NotFound(w, r)
		return
	}
	src, err := a.Store.AddSource(store.Source{
		ProjectID:        pid,
		Name:             r.PostFormValue("name"),
		VerifySecret:     r.PostFormValue("verify_secret"),
		VerifyHeader:     r.PostFormValue("verify_header"),
		ToleranceSeconds: atoiOrZero(r.PostFormValue("tolerance_seconds")),
	})
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	http.Redirect(w, r, "/projects/"+pid+"/sources/"+src.ID, http.StatusSeeOther)
}

// SourceDetail shows everything we know about one source: endpoint URL,
// verify config, counters, rules, and recent webhooks.
func (a *App) SourceDetail(w http.ResponseWriter, r *http.Request) {
	pid := r.PathValue("pid")
	sid := r.PathValue("sid")

	project, ok := a.Store.Project(pid)
	if !ok {
		http.NotFound(w, r)
		return
	}
	summary, ok := a.Store.SourceSnapshot(sid)
	if !ok || summary.Source.ProjectID != pid {
		http.NotFound(w, r)
		return
	}
	var replayError string
	if r.URL.Query().Get("replay_error") == "rate_limited" {
		replayError = "Replay rate limited — please wait a moment before trying again."
	}
	a.render(w, r, "source.html", map[string]any{
		"Project":       project,
		"Summary":       summary,
		"Rules":         a.Store.RulesForSource(sid),
		"BaseURL":       a.publicBaseURL(r),
		"BufferEnabled": a.Store.BufferEnabled(),
		"Entries":       a.Store.Buffer(sid),
		"Failures":      a.Store.FailedForSource(sid),
		"ReplayError":   replayError,
	})
}

// SourceEditForm renders the form for editing source verify config.
func (a *App) SourceEditForm(w http.ResponseWriter, r *http.Request) {
	pid := r.PathValue("pid")
	sid := r.PathValue("sid")
	project, ok := a.Store.Project(pid)
	if !ok {
		http.NotFound(w, r)
		return
	}
	src, ok := a.Store.Source(sid)
	if !ok || src.ProjectID != pid {
		http.NotFound(w, r)
		return
	}
	a.render(w, r, "edit_source.html", map[string]any{
		"Project": project,
		"Source":  src,
	})
}

// SourceUpdate handles POST /projects/{pid}/sources/{sid}/update.
func (a *App) SourceUpdate(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	pid := r.PathValue("pid")
	sid := r.PathValue("sid")
	src, ok := a.Store.Source(sid)
	if !ok || src.ProjectID != pid {
		http.NotFound(w, r)
		return
	}
	src.Name = r.PostFormValue("name")
	src.VerifySecret = r.PostFormValue("verify_secret")
	src.VerifyHeader = r.PostFormValue("verify_header")
	src.ToleranceSeconds = atoiOrZero(r.PostFormValue("tolerance_seconds"))
	if err := a.Store.UpdateSource(src); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			http.NotFound(w, r)
			return
		}
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	http.Redirect(w, r, "/projects/"+pid+"/sources/"+sid, http.StatusSeeOther)
}

// SourceRotateToken generates a fresh ingestion token for a source.
func (a *App) SourceRotateToken(w http.ResponseWriter, r *http.Request) {
	pid := r.PathValue("pid")
	sid := r.PathValue("sid")
	src, ok := a.Store.Source(sid)
	if !ok || src.ProjectID != pid {
		http.NotFound(w, r)
		return
	}
	if _, err := a.Store.RotateSourceToken(sid); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	http.Redirect(w, r, "/projects/"+pid+"/sources/"+sid, http.StatusSeeOther)
}

// SourceDelete cascades to rules + counters.
func (a *App) SourceDelete(w http.ResponseWriter, r *http.Request) {
	pid := r.PathValue("pid")
	sid := r.PathValue("sid")
	src, ok := a.Store.Source(sid)
	if !ok || src.ProjectID != pid {
		http.NotFound(w, r)
		return
	}
	if err := a.Store.DeleteSource(sid); err != nil && !errors.Is(err, store.ErrNotFound) {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	http.Redirect(w, r, "/projects/"+pid+"/sources", http.StatusSeeOther)
}

// SourceReset zeros the counters & buffer for a single source.
func (a *App) SourceReset(w http.ResponseWriter, r *http.Request) {
	pid := r.PathValue("pid")
	sid := r.PathValue("sid")
	src, ok := a.Store.Source(sid)
	if !ok || src.ProjectID != pid {
		http.NotFound(w, r)
		return
	}
	a.Store.ResetSource(sid)
	http.Redirect(w, r, "/projects/"+pid+"/sources/"+sid, http.StatusSeeOther)
}

// SourceTestSend fires a test payload through all forwarding rules for a source
// and returns an HTML partial with the per-target results. Called via HTMX.
func (a *App) SourceTestSend(w http.ResponseWriter, r *http.Request) {
	pid := r.PathValue("pid")
	sid := r.PathValue("sid")

	src, ok := a.Store.Source(sid)
	if !ok || src.ProjectID != pid {
		http.NotFound(w, r)
		return
	}

	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}

	payload := []byte(r.PostFormValue("payload"))
	if len(payload) == 0 {
		payload = []byte(`{"test":true}`)
	}

	results := forwarder.Forward(a.Store, &forwarder.Incoming{
		Source:     src,
		ReceivedAt: time.Now().UTC(),
		Method:     "POST",
		Headers:    http.Header{"Content-Type": []string{"application/json"}},
		Payload:    payload,
	})

	a.renderPartial(w, "source_test_result.html", map[string]any{
		"Results": results,
	})
}

func atoiOrZero(s string) int {
	if s == "" {
		return 0
	}
	n, err := strconv.Atoi(s)
	if err != nil {
		return 0
	}
	return n
}
