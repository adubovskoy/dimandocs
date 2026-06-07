# Knowledge Graph Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Add an in-app knowledge graph to DimanDocs that connects documents via explicit markdown links and embedding similarity, served at `/api/graph` and rendered with Cytoscape.js in a new Svelte route.

**Architecture:** A pure `BuildGraph(docs, docEmbeddings, cfg)` function (package `main`, file `graph.go`) produces a `{nodes, edges}` graph from the already-scanned `Document` slice plus mean-pooled per-document embeddings pulled from the existing sqlite-vec store. The graph is built once at server startup, cached on `App.Graph`, and served as JSON by `handleGraph`. The Svelte SPA gains a `/graph` route that fetches `/api/graph` and renders it with Cytoscape.js + `cytoscape-fcose`.

**Tech Stack:** Go (stdlib + existing `vector`/`embedding` packages, sqlite-vec via CGO), Svelte 5 + Vite + Tailwind, Cytoscape.js + cytoscape-fcose.

---

## File Structure

**Create:**
- `graph.go` — graph data types (`GraphNode`, `GraphEdge`, `Graph`), link parsing, similarity-edge building, `BuildGraph` orchestration, `cosineSimilarity`.
- `graph_test.go` — Go unit tests for all of the above (uses injected fake embeddings; no API/DB).
- `frontend/src/routes/Graph.svelte` — Cytoscape graph view route.

**Modify:**
- `models.go` — add `GraphConfig` type, add `Graph GraphConfig` to `Config`, add `Graph *Graph` to `App`.
- `config.go` — set graph defaults (enabled, threshold, max edges) before unmarshal.
- `vector/storage.go` — add `GetAllDocumentEmbeddings()` to the `Store` interface and `SQLiteStore`, plus `blobToFloat32Slice` helper.
- `vector/storage_test.go` — test the blob decoder (create file if absent).
- `embeddings.go` — add `EmbeddingManager.GetDocumentEmbeddings()` wrapper.
- `main.go` — build the graph after indexing, before `app.Start()`.
- `app.go` — add `handleGraph` and register `GET /api/graph`.
- `app_test.go` — test `handleGraph` (create file if absent).
- `frontend/src/lib/api.js` — add `getGraph()`.
- `frontend/src/App.svelte` — add `/graph` route parsing + render.
- `frontend/src/routes/Index.svelte` — add a "Graph" nav link in the header.
- `frontend/package.json` — add `cytoscape` + `cytoscape-fcose` dependencies.
- `dimandocs.json` — add a `graph` config block (example).
- `README.md` — document the graph feature.

**Conventions to follow:**
- Node ID = `Document.RelPath` (matches how `handleAPIDocument` and the frontend `/doc/{RelPath}` route already identify documents).
- Commit messages: conventional commits, imperative, no co-author (per repo git rules).
- Run Go tests from repo root: `go test .` (package `main`) and `go test ./vector/`.

---

## Task 1: GraphConfig and config defaults

**Files:**
- Modify: `models.go` (add `GraphConfig`, extend `Config` and `App`)
- Modify: `config.go:13` (`LoadConfig`, before `json.Unmarshal`)
- Test: `config_test.go` (create)

- [ ] **Step 1: Write the failing test**

Create `config_test.go`:

```go
package main

import (
	"os"
	"path/filepath"
	"testing"
)

func writeTempConfig(t *testing.T, body string) string {
	t.Helper()
	dir := t.TempDir()
	p := filepath.Join(dir, "dimandocs.json")
	if err := os.WriteFile(p, []byte(body), 0644); err != nil {
		t.Fatalf("write config: %v", err)
	}
	return p
}

func TestGraphConfigDefaults(t *testing.T) {
	// "graph" block omitted entirely -> graph enabled with default tuning.
	cfg := writeTempConfig(t, `{"directories":[],"port":"8090","title":"t"}`)
	a := NewApp()
	if err := a.LoadConfig(cfg); err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}
	if !a.Config.Graph.Enabled {
		t.Errorf("Graph.Enabled = false, want true (default)")
	}
	if a.Config.Graph.SimilarityThreshold != 0.75 {
		t.Errorf("SimilarityThreshold = %v, want 0.75", a.Config.Graph.SimilarityThreshold)
	}
	if a.Config.Graph.MaxEdgesPerNode != 5 {
		t.Errorf("MaxEdgesPerNode = %d, want 5", a.Config.Graph.MaxEdgesPerNode)
	}
}

func TestGraphConfigExplicitOverride(t *testing.T) {
	cfg := writeTempConfig(t, `{"directories":[],"port":"8090","title":"t","graph":{"enabled":false,"similarity_threshold":0.9}}`)
	a := NewApp()
	if err := a.LoadConfig(cfg); err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}
	if a.Config.Graph.Enabled {
		t.Errorf("Graph.Enabled = true, want false (explicit override)")
	}
	if a.Config.Graph.SimilarityThreshold != 0.9 {
		t.Errorf("SimilarityThreshold = %v, want 0.9", a.Config.Graph.SimilarityThreshold)
	}
	// MaxEdgesPerNode omitted in JSON -> keeps pre-set default.
	if a.Config.Graph.MaxEdgesPerNode != 5 {
		t.Errorf("MaxEdgesPerNode = %d, want 5 (default kept)", a.Config.Graph.MaxEdgesPerNode)
	}
}
```

- [ ] **Step 2: Run test to verify it fails**

Run: `go test -run TestGraphConfig . -v`
Expected: compile failure — `a.Config.Graph` undefined (field does not exist yet).

- [ ] **Step 3: Add types and field in `models.go`**

Add this type near the other config structs (after `MCPConfig`):

```go
// GraphConfig represents knowledge graph configuration
type GraphConfig struct {
	Enabled             bool    `json:"enabled"`
	SimilarityThreshold float64 `json:"similarity_threshold"`
	MaxEdgesPerNode     int     `json:"max_edges_per_node"`
}
```

In the `Config` struct, add the `Graph` field after `MCP`:

```go
	MCP            MCPConfig         `json:"mcp,omitempty"`
	Graph          GraphConfig       `json:"graph,omitempty"`
```

In the `App` struct, add the cached graph field after `EmbeddingManager`:

```go
	EmbeddingManager *EmbeddingManager // Optional, for vector search
	Graph            *Graph            // Cached knowledge graph (built at startup)
```

- [ ] **Step 4: Set defaults before unmarshal in `config.go`**

In `LoadConfig`, immediately BEFORE the `if err := json.Unmarshal(data, &a.Config); err != nil {` line (currently `config.go:23`), insert:

```go
	// Graph defaults (applied before unmarshal so omitted keys keep these values;
	// keys present in JSON override field-by-field).
	a.Config.Graph = GraphConfig{
		Enabled:             true,
		SimilarityThreshold: 0.75,
		MaxEdgesPerNode:     5,
	}

```

- [ ] **Step 5: Run test to verify it passes**

Run: `go test -run TestGraphConfig . -v`
Expected: PASS (both tests). Note: package `main` must still compile — the `Graph` type used in `App` does not exist yet, so this step will FAIL to compile until Task 2 adds it.

To unblock compilation in this task only, also create a minimal `graph.go` stub now:

```go
package main

// Graph is the knowledge graph of documents and their relationships.
type Graph struct {
	Nodes []GraphNode `json:"nodes"`
	Edges []GraphEdge `json:"edges"`
}

// GraphNode is one document in the graph.
type GraphNode struct {
	ID      string `json:"id"`
	Title   string `json:"title"`
	RelPath string `json:"relPath"`
	Group   string `json:"group"`
	Degree  int    `json:"degree"`
}

// GraphEdge connects two documents.
type GraphEdge struct {
	Source string  `json:"source"`
	Target string  `json:"target"`
	Type   string  `json:"type"`   // "link" | "similar"
	Weight float64 `json:"weight"` // link=1.0; similar=cosine similarity
}
```

Re-run: `go test -run TestGraphConfig . -v`
Expected: PASS.

- [ ] **Step 6: Commit**

```bash
git add models.go config.go config_test.go graph.go
git commit -m "feat(graph): add graph config with defaults"
```

---

## Task 2: Cosine similarity

**Files:**
- Modify: `graph.go` (add `cosineSimilarity`)
- Modify: `graph_test.go` (create)

- [ ] **Step 1: Write the failing test**

Create `graph_test.go`:

```go
package main

import (
	"math"
	"testing"
)

func almostEqual(a, b float64) bool { return math.Abs(a-b) < 1e-6 }

func TestCosineSimilarity(t *testing.T) {
	if got := cosineSimilarity([]float32{1, 0}, []float32{1, 0}); !almostEqual(got, 1.0) {
		t.Errorf("identical vectors: got %v want 1.0", got)
	}
	if got := cosineSimilarity([]float32{1, 0}, []float32{0, 1}); !almostEqual(got, 0.0) {
		t.Errorf("orthogonal vectors: got %v want 0.0", got)
	}
	if got := cosineSimilarity([]float32{1, 0}, nil); got != 0 {
		t.Errorf("mismatched length: got %v want 0", got)
	}
	if got := cosineSimilarity([]float32{0, 0}, []float32{1, 1}); got != 0 {
		t.Errorf("zero vector: got %v want 0", got)
	}
}
```

- [ ] **Step 2: Run test to verify it fails**

Run: `go test -run TestCosineSimilarity . -v`
Expected: compile failure — `cosineSimilarity` undefined.

- [ ] **Step 3: Implement in `graph.go`**

Add the `math` import and the function:

```go
import "math"

// cosineSimilarity returns the cosine similarity of two equal-length vectors,
// or 0 when lengths differ, are empty, or either vector has zero magnitude.
func cosineSimilarity(a, b []float32) float64 {
	if len(a) == 0 || len(a) != len(b) {
		return 0
	}
	var dot, na, nb float64
	for i := range a {
		dot += float64(a[i]) * float64(b[i])
		na += float64(a[i]) * float64(a[i])
		nb += float64(b[i]) * float64(b[i])
	}
	if na == 0 || nb == 0 {
		return 0
	}
	return dot / (math.Sqrt(na) * math.Sqrt(nb))
}
```

- [ ] **Step 4: Run test to verify it passes**

Run: `go test -run TestCosineSimilarity . -v`
Expected: PASS.

- [ ] **Step 5: Commit**

```bash
git add graph.go graph_test.go
git commit -m "feat(graph): add cosine similarity"
```

---

## Task 3: Link parsing

**Files:**
- Modify: `graph.go` (add `buildLookups`, `parseLinksForDoc`, regex vars)
- Modify: `graph_test.go`

- [ ] **Step 1: Write the failing test**

Append to `graph_test.go`:

```go
func docsFixture() []Document {
	return []Document{
		{Title: "Alpha", RelPath: "guide/intro.md", SourceName: "Guide", Content: ""},
		{Title: "Beta", RelPath: "guide/setup.md", SourceName: "Guide", Content: ""},
		{Title: "Gamma", RelPath: "ref/api.md", SourceName: "Reference", Content: ""},
	}
}

func hasEdge(edges []GraphEdge, src, tgt, typ string) bool {
	for _, e := range edges {
		if e.Source == src && e.Target == tgt && e.Type == typ {
			return true
		}
	}
	return false
}

func TestParseLinksWikilinkByTitle(t *testing.T) {
	docs := docsFixture()
	docs[0].Content = "Intro. See [[Beta]] for setup."
	byRel, byFile, byTitle := buildLookups(docs)
	edges := parseLinksForDoc(docs[0], byRel, byFile, byTitle)
	if !hasEdge(edges, "guide/intro.md", "guide/setup.md", "link") {
		t.Errorf("expected wikilink edge intro->setup, got %+v", edges)
	}
}

func TestParseLinksWikilinkWithAliasAndAnchor(t *testing.T) {
	docs := docsFixture()
	docs[0].Content = "See [[Beta|the setup guide]] and [[Gamma#endpoints]]."
	byRel, byFile, byTitle := buildLookups(docs)
	edges := parseLinksForDoc(docs[0], byRel, byFile, byTitle)
	if !hasEdge(edges, "guide/intro.md", "guide/setup.md", "link") {
		t.Errorf("alias wikilink not resolved: %+v", edges)
	}
	if !hasEdge(edges, "guide/intro.md", "ref/api.md", "link") {
		t.Errorf("anchor wikilink not resolved: %+v", edges)
	}
}

func TestParseLinksMarkdownRelative(t *testing.T) {
	docs := docsFixture()
	docs[0].Content = "Next: [setup](./setup.md#start)."
	byRel, byFile, byTitle := buildLookups(docs)
	edges := parseLinksForDoc(docs[0], byRel, byFile, byTitle)
	if !hasEdge(edges, "guide/intro.md", "guide/setup.md", "link") {
		t.Errorf("expected md link edge intro->setup, got %+v", edges)
	}
}

func TestParseLinksUnresolvedSkipped(t *testing.T) {
	docs := docsFixture()
	docs[0].Content = "External [site](https://example.com) and [[Nonexistent]] and [self](./intro.md)."
	byRel, byFile, byTitle := buildLookups(docs)
	edges := parseLinksForDoc(docs[0], byRel, byFile, byTitle)
	if len(edges) != 0 {
		t.Errorf("expected no edges (external/missing/self), got %+v", edges)
	}
}
```

- [ ] **Step 2: Run test to verify it fails**

Run: `go test -run TestParseLinks . -v`
Expected: compile failure — `buildLookups` / `parseLinksForDoc` undefined.

- [ ] **Step 3: Implement in `graph.go`**

Add imports `path/filepath`, `regexp`, `strings`, and:

```go
var (
	wikilinkRe = regexp.MustCompile(`\[\[([^\]]+)\]\]`)
	mdlinkRe   = regexp.MustCompile(`\[[^\]]*\]\(([^)]+)\)`)
)

// buildLookups builds resolution maps keyed for wikilink and markdown-link targets.
// All map values are a document's RelPath (the node ID).
func buildLookups(docs []Document) (byRelPath, byFilename, byTitle map[string]string) {
	byRelPath = make(map[string]string)
	byFilename = make(map[string]string)
	byTitle = make(map[string]string)
	for _, d := range docs {
		rp := filepath.ToSlash(d.RelPath)
		byRelPath[rp] = d.RelPath
		base := strings.ToLower(filepath.Base(rp))
		byFilename[base] = d.RelPath
		byFilename[strings.TrimSuffix(base, ".md")] = d.RelPath
		if t := strings.ToLower(strings.TrimSpace(d.Title)); t != "" {
			byTitle[t] = d.RelPath
		}
	}
	return
}

// parseLinksForDoc extracts directed "link" edges from a single document's content.
// Unresolved targets (external URLs, missing docs, self-links) are skipped.
func parseLinksForDoc(doc Document, byRelPath, byFilename, byTitle map[string]string) []GraphEdge {
	var edges []GraphEdge
	seen := make(map[string]bool)
	add := func(target string) {
		if target == "" || target == doc.RelPath || seen[target] {
			return
		}
		seen[target] = true
		edges = append(edges, GraphEdge{Source: doc.RelPath, Target: target, Type: "link", Weight: 1.0})
	}

	for _, m := range wikilinkRe.FindAllStringSubmatch(doc.Content, -1) {
		raw := m[1]
		if i := strings.IndexAny(raw, "|#"); i >= 0 {
			raw = raw[:i]
		}
		name := strings.ToLower(strings.TrimSpace(raw))
		if name == "" {
			continue
		}
		if rp, ok := byTitle[name]; ok {
			add(rp)
		} else if rp, ok := byFilename[name]; ok {
			add(rp)
		} else if rp, ok := byFilename[name+".md"]; ok {
			add(rp)
		}
	}

	for _, m := range mdlinkRe.FindAllStringSubmatch(doc.Content, -1) {
		target := strings.TrimSpace(m[1])
		if i := strings.IndexByte(target, '#'); i >= 0 {
			target = target[:i]
		}
		low := strings.ToLower(target)
		if target == "" || !strings.HasSuffix(low, ".md") {
			continue
		}
		if strings.HasPrefix(low, "http://") || strings.HasPrefix(low, "https://") || strings.HasPrefix(low, "mailto:") {
			continue
		}
		candidate := filepath.ToSlash(filepath.Clean(filepath.Join(filepath.Dir(doc.RelPath), target)))
		if rp, ok := byRelPath[candidate]; ok {
			add(rp)
		} else if rp, ok := byFilename[strings.ToLower(filepath.Base(candidate))]; ok {
			add(rp)
		}
	}

	return edges
}
```

- [ ] **Step 4: Run test to verify it passes**

Run: `go test -run TestParseLinks . -v`
Expected: PASS (all four tests).

- [ ] **Step 5: Commit**

```bash
git add graph.go graph_test.go
git commit -m "feat(graph): parse wikilinks and markdown links into edges"
```

---

## Task 4: Similarity edges

**Files:**
- Modify: `graph.go` (add `pairKey`, `buildSimilarityEdges`)
- Modify: `graph_test.go`

- [ ] **Step 1: Write the failing test**

Append to `graph_test.go`:

```go
func TestBuildSimilarityEdgesTopKThresholdDedup(t *testing.T) {
	docs := docsFixture()
	emb := map[string][]float32{
		"guide/intro.md": {1, 0},      // Alpha
		"guide/setup.md": {1, 0.05},   // Beta — very similar to Alpha
		"ref/api.md":     {0, 1},      // Gamma — orthogonal
	}
	edges := buildSimilarityEdges(docs, emb, 0.5, 2)

	if len(edges) != 1 {
		t.Fatalf("expected 1 deduped similar edge, got %d: %+v", len(edges), edges)
	}
	e := edges[0]
	if e.Type != "similar" {
		t.Errorf("edge type = %q, want similar", e.Type)
	}
	pair := pairKey(e.Source, e.Target)
	if pair != pairKey("guide/intro.md", "guide/setup.md") {
		t.Errorf("unexpected edge pair: %s", pair)
	}
	if e.Weight < 0.9 {
		t.Errorf("weight = %v, want ~0.99", e.Weight)
	}
}

func TestBuildSimilarityEdgesNoEmbeddings(t *testing.T) {
	docs := docsFixture()
	if edges := buildSimilarityEdges(docs, nil, 0.5, 5); edges != nil {
		t.Errorf("expected nil edges with no embeddings, got %+v", edges)
	}
}
```

- [ ] **Step 2: Run test to verify it fails**

Run: `go test -run TestBuildSimilarityEdges . -v`
Expected: compile failure — `buildSimilarityEdges` / `pairKey` undefined.

- [ ] **Step 3: Implement in `graph.go`**

Add the `sort` import and:

```go
// pairKey returns an order-independent key for an undirected pair of node IDs.
func pairKey(a, b string) string {
	if a < b {
		return a + "\x00" + b
	}
	return b + "\x00" + a
}

// buildSimilarityEdges creates undirected "similar" edges: for each document,
// the top-k other documents with cosine similarity >= threshold. Symmetric
// duplicates are removed. Returns nil when there are no embeddings.
func buildSimilarityEdges(docs []Document, emb map[string][]float32, threshold float64, k int) []GraphEdge {
	if len(emb) == 0 || k <= 0 {
		return nil
	}
	type cand struct {
		target string
		score  float64
	}
	var edges []GraphEdge
	pairSeen := make(map[string]bool)

	for _, d := range docs {
		ev, ok := emb[d.RelPath]
		if !ok {
			continue
		}
		var cands []cand
		for _, o := range docs {
			if o.RelPath == d.RelPath {
				continue
			}
			ov, ok := emb[o.RelPath]
			if !ok {
				continue
			}
			s := cosineSimilarity(ev, ov)
			if s < threshold {
				continue
			}
			cands = append(cands, cand{o.RelPath, s})
		}
		sort.Slice(cands, func(i, j int) bool {
			if cands[i].score != cands[j].score {
				return cands[i].score > cands[j].score
			}
			return cands[i].target < cands[j].target
		})
		if len(cands) > k {
			cands = cands[:k]
		}
		for _, c := range cands {
			pk := pairKey(d.RelPath, c.target)
			if pairSeen[pk] {
				continue
			}
			pairSeen[pk] = true
			edges = append(edges, GraphEdge{Source: d.RelPath, Target: c.target, Type: "similar", Weight: c.score})
		}
	}
	return edges
}
```

- [ ] **Step 4: Run test to verify it passes**

Run: `go test -run TestBuildSimilarityEdges . -v`
Expected: PASS (both tests).

- [ ] **Step 5: Commit**

```bash
git add graph.go graph_test.go
git commit -m "feat(graph): build top-k similarity edges from embeddings"
```

---

## Task 5: BuildGraph orchestration

**Files:**
- Modify: `graph.go` (add `BuildGraph`)
- Modify: `graph_test.go`

- [ ] **Step 1: Write the failing test**

Append to `graph_test.go`:

```go
func TestBuildGraphNodesAndDegree(t *testing.T) {
	docs := docsFixture()
	docs[0].Content = "See [[Beta]]." // intro -> setup link edge
	emb := map[string][]float32{
		"guide/intro.md": {1, 0},
		"guide/setup.md": {1, 0.05},
		"ref/api.md":     {0, 1},
	}
	cfg := GraphConfig{Enabled: true, SimilarityThreshold: 0.5, MaxEdgesPerNode: 2}
	g := BuildGraph(docs, emb, cfg)

	if len(g.Nodes) != 3 {
		t.Fatalf("nodes = %d, want 3", len(g.Nodes))
	}
	// intro->setup is a link; the intro/setup similar edge must be suppressed
	// (a link already connects that pair). So exactly 1 edge total.
	if len(g.Edges) != 1 {
		t.Fatalf("edges = %d, want 1 (link only; similar dup suppressed): %+v", len(g.Edges), g.Edges)
	}
	if !hasEdge(g.Edges, "guide/intro.md", "guide/setup.md", "link") {
		t.Errorf("missing link edge: %+v", g.Edges)
	}
	degree := map[string]int{}
	for _, n := range g.Nodes {
		degree[n.ID] = n.Degree
	}
	if degree["guide/intro.md"] != 1 || degree["guide/setup.md"] != 1 || degree["ref/api.md"] != 0 {
		t.Errorf("unexpected degrees: %+v", degree)
	}
}

func TestBuildGraphLinkOnlyWithoutEmbeddings(t *testing.T) {
	docs := docsFixture()
	docs[0].Content = "See [[Beta]]."
	cfg := GraphConfig{Enabled: true, SimilarityThreshold: 0.5, MaxEdgesPerNode: 5}
	g := BuildGraph(docs, nil, cfg)

	for _, e := range g.Edges {
		if e.Type != "link" {
			t.Errorf("expected only link edges without embeddings, got %q", e.Type)
		}
	}
	if !hasEdge(g.Edges, "guide/intro.md", "guide/setup.md", "link") {
		t.Errorf("missing link edge: %+v", g.Edges)
	}
}
```

- [ ] **Step 2: Run test to verify it fails**

Run: `go test -run TestBuildGraph . -v`
Expected: compile failure — `BuildGraph` undefined.

- [ ] **Step 3: Implement in `graph.go`**

```go
// BuildGraph assembles the full knowledge graph: one node per document, "link"
// edges from explicit references, and "similar" edges from embedding similarity.
// A "similar" edge is suppressed when a "link" edge already connects the same
// unordered pair. Node Degree counts incident edges.
func BuildGraph(docs []Document, docEmbeddings map[string][]float32, cfg GraphConfig) Graph {
	nodes := make([]GraphNode, 0, len(docs))
	for _, d := range docs {
		nodes = append(nodes, GraphNode{
			ID:      d.RelPath,
			Title:   d.Title,
			RelPath: d.RelPath,
			Group:   d.SourceName,
		})
	}

	byRelPath, byFilename, byTitle := buildLookups(docs)
	var edges []GraphEdge
	linkPairs := make(map[string]bool)
	for _, d := range docs {
		for _, e := range parseLinksForDoc(d, byRelPath, byFilename, byTitle) {
			edges = append(edges, e)
			linkPairs[pairKey(e.Source, e.Target)] = true
		}
	}

	for _, se := range buildSimilarityEdges(docs, docEmbeddings, cfg.SimilarityThreshold, cfg.MaxEdgesPerNode) {
		if linkPairs[pairKey(se.Source, se.Target)] {
			continue
		}
		edges = append(edges, se)
	}

	deg := make(map[string]int)
	for _, e := range edges {
		deg[e.Source]++
		deg[e.Target]++
	}
	for i := range nodes {
		nodes[i].Degree = deg[nodes[i].ID]
	}

	return Graph{Nodes: nodes, Edges: edges}
}
```

- [ ] **Step 4: Run test to verify it passes**

Run: `go test -run TestBuildGraph . -v`
Expected: PASS. Then run the whole package: `go test .` — expected: PASS.

- [ ] **Step 5: Commit**

```bash
git add graph.go graph_test.go
git commit -m "feat(graph): assemble graph with nodes, edges, and degree"
```

---

## Task 6: Document embeddings from the vector store

**Files:**
- Modify: `vector/storage.go` (add interface method, impl, `blobToFloat32Slice`)
- Test: `vector/storage_test.go` (create)
- Modify: `embeddings.go` (add `GetDocumentEmbeddings` wrapper)

- [ ] **Step 1: Write the failing test (pure decoder)**

Create `vector/storage_test.go`:

```go
package vector

import (
	"math"
	"testing"
)

func TestBlobFloat32RoundTrip(t *testing.T) {
	in := []float32{0, 1, -1, 3.14159, 2.71828, 1e-3}
	blob := float32SliceToBlob(in)
	out := blobToFloat32Slice(blob)
	if len(out) != len(in) {
		t.Fatalf("len = %d, want %d", len(out), len(in))
	}
	for i := range in {
		if math.Abs(float64(out[i]-in[i])) > 1e-9 {
			t.Errorf("index %d: got %v want %v", i, out[i], in[i])
		}
	}
}
```

- [ ] **Step 2: Run test to verify it fails**

Run: `go test -run TestBlobFloat32RoundTrip ./vector/ -v`
Expected: compile failure — `blobToFloat32Slice` undefined.

- [ ] **Step 3: Implement decoder + store method in `vector/storage.go`**

Add `blobToFloat32Slice` next to the existing `float32SliceToBlob` (bottom of file):

```go
// blobToFloat32Slice decodes a little-endian float32 byte blob (the inverse of
// float32SliceToBlob).
func blobToFloat32Slice(blob []byte) []float32 {
	n := len(blob) / 4
	out := make([]float32, n)
	for i := 0; i < n; i++ {
		bits := uint32(blob[i*4]) | uint32(blob[i*4+1])<<8 | uint32(blob[i*4+2])<<16 | uint32(blob[i*4+3])<<24
		out[i] = *(*float32)(unsafe.Pointer(&bits))
	}
	return out
}

// GetAllDocumentEmbeddings returns a mean-pooled embedding per document, keyed
// by document path. Documents with no chunks are absent from the map.
func (s *SQLiteStore) GetAllDocumentEmbeddings() (map[string][]float32, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	rows, err := s.db.Query(`
		SELECT d.path, c.embedding
		FROM chunks c
		JOIN documents d ON c.doc_id = d.id
	`)
	if err != nil {
		return nil, fmt.Errorf("failed to query embeddings: %w", err)
	}
	defer rows.Close()

	sums := make(map[string][]float64)
	counts := make(map[string]int)
	for rows.Next() {
		var path string
		var blob []byte
		if err := rows.Scan(&path, &blob); err != nil {
			return nil, fmt.Errorf("failed to scan embedding: %w", err)
		}
		vec := blobToFloat32Slice(blob)
		if len(vec) == 0 {
			continue
		}
		acc, ok := sums[path]
		if !ok {
			acc = make([]float64, len(vec))
			sums[path] = acc
		}
		if len(acc) != len(vec) {
			continue
		}
		for i, v := range vec {
			acc[i] += float64(v)
		}
		counts[path]++
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("row iteration error: %w", err)
	}

	result := make(map[string][]float32, len(sums))
	for path, acc := range sums {
		n := counts[path]
		if n == 0 {
			continue
		}
		mean := make([]float32, len(acc))
		for i, v := range acc {
			mean[i] = float32(v / float64(n))
		}
		result[path] = mean
	}
	return result, nil
}
```

Add the method to the `Store` interface (after `GetChunksByDocument`):

```go
	// GetAllDocumentEmbeddings returns a mean-pooled embedding per document path
	GetAllDocumentEmbeddings() (map[string][]float32, error)
```

- [ ] **Step 4: Run test to verify it passes**

Run: `go test -run TestBlobFloat32RoundTrip ./vector/ -v`
Expected: PASS. Then `go build ./...` — expected: success (interface satisfied).

- [ ] **Step 5: Add the EmbeddingManager wrapper in `embeddings.go`**

Add after `GetEmbedService`:

```go
// GetDocumentEmbeddings returns a mean-pooled embedding per document path,
// or nil when embeddings are disabled.
func (m *EmbeddingManager) GetDocumentEmbeddings() (map[string][]float32, error) {
	if !m.enabled {
		return nil, nil
	}
	return m.store.GetAllDocumentEmbeddings()
}
```

- [ ] **Step 6: Verify build**

Run: `go build ./...`
Expected: success.

- [ ] **Step 7: Commit**

```bash
git add vector/storage.go vector/storage_test.go embeddings.go
git commit -m "feat(graph): read mean-pooled document embeddings from store"
```

---

## Task 7: Build graph at startup and serve `/api/graph`

**Files:**
- Modify: `main.go` (build graph before `app.Start()`)
- Modify: `app.go:216` (`SetupRoutes`) and add `handleGraph`
- Test: `app_test.go` (create)

- [ ] **Step 1: Write the failing test**

Create `app_test.go`:

```go
package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestHandleGraphReturnsJSON(t *testing.T) {
	a := &App{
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
			SimilarityEnabled bool `json:"similarityEnabled"`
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
```

- [ ] **Step 2: Run test to verify it fails**

Run: `go test -run TestHandleGraph . -v`
Expected: compile failure — `a.handleGraph` undefined.

- [ ] **Step 3: Add `handleGraph` and register the route in `app.go`**

In `SetupRoutes` (currently `app.go:217-220`), add the graph route alongside the other API routes:

```go
	http.HandleFunc("/api/search", a.handleSearch)
	http.HandleFunc("/api/graph", a.handleGraph)
```

Add the handler (place it after `handleSearch`/`textSearch`, before `handleSPA`):

```go
// handleGraph returns the cached knowledge graph as JSON.
func (a *App) handleGraph(w http.ResponseWriter, r *http.Request) {
	similarityEnabled := a.EmbeddingManager != nil && a.EmbeddingManager.IsEnabled() && a.Config.Graph.Enabled

	nodes := []GraphNode{}
	edges := []GraphEdge{}
	if a.Graph != nil {
		if a.Graph.Nodes != nil {
			nodes = a.Graph.Nodes
		}
		if a.Graph.Edges != nil {
			edges = a.Graph.Edges
		}
	}

	resp := struct {
		Nodes []GraphNode `json:"nodes"`
		Edges []GraphEdge `json:"edges"`
		Meta  struct {
			SimilarityEnabled bool `json:"similarityEnabled"`
		} `json:"meta"`
	}{Nodes: nodes, Edges: edges}
	resp.Meta.SimilarityEnabled = similarityEnabled

	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(resp); err != nil {
		http.Error(w, fmt.Sprintf("Failed to encode response: %v", err), http.StatusInternalServerError)
	}
}
```

- [ ] **Step 4: Run test to verify it passes**

Run: `go test -run TestHandleGraph . -v`
Expected: PASS (both tests).

- [ ] **Step 5: Build the graph at startup in `main.go`**

In `main.go`, immediately BEFORE the final `// Normal mode - start HTTP server` block (currently `main.go:105`), insert:

```go
	// Build knowledge graph (web mode only — reached after MCP mode returns early).
	if app.Config.Graph.Enabled {
		var docEmb map[string][]float32
		if embedManager != nil && embedManager.IsEnabled() {
			var err error
			docEmb, err = embedManager.GetDocumentEmbeddings()
			if err != nil {
				log.Printf("Warning: failed to load document embeddings for graph: %v", err)
			}
		}
		g := BuildGraph(app.Documents, docEmb, app.Config.Graph)
		app.Graph = &g
		log.Printf("Knowledge graph built: %d nodes, %d edges", len(g.Nodes), len(g.Edges))
	}

```

- [ ] **Step 6: Verify build and full test suite**

Run: `go build ./... && go test ./...`
Expected: build succeeds; all tests PASS.

- [ ] **Step 7: Commit**

```bash
git add app.go app_test.go main.go
git commit -m "feat(graph): serve cached graph at /api/graph"
```

---

## Task 8: Frontend graph view

**Files:**
- Modify: `frontend/package.json` (add deps)
- Modify: `frontend/src/lib/api.js` (add `getGraph`)
- Create: `frontend/src/routes/Graph.svelte`
- Modify: `frontend/src/App.svelte` (route)
- Modify: `frontend/src/routes/Index.svelte` (nav link)

> **Note on testing:** the frontend has no JS test harness, so this task is verified by a successful production build plus a manual runtime check (Step 8). Adding a test runner is out of scope.

- [ ] **Step 1: Add dependencies to `frontend/package.json`**

Add a `dependencies` block (the file currently only has `devDependencies`). Insert after the `"type": "module",` line:

```json
  "dependencies": {
    "cytoscape": "^3.30.2",
    "cytoscape-fcose": "^2.2.0"
  },
```

- [ ] **Step 2: Install dependencies**

Run: `cd frontend && npm install`
Expected: `node_modules/cytoscape` and `node_modules/cytoscape-fcose` present; no errors.

- [ ] **Step 3: Add `getGraph` to `frontend/src/lib/api.js`**

Append before the `debounce` export:

```js
export async function getGraph() {
  const response = await fetch(`${BASE_URL}/api/graph`)
  if (!response.ok) {
    throw new Error(`Failed to fetch graph: ${response.statusText}`)
  }
  return response.json()
}
```

- [ ] **Step 4: Create `frontend/src/routes/Graph.svelte`**

```svelte
<script>
  import { onMount, onDestroy } from 'svelte'
  import cytoscape from 'cytoscape'
  import fcose from 'cytoscape-fcose'
  import { getGraph } from '../lib/api.js'

  cytoscape.use(fcose)

  let container
  let cy = null
  let loading = $state(true)
  let error = $state(null)
  let meta = $state(null)
  let nodeCount = $state(0)
  let edgeCount = $state(0)

  const palette = ['#6366f1', '#22c55e', '#f59e0b', '#ef4444', '#06b6d4', '#a855f7', '#ec4899', '#84cc16']

  onMount(async () => {
    try {
      const data = await getGraph()
      meta = data.meta
      nodeCount = data.nodes.length
      edgeCount = data.edges.length

      const groups = [...new Set(data.nodes.map((n) => n.group))]
      const colorFor = (g) => palette[Math.max(0, groups.indexOf(g)) % palette.length]

      const elements = [
        ...data.nodes.map((n) => ({
          data: {
            id: n.id,
            label: n.title || n.relPath,
            relPath: n.relPath,
            group: n.group,
            degree: n.degree,
            color: colorFor(n.group),
          },
        })),
        ...data.edges.map((e, i) => ({
          data: { id: `e${i}`, source: e.source, target: e.target, type: e.type, weight: e.weight },
        })),
      ]

      if (nodeCount === 0) {
        loading = false
        return
      }

      cy = cytoscape({
        container,
        elements,
        style: [
          {
            selector: 'node',
            style: {
              'background-color': 'data(color)',
              label: 'data(label)',
              'font-size': 8,
              color: '#64748b',
              'text-valign': 'bottom',
              'text-halign': 'center',
              width: 'mapData(degree, 0, 10, 12, 40)',
              height: 'mapData(degree, 0, 10, 12, 40)',
            },
          },
          {
            selector: 'edge[type="link"]',
            style: { 'line-color': '#94a3b8', width: 'mapData(weight, 0, 1, 1, 4)', 'curve-style': 'bezier' },
          },
          {
            selector: 'edge[type="similar"]',
            style: {
              'line-color': '#cbd5e1',
              'line-style': 'dashed',
              width: 'mapData(weight, 0.7, 1, 1, 3)',
              'curve-style': 'bezier',
            },
          },
        ],
        layout: { name: 'fcose', animate: false, randomize: true, nodeRepulsion: 6000 },
      })

      cy.on('tap', 'node', (evt) => {
        const rel = evt.target.data('relPath')
        if (rel && window.__navigate) window.__navigate(`/doc/${rel}`)
      })
    } catch (e) {
      error = e.message
    } finally {
      loading = false
    }
  })

  onDestroy(() => {
    if (cy) cy.destroy()
  })
</script>

<div class="min-h-screen flex flex-col">
  <header class="bg-slate-800 dark:bg-slate-950 text-white px-4 py-4 flex items-center gap-4">
    <a
      href="/"
      onclick={(e) => { e.preventDefault(); window.__navigate('/') }}
      class="text-xl font-bold"
    >📚 DimanDocs</a>
    <span class="text-slate-400 text-sm">Knowledge Graph · {nodeCount} nodes · {edgeCount} edges</span>
  </header>

  {#if loading}
    <div class="flex items-center justify-center flex-1 py-12">
      <div class="animate-spin rounded-full h-8 w-8 border-b-2 border-blue-500"></div>
    </div>
  {:else if error}
    <div class="m-4 bg-red-100 dark:bg-red-900/30 border border-red-400 text-red-700 dark:text-red-400 px-4 py-3 rounded-lg">
      {error}
    </div>
  {:else if nodeCount === 0}
    <div class="flex-1 flex items-center justify-center text-slate-500 dark:text-slate-400">
      No documents to graph.
    </div>
  {/if}

  <div bind:this={container} class="flex-1 bg-slate-50 dark:bg-slate-900" style="min-height: 70vh;"></div>

  {#if !loading && meta && !meta.similarityEnabled}
    <div class="px-4 py-2 text-xs text-amber-700 dark:text-amber-400 bg-amber-50 dark:bg-amber-900/20">
      Similarity edges unavailable (embeddings disabled). Showing explicit links only.
    </div>
  {/if}
</div>
```

- [ ] **Step 5: Add the `/graph` route in `frontend/src/App.svelte`**

Add the import after the existing route imports:

```js
  import Graph from './routes/Graph.svelte'
```

Extend the `route` derivation to recognize `/graph` (add the branch before the final `return`):

```js
  let route = $derived.by(() => {
    if (currentPath.startsWith('/doc/')) {
      return { type: 'document', path: currentPath.slice(5) }
    }
    if (currentPath === '/graph') {
      return { type: 'graph' }
    }
    return { type: 'index' }
  })
```

Add the render branch inside the `{#if ...}` block:

```svelte
  {#if route.type === 'index'}
    <Index />
  {:else if route.type === 'document'}
    <Document path={route.path} />
  {:else if route.type === 'graph'}
    <Graph />
  {/if}
```

- [ ] **Step 6: Add a "Graph" nav link in `frontend/src/routes/Index.svelte`**

In the header, inside the `<div class="flex items-center gap-4">` that holds the search + dark mode toggle, add a Graph link as the FIRST child (right before the `<!-- Search -->` block at `Index.svelte:94`):

```svelte
          <!-- Graph link -->
          <a
            href="/graph"
            onclick={(e) => { e.preventDefault(); window.__navigate('/graph') }}
            class="px-3 py-2 rounded-lg bg-slate-700 dark:bg-slate-800 hover:bg-slate-600 dark:hover:bg-slate-700 transition-colors text-sm"
            title="View knowledge graph"
          >Graph</a>

```

- [ ] **Step 7: Build the frontend**

Run: `cd frontend && npm run build`
Expected: Vite build succeeds; `frontend/dist/index.html` and `frontend/dist/assets/*` regenerated (these are embedded by Go's `//go:embed frontend/dist/*`).

- [ ] **Step 8: Manual runtime check**

```bash
go build -o dimandocs .
./dimandocs dimandocs.json
```
In a browser open `http://localhost:8090/graph`. Expected: header shows node/edge counts; a force-directed graph renders; clicking a node navigates to that document. Also verify `curl -s http://localhost:8090/api/graph | head -c 400` returns JSON with `nodes`, `edges`, and `meta.similarityEnabled`. Stop the server (Ctrl-C).

- [ ] **Step 9: Commit**

```bash
git add frontend/package.json frontend/package-lock.json frontend/src/lib/api.js \
        frontend/src/routes/Graph.svelte frontend/src/App.svelte frontend/src/routes/Index.svelte \
        frontend/dist
git commit -m "feat(graph): add in-app Cytoscape graph view"
```

> If `frontend/dist` is git-ignored in this repo, omit it from the `git add` above; the CI/build step regenerates it. Confirm with `git check-ignore frontend/dist` before committing.

---

## Task 9: Config example and documentation

**Files:**
- Modify: `dimandocs.json` (add `graph` block)
- Modify: `README.md` (document the feature)

- [ ] **Step 1: Add the graph block to `dimandocs.json`**

Add a `graph` block after the `mcp` block:

```json
  "mcp": {
    "enabled": true,
    "transport": "stdio"
  },
  "graph": {
    "enabled": true,
    "similarity_threshold": 0.75,
    "max_edges_per_node": 5
  }
```

- [ ] **Step 2: Document the feature in `README.md`**

Add a "Knowledge Graph" section describing: the `/graph` route and `/api/graph` endpoint; that edges come from explicit markdown/wikilinks plus embedding similarity (similarity requires `embeddings.enabled`); and the `graph` config options (`enabled`, `similarity_threshold`, `max_edges_per_node`). Match the heading style of the surrounding README sections.

- [ ] **Step 3: Verify the config still loads**

```bash
go build -o dimandocs . && ./dimandocs dimandocs.json
```
Expected: server starts, logs `Knowledge graph built: N nodes, M edges`. Stop with Ctrl-C.

- [ ] **Step 4: Final full verification**

Run: `go build ./... && go test ./...`
Expected: build succeeds; all Go tests PASS.

- [ ] **Step 5: Commit**

```bash
git add dimandocs.json README.md
git commit -m "docs(graph): document knowledge graph config and usage"
```

---

## Done

The knowledge graph is generated from explicit links + embedding similarity, cached at startup, served at `/api/graph`, and rendered in a `/graph` Svelte route with Cytoscape.js. Clicking a node opens the document. Out of scope for this plan (deferred to v2 per the spec): heading/section nodes, LLM extraction, Obsidian export, and in-browser editing.
