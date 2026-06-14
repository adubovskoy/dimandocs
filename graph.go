package main

import (
	"math"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/russross/blackfriday/v2"
)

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
	Source  string         `json:"source"`
	Target  string         `json:"target"`
	Type    string         `json:"type"`              // "link" | "similar"
	Weight  float64        `json:"weight"`            // link=1.0; similar=cosine similarity
	Matches []SectionMatch `json:"matches,omitempty"` // section-level evidence for "similar" edges
}

// SectionMatch identifies which section of the source document is most similar
// to which section of the target document, with their cosine similarity, the
// heading anchors to deep-link to, and a short snippet of the matching chunk on
// each side for highlighting.
type SectionMatch struct {
	SourceSection string  `json:"sourceSection"`
	TargetSection string  `json:"targetSection"`
	SourceAnchor  string  `json:"sourceAnchor"`
	TargetAnchor  string  `json:"targetAnchor"`
	SourceSnippet string  `json:"sourceSnippet,omitempty"`
	TargetSnippet string  `json:"targetSnippet,omitempty"`
	Score         float64 `json:"score"`
}

// ChunkVec is a single document chunk's embedding, the section it belongs to,
// and its text. Used to compute the section-level evidence behind similarity
// edges and to highlight the matching passage.
type ChunkVec struct {
	Section   string
	Text      string
	Embedding []float32
}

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

// snippetMaxChars bounds the length of chunk snippets attached to similarity
// edges, keeping the /api/graph payload small.
const snippetMaxChars = 120

// sectionAnchor returns the URL-fragment anchor for a section title, matching
// the heading id that blackfriday's AutoHeadingIDs extension generates for the
// same text. Empty/whitespace titles (e.g. pre-heading "intro" content) yield
// "" so callers link to the top of the document.
func sectionAnchor(title string) string {
	if strings.TrimSpace(title) == "" {
		return ""
	}
	return blackfriday.SanitizedAnchorName(title)
}

// snippetOf returns a short leading slice of text for highlighting: the first
// sentence when it fits within max runes, otherwise the first max runes broken
// on a word boundary. Returns "" for empty input.
func snippetOf(text string, max int) string {
	text = strings.TrimSpace(text)
	if text == "" {
		return ""
	}
	if i := strings.IndexAny(text, ".!?\n"); i > 0 && utf8.RuneCountInString(text[:i+1]) <= max {
		return strings.TrimSpace(text[:i+1])
	}
	if utf8.RuneCountInString(text) <= max {
		return text
	}
	runes := []rune(text)
	cut := string(runes[:max])
	if sp := strings.LastIndex(cut, " "); sp > max/2 {
		cut = cut[:sp]
	}
	return strings.TrimSpace(cut)
}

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

// pairKey returns an order-independent key for an undirected pair of node IDs.
func pairKey(a, b string) string {
	if a < b {
		return a + "\x00" + b
	}
	return b + "\x00" + a
}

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

// buildSimilarityEdges creates undirected "similar" edges: for each document,
// the top-k other documents with cosine similarity >= threshold. Symmetric
// duplicates are removed. Returns nil when there are no embeddings.
// Note: top-k is applied per source document before dedup, so an edge survives
// if either endpoint ranks the other in its top-k; a node may thus end up with
// more than k incident edges (union semantics, not a strict per-node cap).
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

// sectionLabel normalizes a chunk's section title for display, labeling the
// pre-heading content as "(intro)".
func sectionLabel(s string) string {
	if s = strings.TrimSpace(s); s != "" {
		return s
	}
	return "(intro)"
}

// topSectionMatches returns the top-n section pairs (by cosine similarity)
// between the source and target chunk sets, collapsed so each (source section,
// target section) pair appears once at its best-scoring chunk match. Each match
// carries the heading anchors and a short snippet of the best-matching chunk on
// each side.
func topSectionMatches(src, tgt []ChunkVec, n int) []SectionMatch {
	type key struct{ aRaw, bRaw string }
	type bestPair struct {
		score      float64
		srcSnippet string
		tgtSnippet string
	}
	best := make(map[key]bestPair)
	for _, sc := range src {
		for _, tc := range tgt {
			k := key{sc.Section, tc.Section}
			score := cosineSimilarity(sc.Embedding, tc.Embedding)
			if cur, ok := best[k]; !ok || score > cur.score {
				best[k] = bestPair{
					score:      score,
					srcSnippet: snippetOf(sc.Text, snippetMaxChars),
					tgtSnippet: snippetOf(tc.Text, snippetMaxChars),
				}
			}
		}
	}

	matches := make([]SectionMatch, 0, len(best))
	for k, bp := range best {
		matches = append(matches, SectionMatch{
			SourceSection: sectionLabel(k.aRaw),
			TargetSection: sectionLabel(k.bRaw),
			SourceAnchor:  sectionAnchor(k.aRaw),
			TargetAnchor:  sectionAnchor(k.bRaw),
			SourceSnippet: bp.srcSnippet,
			TargetSnippet: bp.tgtSnippet,
			Score:         bp.score,
		})
	}
	sort.Slice(matches, func(i, j int) bool {
		if matches[i].Score != matches[j].Score {
			return matches[i].Score > matches[j].Score
		}
		if matches[i].SourceSection != matches[j].SourceSection {
			return matches[i].SourceSection < matches[j].SourceSection
		}
		return matches[i].TargetSection < matches[j].TargetSection
	})
	if len(matches) > n {
		matches = matches[:n]
	}
	return matches
}

// enrichSimilarEdges attaches section-level evidence to each "similar" edge:
// the top-n section pairs explaining why the two documents are connected. Edges
// without chunk data on both ends, and non-"similar" edges, are left untouched.
func enrichSimilarEdges(edges []GraphEdge, chunks map[string][]ChunkVec, n int) {
	if len(chunks) == 0 || n <= 0 {
		return
	}
	for i := range edges {
		if edges[i].Type != "similar" {
			continue
		}
		src, tgt := chunks[edges[i].Source], chunks[edges[i].Target]
		if len(src) == 0 || len(tgt) == 0 {
			continue
		}
		edges[i].Matches = topSectionMatches(src, tgt, n)
	}
}
