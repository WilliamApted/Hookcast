package handler

import (
	"errors"
	"net/http"
	"time"

	"hookcast/internal/forwarder"
	"hookcast/internal/store"
)

// FailureReplay re-attempts a single failed delivery.
// On success the record is auto-dismissed; on failure the attempt count and
// error are updated so the operator can see what happened.
// Rate-limited per rule via App.ReplayInterval.
func (a *App) FailureReplay(w http.ResponseWriter, r *http.Request) {
	pid := r.PathValue("pid")
	sid := r.PathValue("sid")
	fid := r.PathValue("fid")

	src, ok := a.Store.Source(sid)
	if !ok || src.ProjectID != pid {
		http.NotFound(w, r)
		return
	}
	fd, ok := a.Store.Failed(fid)
	if !ok || fd.SourceID != sid {
		http.NotFound(w, r)
		return
	}

	if !a.allowReplay(fd.RuleID) {
		http.Redirect(w, r,
			"/projects/"+pid+"/sources/"+sid+"?replay_error=rate_limited",
			http.StatusSeeOther)
		return
	}

	result := forwarder.Replay(a.Store, fd)
	succeeded := result.Error == "" && result.Status >= 200 && result.Status < 400

	if succeeded {
		_ = a.Store.DeleteFailed(fid)
	} else {
		fd.Attempts++
		fd.FailedAt = time.Now().UTC()
		if result.Error != "" {
			fd.Error = result.Error
		} else if result.Status != 0 {
			fd.Error = http.StatusText(result.Status)
		}
		fd.StatusCode = result.Status
		if err := a.Store.UpdateFailed(fd); err != nil && !errors.Is(err, store.ErrNotFound) {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
	}

	http.Redirect(w, r, "/projects/"+pid+"/sources/"+sid, http.StatusSeeOther)
}

// FailureReplayAll re-attempts every failed delivery for a source in sequence.
// The per-rule rate limit is not applied because this is an intentional bulk
// operation initiated by the operator.
func (a *App) FailureReplayAll(w http.ResponseWriter, r *http.Request) {
	pid := r.PathValue("pid")
	sid := r.PathValue("sid")

	src, ok := a.Store.Source(sid)
	if !ok || src.ProjectID != pid {
		http.NotFound(w, r)
		return
	}

	failures := a.Store.FailedForSource(sid)
	for _, fd := range failures {
		result := forwarder.Replay(a.Store, fd)
		succeeded := result.Error == "" && result.Status >= 200 && result.Status < 400
		if succeeded {
			_ = a.Store.DeleteFailed(fd.ID)
		} else {
			fd.Attempts++
			fd.FailedAt = time.Now().UTC()
			if result.Error != "" {
				fd.Error = result.Error
			} else if result.Status != 0 {
				fd.Error = http.StatusText(result.Status)
			}
			fd.StatusCode = result.Status
			_ = a.Store.UpdateFailed(fd)
		}
	}

	http.Redirect(w, r, "/projects/"+pid+"/sources/"+sid, http.StatusSeeOther)
}

// FailureDismiss removes a single failed delivery record without replaying it.
func (a *App) FailureDismiss(w http.ResponseWriter, r *http.Request) {
	pid := r.PathValue("pid")
	sid := r.PathValue("sid")
	fid := r.PathValue("fid")

	src, ok := a.Store.Source(sid)
	if !ok || src.ProjectID != pid {
		http.NotFound(w, r)
		return
	}
	_ = a.Store.DeleteFailed(fid)
	http.Redirect(w, r, "/projects/"+pid+"/sources/"+sid, http.StatusSeeOther)
}

// FailureDismissAll clears every failed delivery for a source.
func (a *App) FailureDismissAll(w http.ResponseWriter, r *http.Request) {
	pid := r.PathValue("pid")
	sid := r.PathValue("sid")

	src, ok := a.Store.Source(sid)
	if !ok || src.ProjectID != pid {
		http.NotFound(w, r)
		return
	}
	a.Store.ClearFailedForSource(sid)
	http.Redirect(w, r, "/projects/"+pid+"/sources/"+sid, http.StatusSeeOther)
}

// allowReplay returns true if a replay for the given rule ID is permitted
// under the current rate limit. Thread-safe.
func (a *App) allowReplay(ruleID string) bool {
	if a.ReplayInterval <= 0 {
		return true
	}
	a.replayMu.Lock()
	defer a.replayMu.Unlock()
	if last, ok := a.replayLastAt[ruleID]; ok && time.Since(last) < a.ReplayInterval {
		return false
	}
	a.replayLastAt[ruleID] = time.Now()
	return true
}
