# DimanDocs Knowledge Graph — Design Spec

**Date:** 2026-06-07
**Status:** Approved for planning

## Overview

Add a knowledge graph to DimanDocs that visualizes how documents relate to one
another. Inspired by the document-graph idea in
[Lum1104/Understand-Anything](https://github.com/Lum1104/Understand-Anything),
but adapted to DimanDocs' existing strengths: rather than relying solely on LLM
extraction, this design generates edges from a **hybrid** of explicit links and
the embeddings/vector DB the tool already maintains, and renders them in a
**custom in-app graph view** so DimanDocs stays a single self-contained tool.

## Decisions

These were settled during brainstorming and are fixed for v1:

| Question | Decision |
|----------|----------|
| Edge generation | **Hybrid**: explicit markdown/wikilinks + embedding cosine similarity |
| Display target | **Custom in-app graph view** (new Svelte route); no Obsidian export in v1 |
| Node granularity | **Documents only** — one node per markdown document |
| Graph library | **Cytoscape.js** + `cytoscape-fcose` force layout |
| Compute timing | Built once after indexing (startup + re-index), cached in memory |

## Architecture & Data Flow

The graph layer sits on top of the existing scan + embedding pipeline. No
changes to scanning, chunking, or embedding behavior.

```
ScanDirectories → Documents ──► IndexDocument (chunks + embeddings, existing)
                     │
                     └──► GraphBuilder (NEW)
                            ├─ link edges:  parse [[wikilinks]] & [](*.md) in content
                            └─ similarity edges: mean-pool chunk embeddings per doc,
                                                 cosine top-K from vector DB
                            → Graph{Nodes, Edges} cached in memory (+ optional graph.json artifact)
                                     │
                    GET /api/graph ──┘──► Svelte "Graph" route → Cytoscape.js force layout
```

The graph is built once after indexing completes at startup, and rebuilt on
re-index. Requests to `/api/graph` serve the cached graph — no per-request
recomputation.

## Backend

New file: `graph.go` (package `main`), with a `GraphBuilder` that depends on the
existing `App.Documents` and `EmbeddingManager` / vector store.

### Data structures

```go
// Node is one markdown document.
type GraphNode struct {
    ID      string `json:"id"`      // RelPath (stable, unique)
    Title   string `json:"title"`
    RelPath string `json:"relPath"`
    Group   string `json:"group"`   // SourceName (directory group)
    Degree  int    `json:"degree"`  // number of incident edges
}

// Edge connects two documents.
type GraphEdge struct {
    Source string  `json:"source"`           // node ID
    Target string  `json:"target"`           // node ID
    Type   string  `json:"type"`             // "link" | "similar"
    Weight float64 `json:"weight"`           // link=1.0; similar=cosine similarity
}

type Graph struct {
    Nodes []GraphNode `json:"nodes"`
    Edges []GraphEdge `json:"edges"`
}
```

### Link edges (deterministic)

For each document, parse `Document.Content` for:

- `[[wikilink]]` syntax — resolve the target to a known document by filename
  (case-insensitive, with/without `.md`) or by title.
- `[text](relative/path.md)` markdown links — resolve the target by relative
  path against the source document's location, matched to a known document's
  `RelPath` / `AbsPath`.

Each resolved reference emits a **directed** `link` edge with weight `1.0`.
Unresolved targets (external URLs, anchors, missing docs) are skipped (logged at
debug level). DimanDocs' current docs contain no such links, so this produces an
empty link set today — the parser exists so the graph populates automatically as
authors add cross-references.

### Similarity edges (semantic)

1. For each document, compute a **document embedding** = element-wise mean of
   that document's chunk embeddings retrieved from the vector store
   (`GetChunksByDocument` already exists; chunk embeddings are produced by the
   existing pipeline).
2. For each document, find the top-K most similar *other* documents by cosine
   similarity, keeping only pairs with similarity ≥ `similarity_threshold`.
3. Emit **undirected** `similar` edges with `weight` = cosine similarity.
   Symmetric duplicates (A→B and B→A) are deduplicated into a single edge.

`K` = `max_edges_per_node`. Comparison is documents × documents, computed in
memory once; fine for the doc counts DimanDocs targets (tens to low hundreds).

### Degree

After all edges are built, `Degree` is computed per node as the count of
incident edges (link + similar) and stored on the node for sizing in the UI.

### API

New route registered in `SetupRoutes`:

| Route | Handler | Purpose |
|-------|---------|---------|
| `GET /api/graph` | `handleGraph` | Return the cached `{nodes, edges}` graph as JSON |

`handleGraph` serves the in-memory cached `Graph`. The response carries a
`meta` object so the frontend can render degraded states explicitly:

```json
{ "nodes": [...], "edges": [...], "meta": { "similarityEnabled": true } }
```

If embeddings are disabled, `meta.similarityEnabled` is `false`, the graph
contains link edges only, and the response still succeeds.

### Configuration

New optional block in `Config` (`models.go`) and `dimandocs.json`:

```go
type GraphConfig struct {
    Enabled            bool    `json:"enabled"`
    SimilarityThreshold float64 `json:"similarity_threshold"`
    MaxEdgesPerNode    int     `json:"max_edges_per_node"`
}
```

```json
"graph": { "enabled": true, "similarity_threshold": 0.75, "max_edges_per_node": 5 }
```

Defaults (when block omitted but feature on): `similarity_threshold = 0.75`,
`max_edges_per_node = 5`. Similarity edges require `embeddings.enabled = true`;
if embeddings are off, only link edges are produced.

## Frontend

The frontend is the existing Svelte 5 + Vite + Tailwind SPA in `frontend/`.

- **New route** `frontend/src/routes/Graph.svelte`, wired into the router in
  `App.svelte`, with a nav link alongside Docs / Search.
- **Library:** Cytoscape.js + `cytoscape-fcose` (force-directed layout), added to
  `frontend/package.json` and bundled by the existing Vite build. Chosen over
  sigma.js (overkill for this scale) and raw d3-force (more code).
- **Rendering:**
  - Nodes colored by `group` (directory), sized by `degree`.
  - `link` edges solid; `similar` edges dashed; edge width scaled by `weight`.
  - **Click a node → navigate to the existing `/doc/...` document view.**
- **Controls:**
  - Filter by directory group (show/hide groups).
  - Similarity-threshold slider that filters `similar` edges client-side (no
    server round-trip).
- **Empty / degraded states:** if the graph has no edges, or embeddings are
  disabled, show an explanatory message rather than a blank canvas.
- Data is fetched from `/api/graph` via the existing `frontend/src/lib/api.js`.

## Error Handling & Edge Cases

- **Embeddings disabled:** graph builds with link edges only; API succeeds;
  frontend shows a notice that similarity edges are unavailable.
- **No edges at all:** frontend renders nodes plus an explanatory empty-state
  message.
- **Unresolvable links:** skipped and logged; never fail the build.
- **Single document / zero documents:** graph builds successfully with no edges.

## Testing (TDD, Go-first)

- **Link parsing:** `[[wikilink]]` and `[](relative.md)` resolution, including
  case-insensitivity, `.md` optionality, and unresolved targets being skipped.
- **Similarity builder:** top-K selection, threshold cutoff, and symmetric
  dedup — driven by **injected fake embeddings** so tests make no API calls.
- **Degree computation:** correct incident-edge counts.
- **API handler:** `/api/graph` returns well-formed JSON; the embeddings-off
  path returns a link-only graph without error.
- **Frontend:** lightweight render smoke check; core graph logic is exercised on
  the Go side.

## Out of Scope (deferred to v2)

Explicitly excluded from v1 to keep the first iteration focused:

- Heading/section-level nodes.
- LLM-based entity/claim/relationship extraction.
- Obsidian (or Gephi/GraphML) export — the `Graph` JSON is portable enough to add
  this later without rework.
- In-browser graph editing.
- Persisted/precomputed `graph.json` artifact is optional, not required for v1
  (the in-memory cache is the source of truth).
