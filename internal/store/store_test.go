package store

import (
	"errors"
	"sync"
	"testing"
	"time"
)

// helper that creates a project + source pair in one go.
func mustSeed(t *testing.T, s *Store, projectName, sourceName string) (Project, Source) {
	t.Helper()
	p, err := s.AddProject(projectName)
	if err != nil {
		t.Fatalf("add project: %v", err)
	}
	src, err := s.AddSource(Source{ProjectID: p.ID, Name: sourceName})
	if err != nil {
		t.Fatalf("add source: %v", err)
	}
	return p, src
}

func TestOpenSeedsDefaultProject(t *testing.T) {
	dir := t.TempDir()
	s, err := Open(dir, 0, 0)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	ps := s.Projects()
	if len(ps) != 1 {
		t.Fatalf("expected default project, got %d", len(ps))
	}
	if ps[0].Name != "Default" {
		t.Fatalf("expected name 'Default', got %q", ps[0].Name)
	}
}

func TestProjectCRUD(t *testing.T) {
	dir := t.TempDir()
	s, err := Open(dir, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	p, err := s.AddProject("My Project")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.RenameProject(p.ID, "Renamed"); err != nil {
		t.Fatal(err)
	}
	got, ok := s.Project(p.ID)
	if !ok || got.Name != "Renamed" {
		t.Fatalf("rename not reflected: %+v", got)
	}
	if err := s.DeleteProject(p.ID); err != nil {
		t.Fatal(err)
	}
	if _, ok := s.Project(p.ID); ok {
		t.Fatal("project should be gone")
	}
}

func TestSourceTokenIsRandomAndLookup(t *testing.T) {
	dir := t.TempDir()
	s, err := Open(dir, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	_, src := mustSeed(t, s, "P", "payments")

	if src.Token == "" {
		t.Fatal("expected token to be auto-generated")
	}
	if len(src.Token) < 16 {
		t.Fatalf("token too short: %q", src.Token)
	}

	got, ok := s.SourceByToken(src.Token)
	if !ok || got.ID != src.ID {
		t.Fatalf("SourceByToken round-trip failed: %+v", got)
	}

	if _, ok := s.SourceByToken("not-real"); ok {
		t.Fatal("unknown token should not resolve")
	}
}

func TestSourceNameUniqueWithinProject(t *testing.T) {
	dir := t.TempDir()
	s, err := Open(dir, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	p, err := s.AddProject("P")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.AddSource(Source{ProjectID: p.ID, Name: "payments"}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.AddSource(Source{ProjectID: p.ID, Name: "payments"}); !errors.Is(err, ErrConflict) {
		t.Fatalf("expected conflict, got %v", err)
	}

	// Same name allowed in a different project.
	p2, err := s.AddProject("P2")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.AddSource(Source{ProjectID: p2.ID, Name: "payments"}); err != nil {
		t.Fatalf("same name in different project should be allowed, got %v", err)
	}
}

func TestRotateSourceToken(t *testing.T) {
	dir := t.TempDir()
	s, err := Open(dir, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	_, src := mustSeed(t, s, "P", "payments")
	old := src.Token

	updated, err := s.RotateSourceToken(src.ID)
	if err != nil {
		t.Fatal(err)
	}
	if updated.Token == old {
		t.Fatal("token was not rotated")
	}
	if _, ok := s.SourceByToken(old); ok {
		t.Fatal("old token should no longer resolve")
	}
	if _, ok := s.SourceByToken(updated.Token); !ok {
		t.Fatal("new token should resolve")
	}
}

func TestDeleteProjectCascadesSourcesAndRules(t *testing.T) {
	dir := t.TempDir()
	s, err := Open(dir, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	p, src := mustSeed(t, s, "P", "payments")
	if _, err := s.AddRule(Rule{SourceID: src.ID, Target: "https://a.example"}); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteProject(p.ID); err != nil {
		t.Fatal(err)
	}
	if len(s.Sources(p.ID)) != 0 {
		t.Fatal("sources should be cascaded")
	}
	if len(s.RulesForSource(src.ID)) != 0 {
		t.Fatal("rules should be cascaded")
	}
}

func TestDeleteSourceCascadesRules(t *testing.T) {
	dir := t.TempDir()
	s, err := Open(dir, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	_, src := mustSeed(t, s, "payments", "orders")
	if _, err := s.AddRule(Rule{SourceID: src.ID, Target: "https://a.example"}); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteSource(src.ID); err != nil {
		t.Fatal(err)
	}
	if len(s.RulesForSource(src.ID)) != 0 {
		t.Fatal("rules should be removed when source is deleted")
	}
}

func TestRulesCRUD(t *testing.T) {
	dir := t.TempDir()
	s, err := Open(dir, 0, 0)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	_, src := mustSeed(t, s, "P", "alerts")

	r, err := s.AddRule(Rule{SourceID: src.ID, Target: "https://a.example"})
	if err != nil {
		t.Fatalf("add: %v", err)
	}
	if r.ID == "" {
		t.Fatal("expected ID assignment")
	}

	got, ok := s.Rule(r.ID)
	if !ok || got.Target != "https://a.example" {
		t.Fatalf("rule not found after add: %+v", got)
	}

	r.Target = "https://b.example"
	if err := s.UpdateRule(r); err != nil {
		t.Fatalf("update: %v", err)
	}
	got, _ = s.Rule(r.ID)
	if got.Target != "https://b.example" {
		t.Fatalf("update not reflected: %+v", got)
	}

	// Reload from disk to verify persistence.
	s2, err := Open(dir, 0, 0)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	got2, ok := s2.Rule(r.ID)
	if !ok || got2.Target != "https://b.example" {
		t.Fatalf("rule did not persist: %+v", got2)
	}

	if err := s2.DeleteRule(r.ID); err != nil {
		t.Fatalf("delete: %v", err)
	}
	if _, ok := s2.Rule(r.ID); ok {
		t.Fatal("rule should be gone")
	}
}

func TestStatsConcurrentIncrementsThenFlush(t *testing.T) {
	dir := t.TempDir()
	s, err := Open(dir, 0, 0)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	p, src := mustSeed(t, s, "P", "svc")

	const goroutines = 32
	const each = 200
	var wg sync.WaitGroup
	for i := 0; i < goroutines; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < each; j++ {
				s.RecordReceive(src.ID)
				s.RecordDelivery(src.ID, "rule-a", "https://a.example", j%2 == 0, 200)
			}
		}()
	}
	wg.Wait()

	if err := s.Flush(); err != nil {
		t.Fatalf("flush: %v", err)
	}

	s2, err := Open(dir, 0, 0)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	snap := s2.ProjectSourcesSnapshot(p.ID)
	if len(snap) != 1 {
		t.Fatalf("expected 1 source, got %d", len(snap))
	}
	want := uint64(goroutines * each)
	if snap[0].Received != want {
		t.Fatalf("received: got %d want %d", snap[0].Received, want)
	}
	// Source had no rules so the orphan-stat path renders the deleted rule.
	if len(snap[0].Targets) != 1 {
		t.Fatalf("expected 1 target summary, got %d", len(snap[0].Targets))
	}
	tot := snap[0].Targets[0].Success + snap[0].Targets[0].Failed
	if tot != want {
		t.Fatalf("delivery total: got %d want %d", tot, want)
	}
}

func TestRingBuffer(t *testing.T) {
	dir := t.TempDir()
	s, err := Open(dir, 3, 0)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	_, src := mustSeed(t, s, "P", "svc")
	for i := 0; i < 5; i++ {
		s.PushBuffer(src.ID, BufferEntry{ReceivedAt: time.Unix(int64(i), 0)})
	}
	got := s.Buffer(src.ID)
	if len(got) != 3 {
		t.Fatalf("buffer len: got %d want 3", len(got))
	}
	// Should contain the last 3 (indexes 2,3,4) in chronological order.
	for i, want := range []int64{2, 3, 4} {
		if got[i].ReceivedAt.Unix() != want {
			t.Fatalf("idx %d: got %d want %d", i, got[i].ReceivedAt.Unix(), want)
		}
	}
}
