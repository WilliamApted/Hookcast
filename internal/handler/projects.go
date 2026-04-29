package handler

import (
	"errors"
	"net/http"

	"hookcast/internal/store"
)

// ProjectsList renders the project switcher / management page.
// No extra data needed: render() already injects .Projects for the sidebar,
// and the template reuses that same list.
func (a *App) ProjectsList(w http.ResponseWriter, r *http.Request) {
	a.render(w, r, "projects.html", nil)
}

// ProjectsCreate handles POST /projects.
func (a *App) ProjectsCreate(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	p, err := a.Store.AddProject(r.PostFormValue("name"))
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	http.Redirect(w, r, "/projects/"+p.ID+"/sources", http.StatusSeeOther)
}

// ProjectsRename handles POST /projects/{pid}/rename.
func (a *App) ProjectsRename(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	pid := r.PathValue("pid")
	if err := a.Store.RenameProject(pid, r.PostFormValue("name")); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			http.NotFound(w, r)
			return
		}
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	http.Redirect(w, r, "/projects", http.StatusSeeOther)
}

// ProjectsDelete handles POST /projects/{pid}/delete. Cascades to sources & rules.
func (a *App) ProjectsDelete(w http.ResponseWriter, r *http.Request) {
	pid := r.PathValue("pid")
	if err := a.Store.DeleteProject(pid); err != nil && !errors.Is(err, store.ErrNotFound) {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	http.Redirect(w, r, "/projects", http.StatusSeeOther)
}

// ProjectsDuplicate copies a project with all its sources and rules, giving
// each source a fresh endpoint token. Stats are not copied.
func (a *App) ProjectsDuplicate(w http.ResponseWriter, r *http.Request) {
	pid := r.PathValue("pid")
	newProject, err := a.Store.DuplicateProject(pid)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			http.NotFound(w, r)
			return
		}
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	http.Redirect(w, r, "/projects/"+newProject.ID+"/sources", http.StatusSeeOther)
}

// Root sends "/" to the flow graph page.
func (a *App) Root(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" {
		http.NotFound(w, r)
		return
	}
	http.Redirect(w, r, "/graph", http.StatusSeeOther)
}
