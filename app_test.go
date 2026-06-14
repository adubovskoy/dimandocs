package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestRenderMarkdownGeneratesHeadingIDs(t *testing.T) {
	html := renderMarkdown("# Title\n\n## Deployment Steps\n\nText.\n")
	if !strings.Contains(html, `id="deployment-steps"`) {
		t.Errorf("expected auto heading id, got:\n%s", html)
	}
}

func TestHandleGraphReturnsJSON(t *testing.T) {
	a := &App{
		Config: Config{Graph: GraphConfig{SimilarityThreshold: 0.42}},
		Graph: &Graph{
			Nodes: []GraphNode{{ID: "a.md", Title: "A", RelPath: "a.md", Group: "G", Degree: 1}},
			Edges: []GraphEdge{{Source: "a.md", Target: "b.md", Type: "link", Weight: 1.0}},
		},
	}
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/graph", nil)
	a.handleGraph(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	var resp struct {
		Nodes []GraphNode `json:"nodes"`
		Edges []GraphEdge `json:"edges"`
		Meta  struct {
			SimilarityEnabled   bool    `json:"similarityEnabled"`
			SimilarityThreshold float64 `json:"similarityThreshold"`
		} `json:"meta"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v body=%s", err, rec.Body.String())
	}
	if len(resp.Nodes) != 1 || len(resp.Edges) != 1 {
		t.Errorf("nodes=%d edges=%d, want 1/1", len(resp.Nodes), len(resp.Edges))
	}
	if resp.Meta.SimilarityEnabled {
		t.Errorf("similarityEnabled = true, want false (no embedding manager)")
	}
	if resp.Meta.SimilarityThreshold != 0.42 {
		t.Errorf("similarityThreshold = %v, want 0.42", resp.Meta.SimilarityThreshold)
	}
}

func TestHandleGraphNilGraph(t *testing.T) {
	a := &App{}
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/graph", nil)
	a.handleGraph(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	var resp struct {
		Nodes []GraphNode `json:"nodes"`
		Edges []GraphEdge `json:"edges"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if resp.Nodes == nil || resp.Edges == nil {
		t.Errorf("nodes/edges must be non-null arrays, got nodes=%v edges=%v", resp.Nodes, resp.Edges)
	}
	if len(resp.Nodes) != 0 || len(resp.Edges) != 0 {
		t.Errorf("expected empty arrays, got %d/%d", len(resp.Nodes), len(resp.Edges))
	}
}

func TestSearchResultAnchorField(t *testing.T) {
	r := SearchResultJSON{Anchor: sectionAnchor("Deployment Steps")}
	if r.Anchor != "deployment-steps" {
		t.Errorf("Anchor = %q, want deployment-steps", r.Anchor)
	}
}
