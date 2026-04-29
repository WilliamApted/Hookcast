package handler

import "net/http"

// Buffer renders the in-memory ring buffer for a source.
// URL: /projects/{pid}/sources/{sid}/buffer
func (a *App) Buffer(w http.ResponseWriter, r *http.Request) {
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
	a.render(w, r, "buffer.html", map[string]any{
		"Project":       project,
		"Source":        src,
		"Entries":       a.Store.Buffer(sid),
		"BufferEnabled": a.Store.BufferEnabled(),
	})
}

// BufferPartial is the htmx-pollable inner table.
// URL: /projects/{pid}/sources/{sid}/buffer/partial
func (a *App) BufferPartial(w http.ResponseWriter, r *http.Request) {
	pid := r.PathValue("pid")
	sid := r.PathValue("sid")
	src, ok := a.Store.Source(sid)
	if !ok || src.ProjectID != pid {
		http.NotFound(w, r)
		return
	}
	a.renderPartial(w, "buffer_table.html", map[string]any{
		"Source":  src,
		"Entries": a.Store.Buffer(sid),
	})
}
