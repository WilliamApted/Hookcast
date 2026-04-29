package handler

import (
	"encoding/json"
	"net/http"
	"strings"
)

type graphNode struct {
	ID       string `json:"id"`
	Kind     string `json:"kind"` // "source" | "target"
	Name     string `json:"name"`
	Project  string `json:"project,omitempty"`
	PID      string `json:"pid,omitempty"`
	SID      string `json:"sid,omitempty"`
	Received uint64 `json:"received"`
	HasFails bool   `json:"hasFails"`
}

type graphEdge struct {
	From    string `json:"from"`
	To      string `json:"to"`
	Success uint64 `json:"success"`
	Failed  uint64 `json:"failed"`
}

type graphPayload struct {
	Nodes []graphNode `json:"nodes"`
	Edges []graphEdge `json:"edges"`
}

// GraphView renders the live flow-graph homepage.
func (a *App) GraphView(w http.ResponseWriter, r *http.Request) {
	a.render(w, r, "graph.html", nil)
}

// GraphData returns the current graph topology and stats as JSON.
// Polled by the frontend every few seconds.
func (a *App) GraphData(w http.ResponseWriter, r *http.Request) {
	projects := a.Store.Projects()

	var nodes []graphNode
	var edges []graphEdge
	seenTargets := map[string]bool{} // target URL → already added as node

	for _, p := range projects {
		for _, s := range a.Store.ProjectSourcesSnapshot(p.ID) {
			hasFails := len(a.Store.FailedForSource(s.Source.ID)) > 0
			nodes = append(nodes, graphNode{
				ID:       s.Source.ID,
				Kind:     "source",
				Name:     s.Source.Name,
				Project:  p.Name,
				PID:      p.ID,
				SID:      s.Source.ID,
				Received: s.Received,
				HasFails: hasFails,
			})

			for _, t := range s.Targets {
				if strings.HasSuffix(t.URL, " (deleted rule)") {
					continue
				}
				tgtID := "tgt:" + t.URL
				if !seenTargets[tgtID] {
					seenTargets[tgtID] = true
					nodes = append(nodes, graphNode{
						ID:   tgtID,
						Kind: "target",
						Name: t.URL,
					})
				}
				edges = append(edges, graphEdge{
					From:    s.Source.ID,
					To:      tgtID,
					Success: t.Success,
					Failed:  t.Failed,
				})
			}
		}
	}

	payload := graphPayload{
		Nodes: nodes,
		Edges: edges,
	}
	if payload.Nodes == nil {
		payload.Nodes = []graphNode{}
	}
	if payload.Edges == nil {
		payload.Edges = []graphEdge{}
	}

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(payload)
}
