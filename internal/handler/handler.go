// Package handler hosts every HTTP handler. Templates are parsed once at
// construction time; the *App is the dependency-injection root passed into
// each handler factory.
//
// Templating model
//   - base.html defines the layout via {{define "base"}} and exposes
//     {{block "content" .}}{{end}} (and {{block "title" .}}...{{end}}).
//   - Each page file overrides those blocks via {{define "content"}}...{{end}}.
//   - Partial files use distinct {{define "name"}} blocks and never override
//     "content", so they can all live in a single shared template set.
//
// Because two pages would both register {{define "content"}} in one set and
// clobber each other, we build a shared set (base + partials + funcs) once
// and clone it per page, parsing the page's overrides into the clone.
package handler

import (
	"embed"
	"fmt"
	"html/template"
	"io/fs"
	"net/http"
	"path"
	"strings"
	"sync"
	"time"

	"hookcast/internal/auth"
	"hookcast/internal/config"
	"hookcast/internal/store"
)

// pageFiles are templates that override the "content" block. Order doesn't matter.
var pageFiles = []string{
	"login.html",
	"graph.html",
	"projects.html",
	"project_sources.html",
	"source.html",
	"edit_source.html",
	"edit_rule.html",
	"buffer.html",
	"settings.html",
}

// partialFiles are reusable {{define ...}} blocks safe to share across pages.
var partialFiles = []string{
	"sources_table.html",
	"buffer_table.html",
	"sidebar_projects.html",
	"source_test_result.html",
}

// App holds shared dependencies for handlers and the parsed template set.
type App struct {
	Store    *store.Store
	Auth     *auth.Manager
	Config   *config.Config
	pages    map[string]*template.Template
	shared   *template.Template
	StaticFS fs.FS

	// PublicBaseURL is the optional base used when rendering example endpoint
	// URLs. Empty means "use the current request's host".
	PublicBaseURL string

	// Display-only startup values shown on the Settings page.
	Addr       string
	DataDir    string
	BufferSize int

	// ReplayInterval is the minimum time between replays of the same rule.
	// Zero means no rate limit. Update via SetReplayInterval for thread safety.
	ReplayInterval time.Duration
	replayMu       sync.Mutex
	replayLastAt   map[string]time.Time // keyed by rule ID
}

// SetReplayInterval updates the replay rate-limit interval at runtime.
func (a *App) SetReplayInterval(d time.Duration) {
	a.replayMu.Lock()
	a.ReplayInterval = d
	a.replayMu.Unlock()
}

// New parses the embedded template files into a base set and per-page clones.
func New(s *store.Store, am *auth.Manager, cfg *config.Config, templatesFS embed.FS, staticFS fs.FS) (*App, error) {
	read := func(name string) (string, error) {
		b, err := templatesFS.ReadFile(path.Join("templates", name))
		if err != nil {
			return "", fmt.Errorf("read %s: %w", name, err)
		}
		return string(b), nil
	}

	baseSrc, err := read("base.html")
	if err != nil {
		return nil, err
	}

	shared, err := template.New("shared").Funcs(funcs).Parse(baseSrc)
	if err != nil {
		return nil, fmt.Errorf("parse base.html: %w", err)
	}
	for _, name := range partialFiles {
		src, err := read(name)
		if err != nil {
			return nil, err
		}
		if _, err := shared.New(name).Parse(src); err != nil {
			return nil, fmt.Errorf("parse %s: %w", name, err)
		}
	}

	pages := map[string]*template.Template{}
	for _, name := range pageFiles {
		src, err := read(name)
		if err != nil {
			return nil, err
		}
		clone, err := shared.Clone()
		if err != nil {
			return nil, fmt.Errorf("clone for %s: %w", name, err)
		}
		if _, err := clone.New(name).Parse(src); err != nil {
			return nil, fmt.Errorf("parse %s: %w", name, err)
		}
		pages[name] = clone
	}

	return &App{
		Store:        s,
		Auth:         am,
		Config:       cfg,
		pages:        pages,
		shared:       shared,
		StaticFS:     staticFS,
		replayLastAt: map[string]time.Time{},
	}, nil
}

// render evaluates a page by executing the shared "base" definition with the
// page's overrides merged in. login.html is special-cased to a standalone
// layout because the user isn't authenticated yet — no sidebar.
func (a *App) render(w http.ResponseWriter, r *http.Request, page string, data map[string]any) {
	t, ok := a.pages[page]
	if !ok {
		http.Error(w, "unknown page: "+page, http.StatusInternalServerError)
		return
	}
	if data == nil {
		data = map[string]any{}
	}
	data["Path"] = r.URL.Path
	data["NavKey"] = navKey(r.URL.Path)
	// Sidebar always shows the project switcher; pre-populate every render.
	if _, ok := data["Projects"]; !ok {
		data["Projects"] = a.Store.Projects()
	}

	root := "base"
	if page == "login.html" {
		root = "login_page"
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := t.ExecuteTemplate(w, root, data); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
	}
}

// renderPartial evaluates a partial template (no base layout).
func (a *App) renderPartial(w http.ResponseWriter, name string, data any) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := a.shared.ExecuteTemplate(w, name, data); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
	}
}

// navKey maps a request path to a sidebar nav identifier.
func navKey(p string) string {
	switch {
	case p == "/graph" || strings.HasPrefix(p, "/graph/"):
		return "graph"
	case p == "/settings" || strings.HasPrefix(p, "/settings/"):
		return "settings"
	case p == "/projects" || p == "/projects/":
		return "projects"
	case strings.HasPrefix(p, "/projects/"):
		return "sources" // any nested project URL highlights "Sources" sub-item
	default:
		return ""
	}
}

// publicBaseURL returns the URL prefix used to display ingestion endpoints to
// the user. Falls back to the current request's host when no env override is
// set, so URLs always make sense in dev and behind a reverse proxy.
func (a *App) publicBaseURL(r *http.Request) string {
	if a.PublicBaseURL != "" {
		return strings.TrimRight(a.PublicBaseURL, "/")
	}
	scheme := "http"
	if r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https") {
		scheme = "https"
	}
	host := r.Host
	if h := r.Header.Get("X-Forwarded-Host"); h != "" {
		host = h
	}
	return scheme + "://" + host
}
