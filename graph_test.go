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

func TestParseLinksWikilinkByFilename(t *testing.T) {
	// "setup" matches no title but matches the basename of guide/setup.md.
	docs := docsFixture()
	docs[0].Content = "See [[setup]]."
	byRel, byFile, byTitle := buildLookups(docs)
	edges := parseLinksForDoc(docs[0], byRel, byFile, byTitle)
	if !hasEdge(edges, "guide/intro.md", "guide/setup.md", "link") {
		t.Errorf("wikilink-by-filename not resolved: %+v", edges)
	}
}

func TestParseLinksMarkdownBasenameFallback(t *testing.T) {
	// A relative path that does not resolve to an exact RelPath but whose
	// basename matches a known document falls back to the basename map.
	docs := docsFixture()
	docs[0].Content = "Ref: [api](../nowhere/api.md)."
	byRel, byFile, byTitle := buildLookups(docs)
	edges := parseLinksForDoc(docs[0], byRel, byFile, byTitle)
	if !hasEdge(edges, "guide/intro.md", "ref/api.md", "link") {
		t.Errorf("markdown basename fallback not resolved: %+v", edges)
	}
}

func TestParseLinksDedupRepeatedTarget(t *testing.T) {
	// The same target referenced twice yields a single edge.
	docs := docsFixture()
	docs[0].Content = "See [[Beta]] and again [setup](./setup.md)."
	byRel, byFile, byTitle := buildLookups(docs)
	edges := parseLinksForDoc(docs[0], byRel, byFile, byTitle)
	count := 0
	for _, e := range edges {
		if e.Target == "guide/setup.md" {
			count++
		}
	}
	if count != 1 {
		t.Errorf("expected 1 deduped edge to setup, got %d: %+v", count, edges)
	}
}

func TestBuildSimilarityEdgesTopKThresholdDedup(t *testing.T) {
	docs := docsFixture()
	emb := map[string][]float32{
		"guide/intro.md": {1, 0},    // Alpha
		"guide/setup.md": {1, 0.05}, // Beta — very similar to Alpha
		"ref/api.md":     {0, 1},    // Gamma — orthogonal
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

func TestBuildSimilarityEdgesTopKTruncation(t *testing.T) {
	docs := []Document{
		{Title: "A", RelPath: "a.md", SourceName: "S"},
		{Title: "B", RelPath: "b.md", SourceName: "S"},
		{Title: "C", RelPath: "c.md", SourceName: "S"},
	}
	// a is closest to b, then c. With k=1, a keeps only its single best (b).
	emb := map[string][]float32{
		"a.md": {1, 0},
		"b.md": {0.99, 0.01},
		"c.md": {0.9, 0.1},
	}
	edges := buildSimilarityEdges(docs, emb, 0.5, 1)
	// Each node contributes its single top neighbor; union/dedup of those.
	// a->b (a's top), b->a (b's top, deduped with a-b), c->? (c's top is a or b).
	// Assert: the strongest pair a-b exists, and a has exactly one outgoing-as-source
	// emission (its top-1), proving truncation fired (without k, a would link b AND c).
	aSetup := 0
	for _, e := range edges {
		if e.Source == "a.md" {
			aSetup++
		}
	}
	if aSetup != 1 {
		t.Errorf("expected a.md to emit exactly 1 top-1 edge as source, got %d: %+v", aSetup, edges)
	}
	if !hasEdge(edges, "a.md", "b.md", "similar") {
		t.Errorf("expected strongest pair a-b: %+v", edges)
	}
}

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

func TestEnrichSimilarEdges(t *testing.T) {
	edges := []GraphEdge{
		{Source: "a.md", Target: "b.md", Type: "similar", Weight: 0.9},
		{Source: "a.md", Target: "c.md", Type: "link", Weight: 1.0}, // must be left untouched
	}
	chunks := map[string][]ChunkVec{
		"a.md": {
			{Section: "Caching", Embedding: []float32{1, 0}},
			{Section: "Intro", Embedding: []float32{0, 1}},
		},
		"b.md": {
			{Section: "Redis", Embedding: []float32{0.99, 0.01}}, // closest to a.md "Caching"
			{Section: "Misc", Embedding: []float32{0.2, 0.98}},
		},
	}
	enrichSimilarEdges(edges, chunks, 3)

	// link edge untouched
	if edges[1].Matches != nil {
		t.Errorf("link edge should have no matches, got %+v", edges[1].Matches)
	}
	// similar edge enriched, best match = Caching <-> Redis
	if len(edges[0].Matches) == 0 {
		t.Fatalf("similar edge not enriched")
	}
	top := edges[0].Matches[0]
	if top.SourceSection != "Caching" || top.TargetSection != "Redis" {
		t.Errorf("top match = %s <-> %s, want Caching <-> Redis", top.SourceSection, top.TargetSection)
	}
	if top.Score < 0.9 {
		t.Errorf("top score = %v, want ~0.99", top.Score)
	}
	// matches are sorted descending by score
	for i := 1; i < len(edges[0].Matches); i++ {
		if edges[0].Matches[i].Score > edges[0].Matches[i-1].Score {
			t.Errorf("matches not sorted descending: %+v", edges[0].Matches)
		}
	}
}

func TestEnrichSimilarEdgesEmptySectionLabel(t *testing.T) {
	edges := []GraphEdge{{Source: "a.md", Target: "b.md", Type: "similar", Weight: 0.9}}
	chunks := map[string][]ChunkVec{
		"a.md": {{Section: "", Embedding: []float32{1, 0}}},
		"b.md": {{Section: "  ", Embedding: []float32{1, 0}}},
	}
	enrichSimilarEdges(edges, chunks, 3)
	if len(edges[0].Matches) != 1 {
		t.Fatalf("want 1 match, got %d", len(edges[0].Matches))
	}
	if edges[0].Matches[0].SourceSection != "(intro)" || edges[0].Matches[0].TargetSection != "(intro)" {
		t.Errorf("empty sections should label as (intro), got %s <-> %s",
			edges[0].Matches[0].SourceSection, edges[0].Matches[0].TargetSection)
	}
}

func TestSectionAnchor(t *testing.T) {
	cases := map[string]string{
		"Deployment Steps": "deployment-steps",
		"Overview":         "overview",
		"API & SDK":        "api-sdk",
		"":                 "",
		"   ":              "",
	}
	for in, want := range cases {
		if got := sectionAnchor(in); got != want {
			t.Errorf("sectionAnchor(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestSnippetOf(t *testing.T) {
	if got := snippetOf("  Hello world. More text here.  ", 120); got != "Hello world." {
		t.Errorf("first-sentence: got %q", got)
	}
	if got := snippetOf("", 120); got != "" {
		t.Errorf("empty: got %q", got)
	}
	long := "word " // 5 chars
	in := ""
	for i := 0; i < 50; i++ {
		in += long
	}
	got := snippetOf(in, 20)
	if len([]rune(got)) > 20 {
		t.Errorf("snippet not bounded to 20 runes: got %d (%q)", len([]rune(got)), got)
	}
}

func TestTopSectionMatchesCarriesAnchorsAndSnippets(t *testing.T) {
	src := []ChunkVec{
		{Section: "Deployment Steps", Text: "Run the deploy script. Then verify.", Embedding: []float32{1, 0}},
	}
	tgt := []ChunkVec{
		{Section: "Rollback", Text: "To roll back, revert the release.", Embedding: []float32{1, 0}},
	}
	matches := topSectionMatches(src, tgt, 3)
	if len(matches) != 1 {
		t.Fatalf("expected 1 match, got %d", len(matches))
	}
	m := matches[0]
	if m.SourceAnchor != "deployment-steps" {
		t.Errorf("SourceAnchor = %q, want deployment-steps", m.SourceAnchor)
	}
	if m.TargetAnchor != "rollback" {
		t.Errorf("TargetAnchor = %q, want rollback", m.TargetAnchor)
	}
	if m.SourceSnippet != "Run the deploy script." {
		t.Errorf("SourceSnippet = %q", m.SourceSnippet)
	}
	if m.TargetSnippet != "To roll back, revert the release." {
		t.Errorf("TargetSnippet = %q", m.TargetSnippet)
	}
}
