package handler

import (
	"errors"
	"net/http"

	"hookcast/internal/store"
)

// RulesCreate adds a rule under a source. URL: POST /projects/{pid}/sources/{sid}/rules.
func (a *App) RulesCreate(w http.ResponseWriter, r *http.Request) {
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
	if _, err := a.Store.AddRule(store.Rule{
		SourceID:       sid,
		Target:         r.PostFormValue("target"),
		OutgoingSecret: r.PostFormValue("outgoing_secret"),
	}); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	http.Redirect(w, r, "/projects/"+pid+"/sources/"+sid, http.StatusSeeOther)
}

// RulesEditForm renders the rule edit form.
func (a *App) RulesEditForm(w http.ResponseWriter, r *http.Request) {
	pid := r.PathValue("pid")
	sid := r.PathValue("sid")
	rid := r.PathValue("rid")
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
	rule, ok := a.Store.Rule(rid)
	if !ok || rule.SourceID != sid {
		http.NotFound(w, r)
		return
	}
	a.render(w, r, "edit_rule.html", map[string]any{
		"Project": project,
		"Source":  src,
		"Rule":    rule,
	})
}

// RulesUpdate applies the rule edit.
func (a *App) RulesUpdate(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	pid := r.PathValue("pid")
	sid := r.PathValue("sid")
	rid := r.PathValue("rid")
	rule, ok := a.Store.Rule(rid)
	if !ok || rule.SourceID != sid {
		http.NotFound(w, r)
		return
	}
	rule.Target = r.PostFormValue("target")
	rule.OutgoingSecret = r.PostFormValue("outgoing_secret")
	if err := a.Store.UpdateRule(rule); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			http.NotFound(w, r)
			return
		}
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	http.Redirect(w, r, "/projects/"+pid+"/sources/"+sid, http.StatusSeeOther)
}

// RulesDelete removes a rule.
func (a *App) RulesDelete(w http.ResponseWriter, r *http.Request) {
	pid := r.PathValue("pid")
	sid := r.PathValue("sid")
	rid := r.PathValue("rid")
	rule, ok := a.Store.Rule(rid)
	if !ok || rule.SourceID != sid {
		http.NotFound(w, r)
		return
	}
	if err := a.Store.DeleteRule(rid); err != nil && !errors.Is(err, store.ErrNotFound) {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	http.Redirect(w, r, "/projects/"+pid+"/sources/"+sid, http.StatusSeeOther)
}
