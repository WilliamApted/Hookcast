// Package store is the entire persistence layer for hookcast.
//
// Files under the data directory:
//
//	projects.json   – array of Project, written synchronously on edit
//	sources.json    – array of Source (incl. URL secret + verify cfg), sync
//	rules.json      – array of Rule, written synchronously on edit
//	stats.json      – per-source/per-rule counters, snapshotted by flushLoop
//
// All in-memory state is guarded by a single RWMutex. Writes set a dirty flag
// that the flush loop watches; under steady state the flush loop is idle.
//
// The optional in-memory ring buffer (last N webhooks per source) is NOT
// persisted by design – its contents are lost on restart.
package store

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// ErrNotFound is returned by lookups that don't match anything.
var ErrNotFound = errors.New("store: not found")

// ErrConflict is returned when a unique constraint would be violated
// (e.g. duplicate source name within a project).
var ErrConflict = errors.New("store: conflict")

// Store owns all in-memory app state and is safe for concurrent use.
type Store struct {
	projectsPath string
	sourcesPath  string
	rulesPath    string
	statsPath    string
	failedPath   string
	bufSize      int
	failedMaxB   int64 // max size of failed.json in bytes; 0 = no limit

	mu       sync.RWMutex
	projects []Project
	sources  []Source
	rules    []Rule
	stats    map[string]*SourceStats  // keyed by source ID
	buffer   map[string][]BufferEntry // keyed by source ID
	bufHead  map[string]int
	failed   []FailedDelivery

	dirty atomic.Bool
}

// Open loads (or initialises) every JSON file in dataDir. Auto-creates a
// "Default" project on first run so the user lands on something usable.
// failedMaxMB caps the size of failed.json; 0 means no limit.
func Open(dataDir string, bufSize int, failedMaxMB int64) (*Store, error) {
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		return nil, fmt.Errorf("create data dir: %w", err)
	}

	s := &Store{
		projectsPath: filepath.Join(dataDir, "projects.json"),
		sourcesPath:  filepath.Join(dataDir, "sources.json"),
		rulesPath:    filepath.Join(dataDir, "rules.json"),
		statsPath:    filepath.Join(dataDir, "stats.json"),
		failedPath:   filepath.Join(dataDir, "failed.json"),
		bufSize:      bufSize,
		failedMaxB:   failedMaxMB * 1024 * 1024,
		stats:        map[string]*SourceStats{},
		buffer:       map[string][]BufferEntry{},
		bufHead:      map[string]int{},
	}

	if err := s.loadJSON(s.projectsPath, &s.projects); err != nil {
		return nil, fmt.Errorf("load projects: %w", err)
	}
	if err := s.loadJSON(s.sourcesPath, &s.sources); err != nil {
		return nil, fmt.Errorf("load sources: %w", err)
	}
	if err := s.loadJSON(s.rulesPath, &s.rules); err != nil {
		return nil, fmt.Errorf("load rules: %w", err)
	}
	if err := s.loadJSON(s.statsPath, &s.stats); err != nil {
		return nil, fmt.Errorf("load stats: %w", err)
	}
	if err := s.loadJSON(s.failedPath, &s.failed); err != nil {
		return nil, fmt.Errorf("load failed deliveries: %w", err)
	}
	for _, ss := range s.stats {
		if ss.Targets == nil {
			ss.Targets = map[string]*TargetStat{}
		}
	}

	if len(s.projects) == 0 {
		p := Project{ID: newID(), Name: "Default", CreatedAt: time.Now().UTC()}
		s.projects = append(s.projects, p)
		if err := s.persist(s.projectsPath, s.projects); err != nil {
			return nil, fmt.Errorf("seed default project: %w", err)
		}
	}

	return s, nil
}

// ---------------------------------------------------------------- persistence

func (s *Store) loadJSON(path string, into any) error {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if len(data) == 0 {
		return nil
	}
	return json.Unmarshal(data, into)
}

func (s *Store) persist(path string, v any) error {
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	return atomicWrite(path, data)
}

// Flush writes the current stats snapshot to disk.
func (s *Store) Flush() error {
	s.mu.RLock()
	data, err := json.MarshalIndent(s.stats, "", "  ")
	s.mu.RUnlock()
	if err != nil {
		return err
	}
	if err := atomicWrite(s.statsPath, data); err != nil {
		return err
	}
	s.dirty.Store(false)
	return nil
}

// StartFlushLoop snapshots stats every `every` until stop is closed.
func (s *Store) StartFlushLoop(stop <-chan struct{}, every time.Duration) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-stop:
			return
		case <-t.C:
			if !s.dirty.Load() {
				continue
			}
			if err := s.Flush(); err != nil {
				fmt.Fprintf(os.Stderr, "stats flush failed: %v\n", err)
			}
		}
	}
}

// ------------------------------------------------------------------- projects

// Projects returns a copy of every project, sorted by name.
func (s *Store) Projects() []Project {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]Project, len(s.projects))
	copy(out, s.projects)
	sort.SliceStable(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// Project looks up a project by ID.
func (s *Store) Project(id string) (Project, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, p := range s.projects {
		if p.ID == id {
			return p, true
		}
	}
	return Project{}, false
}

// FirstProject returns the alphabetically-first project. Used for "/" landing.
func (s *Store) FirstProject() (Project, bool) {
	ps := s.Projects()
	if len(ps) == 0 {
		return Project{}, false
	}
	return ps[0], true
}

// AddProject creates a project. Names need not be unique but it's nicer if they are.
func (s *Store) AddProject(name string) (Project, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return Project{}, fmt.Errorf("name is required")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	p := Project{ID: newID(), Name: name, CreatedAt: time.Now().UTC()}
	s.projects = append(s.projects, p)
	if err := s.persist(s.projectsPath, s.projects); err != nil {
		s.projects = s.projects[:len(s.projects)-1]
		return Project{}, err
	}
	return p, nil
}

// RenameProject updates the display name.
func (s *Store) RenameProject(id, name string) error {
	name = strings.TrimSpace(name)
	if name == "" {
		return fmt.Errorf("name is required")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.projects {
		if s.projects[i].ID == id {
			old := s.projects[i].Name
			s.projects[i].Name = name
			if err := s.persist(s.projectsPath, s.projects); err != nil {
				s.projects[i].Name = old
				return err
			}
			return nil
		}
	}
	return ErrNotFound
}

// DeleteProject cascades: removes every source under the project (which in
// turn deletes their rules and stats).
func (s *Store) DeleteProject(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	idx := -1
	for i := range s.projects {
		if s.projects[i].ID == id {
			idx = i
			break
		}
	}
	if idx < 0 {
		return ErrNotFound
	}

	var sourceIDs []string
	for _, src := range s.sources {
		if src.ProjectID == id {
			sourceIDs = append(sourceIDs, src.ID)
		}
	}

	// Apply changes to in-memory copies first so we can roll back atomically.
	newSources := s.sources[:0:0]
	for _, src := range s.sources {
		if src.ProjectID != id {
			newSources = append(newSources, src)
		}
	}
	newRules := s.rules[:0:0]
	for _, r := range s.rules {
		keep := true
		for _, sid := range sourceIDs {
			if r.SourceID == sid {
				keep = false
				break
			}
		}
		if keep {
			newRules = append(newRules, r)
		}
	}

	oldProjects := s.projects
	oldSources := s.sources
	oldRules := s.rules
	s.projects = append(s.projects[:idx], s.projects[idx+1:]...)
	s.sources = newSources
	s.rules = newRules

	if err := s.persist(s.projectsPath, s.projects); err != nil {
		s.projects, s.sources, s.rules = oldProjects, oldSources, oldRules
		return err
	}
	if err := s.persist(s.sourcesPath, s.sources); err != nil {
		s.projects, s.sources, s.rules = oldProjects, oldSources, oldRules
		_ = s.persist(s.projectsPath, s.projects) // best-effort
		return err
	}
	if err := s.persist(s.rulesPath, s.rules); err != nil {
		s.projects, s.sources, s.rules = oldProjects, oldSources, oldRules
		_ = s.persist(s.projectsPath, s.projects)
		_ = s.persist(s.sourcesPath, s.sources)
		return err
	}

	for _, sid := range sourceIDs {
		delete(s.stats, sid)
		delete(s.buffer, sid)
		delete(s.bufHead, sid)
	}
	s.clearFailedForSources(sourceIDs)
	_ = s.persistFailed() // best-effort; structural data already persisted above
	s.dirty.Store(true)
	return nil
}

// DuplicateProject creates a full copy of a project: new project record, new
// sources (each with a freshly-generated token), and new rules pointing to the
// new source IDs. Stats and buffers are NOT copied — the duplicate starts
// clean. Returns the new project.
func (s *Store) DuplicateProject(id string) (Project, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	// Find original project.
	orig, ok := s.findProject(id)
	if !ok {
		return Project{}, ErrNotFound
	}

	// Collect original sources and rules.
	var origSources []Source
	for _, src := range s.sources {
		if src.ProjectID == id {
			origSources = append(origSources, src)
		}
	}
	origRulesBySourceID := map[string][]Rule{}
	for _, r := range s.rules {
		origRulesBySourceID[r.SourceID] = append(origRulesBySourceID[r.SourceID], r)
	}

	// Build new records (don't touch s.* yet in case we error).
	newProject := Project{
		ID:        newID(),
		Name:      "Copy of " + orig.Name,
		CreatedAt: time.Now().UTC(),
	}

	var newSources []Source
	var newRules []Rule
	for _, src := range origSources {
		newSrc := Source{
			ID:               newID(),
			ProjectID:        newProject.ID,
			Name:             src.Name,
			Token:            newToken(), // fresh token per source
			VerifySecret:     src.VerifySecret,
			VerifyHeader:     src.VerifyHeader,
			ToleranceSeconds: src.ToleranceSeconds,
			CreatedAt:        time.Now().UTC(),
		}
		newSources = append(newSources, newSrc)
		for _, r := range origRulesBySourceID[src.ID] {
			newRules = append(newRules, Rule{
				ID:             newID(),
				SourceID:       newSrc.ID,
				Target:         r.Target,
				OutgoingSecret: r.OutgoingSecret,
			})
		}
	}

	// Commit in-memory.
	s.projects = append(s.projects, newProject)
	s.sources = append(s.sources, newSources...)
	s.rules = append(s.rules, newRules...)

	// Persist: if any step fails, roll back.
	rollback := func() {
		s.projects = s.projects[:len(s.projects)-1]
		s.sources = s.sources[:len(s.sources)-len(newSources)]
		s.rules = s.rules[:len(s.rules)-len(newRules)]
	}
	if err := s.persist(s.projectsPath, s.projects); err != nil {
		rollback()
		return Project{}, err
	}
	if err := s.persist(s.sourcesPath, s.sources); err != nil {
		rollback()
		_ = s.persist(s.projectsPath, s.projects)
		return Project{}, err
	}
	if err := s.persist(s.rulesPath, s.rules); err != nil {
		rollback()
		_ = s.persist(s.projectsPath, s.projects)
		_ = s.persist(s.sourcesPath, s.sources)
		return Project{}, err
	}

	return newProject, nil
}

// -------------------------------------------------------------------- sources

// Sources returns every source under projectID, sorted by name.
func (s *Store) Sources(projectID string) []Source {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var out []Source
	for _, src := range s.sources {
		if src.ProjectID == projectID {
			out = append(out, src)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// Source looks up a source by ID.
func (s *Store) Source(id string) (Source, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, src := range s.sources {
		if src.ID == id {
			return src, true
		}
	}
	return Source{}, false
}

// SourceByToken is the hot lookup on the ingestion path.
func (s *Store) SourceByToken(token string) (Source, bool) {
	if token == "" {
		return Source{}, false
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, src := range s.sources {
		if src.Token == token {
			return src, true
		}
	}
	return Source{}, false
}

// AddSource creates a source. ID + Secret are auto-generated. Name must be
// non-empty and unique within its project.
func (s *Store) AddSource(in Source) (Source, error) {
	in.Name = strings.TrimSpace(in.Name)
	if in.Name == "" {
		return Source{}, fmt.Errorf("name is required")
	}
	if in.ProjectID == "" {
		return Source{}, fmt.Errorf("project is required")
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	if _, ok := s.findProject(in.ProjectID); !ok {
		return Source{}, ErrNotFound
	}
	for _, existing := range s.sources {
		if existing.ProjectID == in.ProjectID && existing.Name == in.Name {
			return Source{}, fmt.Errorf("%w: source named %q already exists in this project", ErrConflict, in.Name)
		}
	}

	in.ID = newID()
	in.Token = newToken()
	in.CreatedAt = time.Now().UTC()
	s.sources = append(s.sources, in)
	if err := s.persist(s.sourcesPath, s.sources); err != nil {
		s.sources = s.sources[:len(s.sources)-1]
		return Source{}, err
	}
	return in, nil
}

// UpdateSource replaces a source by ID, preserving ID/Secret/CreatedAt.
func (s *Store) UpdateSource(in Source) error {
	in.Name = strings.TrimSpace(in.Name)
	if in.ID == "" {
		return fmt.Errorf("id required")
	}
	if in.Name == "" {
		return fmt.Errorf("name is required")
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	idx := -1
	for i := range s.sources {
		if s.sources[i].ID == in.ID {
			idx = i
			break
		}
	}
	if idx < 0 {
		return ErrNotFound
	}
	// Name uniqueness within project.
	for _, existing := range s.sources {
		if existing.ID != in.ID && existing.ProjectID == s.sources[idx].ProjectID && existing.Name == in.Name {
			return fmt.Errorf("%w: source named %q already exists in this project", ErrConflict, in.Name)
		}
	}

	old := s.sources[idx]
	in.ProjectID = old.ProjectID
	in.Token = old.Token
	in.CreatedAt = old.CreatedAt
	s.sources[idx] = in
	if err := s.persist(s.sourcesPath, s.sources); err != nil {
		s.sources[idx] = old
		return err
	}
	return nil
}

// RotateSourceToken generates a new token for a source, returning the updated
// source. The old token stops working immediately.
func (s *Store) RotateSourceToken(id string) (Source, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.sources {
		if s.sources[i].ID == id {
			old := s.sources[i].Token
			s.sources[i].Token = newToken()
			if err := s.persist(s.sourcesPath, s.sources); err != nil {
				s.sources[i].Token = old
				return Source{}, err
			}
			return s.sources[i], nil
		}
	}
	return Source{}, ErrNotFound
}

// DeleteSource cascades: removes the source's rules and zeroes counters.
func (s *Store) DeleteSource(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	idx := -1
	for i := range s.sources {
		if s.sources[i].ID == id {
			idx = i
			break
		}
	}
	if idx < 0 {
		return ErrNotFound
	}

	newRules := s.rules[:0:0]
	for _, r := range s.rules {
		if r.SourceID != id {
			newRules = append(newRules, r)
		}
	}

	oldSources := s.sources
	oldRules := s.rules
	s.sources = append(s.sources[:idx], s.sources[idx+1:]...)
	s.rules = newRules

	if err := s.persist(s.sourcesPath, s.sources); err != nil {
		s.sources, s.rules = oldSources, oldRules
		return err
	}
	if err := s.persist(s.rulesPath, s.rules); err != nil {
		s.sources, s.rules = oldSources, oldRules
		_ = s.persist(s.sourcesPath, s.sources)
		return err
	}

	delete(s.stats, id)
	delete(s.buffer, id)
	delete(s.bufHead, id)
	s.clearFailedForSources([]string{id})
	_ = s.persistFailed()
	s.dirty.Store(true)
	return nil
}

// ---------------------------------------------------------------------- rules

// RulesForSource returns every rule under sourceID.
func (s *Store) RulesForSource(sourceID string) []Rule {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var out []Rule
	for _, r := range s.rules {
		if r.SourceID == sourceID {
			out = append(out, r)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Target < out[j].Target })
	return out
}

// Rule looks up a rule by ID.
func (s *Store) Rule(id string) (Rule, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, r := range s.rules {
		if r.ID == id {
			return r, true
		}
	}
	return Rule{}, false
}

// AddRule appends a new rule, persisting synchronously.
func (s *Store) AddRule(in Rule) (Rule, error) {
	if in.SourceID == "" || in.Target == "" {
		return Rule{}, fmt.Errorf("source and target are required")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.findSource(in.SourceID); !ok {
		return Rule{}, ErrNotFound
	}
	in.ID = newID()
	s.rules = append(s.rules, in)
	if err := s.persist(s.rulesPath, s.rules); err != nil {
		s.rules = s.rules[:len(s.rules)-1]
		return Rule{}, err
	}
	return in, nil
}

// UpdateRule replaces a rule by ID.
func (s *Store) UpdateRule(in Rule) error {
	if in.ID == "" {
		return fmt.Errorf("id required")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.rules {
		if s.rules[i].ID == in.ID {
			old := s.rules[i]
			in.SourceID = old.SourceID // sources don't change owners
			s.rules[i] = in
			if err := s.persist(s.rulesPath, s.rules); err != nil {
				s.rules[i] = old
				return err
			}
			return nil
		}
	}
	return ErrNotFound
}

// DeleteRule removes a rule by ID.
func (s *Store) DeleteRule(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.rules {
		if s.rules[i].ID == id {
			old := s.rules
			s.rules = append(s.rules[:i], s.rules[i+1:]...)
			if err := s.persist(s.rulesPath, s.rules); err != nil {
				s.rules = old
				return err
			}
			return nil
		}
	}
	return ErrNotFound
}

// ---------------------------------------------------------------------- stats

func (s *Store) RecordReceive(sourceID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	ss := s.stats[sourceID]
	if ss == nil {
		ss = &SourceStats{Targets: map[string]*TargetStat{}}
		s.stats[sourceID] = ss
	}
	ss.Received++
	ss.LastReceived = time.Now().UTC()
	s.dirty.Store(true)
}

func (s *Store) RecordDelivery(sourceID, ruleID, targetURL string, ok bool, status int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	ss := s.stats[sourceID]
	if ss == nil {
		ss = &SourceStats{Targets: map[string]*TargetStat{}}
		s.stats[sourceID] = ss
	}
	t := ss.Targets[ruleID]
	if t == nil {
		t = &TargetStat{URL: targetURL}
		ss.Targets[ruleID] = t
	}
	t.URL = targetURL
	if ok {
		t.Success++
	} else {
		t.Failed++
	}
	t.LastAt = time.Now().UTC()
	t.LastStatus = status
	s.dirty.Store(true)
}

// ProjectSourcesSnapshot returns render-ready summaries for every source in a
// project, including the rule list joined onto the targets map.
func (s *Store) ProjectSourcesSnapshot(projectID string) []SourceSummary {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var out []SourceSummary
	for _, src := range s.sources {
		if src.ProjectID != projectID {
			continue
		}
		out = append(out, s.summarise(src))
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Source.Name < out[j].Source.Name })
	return out
}

// SourceSnapshot returns one source's summary.
func (s *Store) SourceSnapshot(sourceID string) (SourceSummary, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, src := range s.sources {
		if src.ID == sourceID {
			return s.summarise(src), true
		}
	}
	return SourceSummary{}, false
}

// summarise must be called with s.mu (R)Locked.
func (s *Store) summarise(src Source) SourceSummary {
	summary := SourceSummary{Source: src}
	if ss, ok := s.stats[src.ID]; ok {
		summary.Received = ss.Received
		summary.LastReceived = ss.LastReceived
	}
	rulesByID := map[string]Rule{}
	for _, r := range s.rules {
		if r.SourceID == src.ID {
			rulesByID[r.ID] = r
		}
	}
	seen := map[string]struct{}{}
	for id, r := range rulesByID {
		t := &TargetStat{URL: r.Target}
		if ss, ok := s.stats[src.ID]; ok {
			if existing := ss.Targets[id]; existing != nil {
				t = existing
			}
		}
		summary.Targets = append(summary.Targets, TargetSummary{
			RuleID:     id,
			URL:        r.Target,
			Success:    t.Success,
			Failed:     t.Failed,
			LastAt:     t.LastAt,
			LastStatus: t.LastStatus,
		})
		seen[id] = struct{}{}
	}
	if ss, ok := s.stats[src.ID]; ok {
		for id, t := range ss.Targets {
			if _, ok := seen[id]; ok {
				continue
			}
			summary.Targets = append(summary.Targets, TargetSummary{
				RuleID:     id,
				URL:        t.URL + " (deleted rule)",
				Success:    t.Success,
				Failed:     t.Failed,
				LastAt:     t.LastAt,
				LastStatus: t.LastStatus,
			})
		}
	}
	sort.SliceStable(summary.Targets, func(i, j int) bool {
		return summary.Targets[i].URL < summary.Targets[j].URL
	})
	return summary
}

// ResetSource zeroes counters and the buffer for a single source.
func (s *Store) ResetSource(sourceID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.stats, sourceID)
	delete(s.buffer, sourceID)
	delete(s.bufHead, sourceID)
	s.dirty.Store(true)
}

// --------------------------------------------------------------------- buffer

func (s *Store) PushBuffer(sourceID string, entry BufferEntry) {
	if s.bufSize <= 0 {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	buf := s.buffer[sourceID]
	if len(buf) < s.bufSize {
		buf = append(buf, entry)
		s.buffer[sourceID] = buf
		return
	}
	idx := s.bufHead[sourceID]
	buf[idx] = entry
	s.bufHead[sourceID] = (idx + 1) % s.bufSize
	s.buffer[sourceID] = buf
}

func (s *Store) Buffer(sourceID string) []BufferEntry {
	s.mu.RLock()
	defer s.mu.RUnlock()
	buf := s.buffer[sourceID]
	if len(buf) == 0 {
		return nil
	}
	if len(buf) < s.bufSize {
		out := make([]BufferEntry, len(buf))
		copy(out, buf)
		return out
	}
	head := s.bufHead[sourceID]
	out := make([]BufferEntry, 0, len(buf))
	out = append(out, buf[head:]...)
	out = append(out, buf[:head]...)
	return out
}

func (s *Store) BufferEnabled() bool { return s.bufSize > 0 }

// ----------------------------------------------------------------- failures

// AddFailed appends a failed delivery and persists synchronously. If the
// resulting file would exceed the size cap, the oldest entries are dropped
// first (globally oldest-first, not per-rule).
func (s *Store) AddFailed(fd FailedDelivery) {
	if fd.ID == "" {
		fd.ID = newID()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.failed = append(s.failed, fd)
	if err := s.persistFailed(); err != nil {
		fmt.Fprintf(os.Stderr, "persist failed deliveries: %v\n", err)
	}
}

// Failed looks up a single failed delivery by ID.
func (s *Store) Failed(id string) (FailedDelivery, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, f := range s.failed {
		if f.ID == id {
			return f, true
		}
	}
	return FailedDelivery{}, false
}

// FailedForSource returns all failed deliveries for a source, oldest first.
func (s *Store) FailedForSource(sourceID string) []FailedDelivery {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var out []FailedDelivery
	for _, f := range s.failed {
		if f.SourceID == sourceID {
			out = append(out, f)
		}
	}
	return out
}

// UpdateFailed replaces a failed delivery in-place (e.g. to record a re-failed
// replay with an updated attempt count and error message).
func (s *Store) UpdateFailed(fd FailedDelivery) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.failed {
		if s.failed[i].ID == fd.ID {
			s.failed[i] = fd
			return s.persistFailed()
		}
	}
	return ErrNotFound
}

// DeleteFailed removes a single failed delivery by ID.
func (s *Store) DeleteFailed(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.failed {
		if s.failed[i].ID == id {
			s.failed = append(s.failed[:i], s.failed[i+1:]...)
			return s.persistFailed()
		}
	}
	return ErrNotFound
}

// FailedCount returns the total number of pending failed deliveries across all sources.
func (s *Store) FailedCount() int {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return len(s.failed)
}

// ClearFailedForSource removes all failed deliveries for a source.
func (s *Store) ClearFailedForSource(sourceID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := s.failed[:0:0]
	for _, f := range s.failed {
		if f.SourceID != sourceID {
			out = append(out, f)
		}
	}
	s.failed = out
	if err := s.persistFailed(); err != nil {
		fmt.Fprintf(os.Stderr, "persist failed deliveries: %v\n", err)
	}
}

// clearFailedForSources removes all failed deliveries for a set of source IDs.
// Must be called under s.mu.
func (s *Store) clearFailedForSources(sourceIDs []string) {
	set := make(map[string]struct{}, len(sourceIDs))
	for _, id := range sourceIDs {
		set[id] = struct{}{}
	}
	out := s.failed[:0:0]
	for _, f := range s.failed {
		if _, drop := set[f.SourceID]; !drop {
			out = append(out, f)
		}
	}
	s.failed = out
}

// persistFailed writes s.failed to disk, trimming oldest entries if the
// resulting JSON exceeds failedMaxB. Must be called under s.mu.
func (s *Store) persistFailed() error {
	if len(s.failed) == 0 {
		return atomicWrite(s.failedPath, []byte("[]"))
	}
	list := s.failed
	data, err := json.MarshalIndent(list, "", "  ")
	if err != nil {
		return err
	}
	if s.failedMaxB > 0 {
		for int64(len(data)) > s.failedMaxB && len(list) > 1 {
			list = list[1:] // drop oldest
			data, err = json.MarshalIndent(list, "", "  ")
			if err != nil {
				return err
			}
		}
		s.failed = list
	}
	return atomicWrite(s.failedPath, data)
}

// SetFailedMaxMB updates the maximum size of the failed deliveries file at
// runtime. Safe for concurrent use.
func (s *Store) SetFailedMaxMB(mb int64) {
	s.mu.Lock()
	s.failedMaxB = mb * 1024 * 1024
	s.mu.Unlock()
}

// ------------------------------------------------------------------ utilities

// findProject must be called under s.mu.
func (s *Store) findProject(id string) (Project, bool) {
	for _, p := range s.projects {
		if p.ID == id {
			return p, true
		}
	}
	return Project{}, false
}

// findSource must be called under s.mu.
func (s *Store) findSource(id string) (Source, bool) {
	for _, src := range s.sources {
		if src.ID == id {
			return src, true
		}
	}
	return Source{}, false
}

func newID() string {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return fmt.Sprintf("t%d", time.Now().UnixNano())
	}
	return hex.EncodeToString(b[:])
}

// newToken returns a 22-char URL-safe random string (16 bytes base64url).
// Random enough to be un-guessable; short enough to copy/paste comfortably.
func newToken() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return fmt.Sprintf("t%d", time.Now().UnixNano())
	}
	return base64.RawURLEncoding.EncodeToString(b[:])
}
