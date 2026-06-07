# Migrate vector storage from sqlite-vec to chromem-go

**Date:** 2026-06-07
**Status:** Approved design

## Problem

The vector store uses `sqlite-vec` (via `asg017/sqlite-vec-go-bindings`) together with
`mattn/go-sqlite3`. Both bundle `sqlite3.c`, producing duplicate-symbol link errors on
Windows, so the Windows release build is disabled (commit `73eb152`). Both libraries
also require `CGO_ENABLED=1`, which complicates cross-platform builds.

`chromem-go` (`github.com/philippgille/chromem-go`) is a pure-Go, zero-dependency
embeddable vector database. Migrating to it removes all CGO from the project and lets us
re-enable the Windows build.

## Decisions

1. **Remove SQLite entirely.** Delete `SQLiteStore`, drop the `sqlite-vec` and
   `mattn/go-sqlite3` dependencies, build with `CGO_ENABLED=0`. chromem-go is the only
   backend. No dual-backend abstraction.
2. **Re-embed from scratch.** No SQLite→chromem data migrator. On first run after the
   switch the app re-embeds all documents (one-time embedding-API cost) and chromem-go
   persists its own files for subsequent runs. The system already re-indexes on dimension
   changes, so this path is well-trodden.
3. **Refactor the `Store` interface to be path-centric.** chromem-go is string/path-keyed
   with no autoincrement IDs. The `int64` `ID`/`DocID` fields in the interface and structs
   are purely internal to `SQLiteStore` today — every downstream consumer
   (`mcp/server.go`, `embeddings.go`, `graph.go`) keys by **path**. Removing the IDs is
   clean and touches only a few lines in `embeddings.go`.

## chromem-go API facts (verified against upstream)

- Pure Go, no CGO, zero third-party dependencies.
- `NewPersistentDB(path string, compress bool) (*DB, error)` — `path` is a **directory**;
  persistence is one gob file per document (optional gzip via `compress`).
- `CreateCollection` / `GetCollection` / `GetOrCreateCollection` take an
  `EmbeddingFunc`. When a document's `Embedding` is already set, the func is **not**
  called. `QueryEmbedding` queries by a precomputed vector and never calls the func.
- `Document{ ID string; Metadata map[string]string; Embedding []float32; Content string }`.
- `QueryEmbedding(ctx, queryEmbedding, nResults, where, whereDocument) ([]Result, error)`.
  `Result.Similarity` is **cosine, higher = more similar** (`[-1,1]`); there is no
  Distance field. `QueryEmbedding` errors if `nResults > Count()` or the vector is empty.
- **Pinned version: `v0.7.0`** (latest stable tag). Verified its public API exposes only
  `Count()`, `GetByID`, `Delete(where, whereDocument, ids...)`, `QueryEmbedding`,
  `AddDocument(s)` — it does **not** have `ListDocuments`/`ListIDs`/`GetByMetadata` (those
  are `main`-only and post-date the tag).
- `Result` in v0.7.0 includes the `Embedding []float32` field.
- **chromem normalizes embeddings to unit length on add and persists the normalized form**
  (`collection.go:273-274,286`). Therefore every embedding read back is unit-normalized,
  not the original vector.

**Enumeration without `ListDocuments`:** the graph build needs every stored chunk
embedding. On v0.7.0 we enumerate via `QueryEmbedding(ctx, probe, Count(), nil, nil)` with
a synthetic same-dimension `probe` vector. This returns every chunk as a `Result` carrying
its `Embedding` + `Metadata` + `Content` (ordering by similarity is irrelevant — we
re-aggregate by path). When `Count() == 0`, return empty maps.

**Normalized-embedding nuance:** because enumerated embeddings are unit-normalized, the
graph mean-pools normalized chunk vectors rather than raw ones (the SQLite path pooled raw
vectors). Cosine-based edge similarity remains well-behaved and the
`graph.similarity_threshold` (default 0.35) is tunable, so this is an accepted minor shift,
not a regression. No `graph.go` changes.

## Architecture

A single new type `ChromemStore` in `vector/storage.go` implements the refactored `Store`
interface. `embeddings.go`, `mcp/server.go`, and `graph.go` continue to depend on the
interface (or on path-keyed methods); only `embeddings.go`'s concrete type and two call
sites change.

### Storage layout

One persistent chromem DB (`NewPersistentDB(dir, false)`, a **directory**, reusing the
config `db_path` value reinterpreted as a directory) containing **one collection,
`"chunks"`**, created with a no-op `EmbeddingFunc` (never invoked since every document
carries a precomputed embedding). Each chunk is a chromem `Document`:

| chromem field | value |
|---|---|
| `ID` | `"<path>#<chunkIndex>"` |
| `Content` | chunk text |
| `Embedding` | precomputed vector (embedding func never invoked) |
| `Metadata` | `path`, `title`, `content_hash`, `chunk_index`, `section_title` |

Document-level fields (`title`, `content_hash`) are denormalized onto every chunk's
metadata. This avoids a second collection (chromem documents require content/embedding, so
a metadata-only "documents" table is awkward). `NeedsUpdate` reads `content_hash` back
from any chunk of the path. All state persists automatically via chromem's gob files — no
parallel persistence mechanism.

Edge case: a document that produces zero chunks persists no record, so `NeedsUpdate`
returns `true` for it each run (harmless retry; it has no embeddings to search anyway).

### Dimension / model changes

The embedding dimension is stored in the collection's metadata. On `Initialize` /
`SetDimension`, if the stored dimension differs from the requested one, the collection is
deleted and recreated, triggering a full re-embed — the equivalent of today's
`DROP TABLE` + `DELETE FROM documents`.

## Refactored `Store` interface

```go
Initialize() error
Close() error
SetDimension(dim int) error                                  // promoted into the interface
UpsertDocument(path, title, contentHash string) error        // was (int64, error)
InsertChunks(path string, chunks []Chunk) error              // was (docID int64, ...)
DeleteDocument(path string) error
NeedsUpdate(path, contentHash string) (bool, error)
Search(queryEmbedding []float32, limit int) ([]SearchResult, error)
GetAllDocumentEmbeddings() (map[string][]float32, error)
GetAllChunkEmbeddings() (map[string][]ChunkEmbedding, error)
GetDocument(path string) (*DocumentRecord, error)            // kept; int64 ID dropped
GetChunksByDocument(path string) ([]Chunk, error)            // was docID int64
```

- `Chunk` loses `ID` and `DocID`; keeps `ChunkIndex`, `ChunkText`, `SectionTitle`, `Embedding`.
- `DocumentRecord` loses `ID`. `UpdatedAt` is dropped unless a consumer needs it (confirm
  during planning; no current consumer reads it — default to dropping).
- The `unsafe`-based `float32SliceToBlob` / `blobToFloat32Slice` helpers are deleted.

### Upsert → Insert linkage

`UpsertDocument` stashes `{title, contentHash}` in a mutex-guarded in-memory map keyed by
path. `InsertChunks` stamps those values onto each chunk's metadata, deletes any existing
chunks for the path (`Delete(where{path: path})`), then adds the new chunks. This matches
today's delete-then-insert ordering.

### Method mechanics on the v0.7.0 API

- Chunk IDs are deterministic: `"<path>#<chunkIndex>"`. Metadata values are strings
  (`chunk_index` via `strconv`).
- `NeedsUpdate` / `GetDocument`: `GetByID("<path>#0")`; read `content_hash` / `title` from
  its metadata. Not-found error → needs update / `(nil, nil)`.
- `DeleteDocument` and the delete-before-insert in `InsertChunks`:
  `Delete(ctx, map[string]string{"path": path}, nil)`.
- `GetChunksByDocument`: `QueryEmbedding(probe, Count(), map[string]string{"path": path}, nil)`,
  then sort by `chunk_index`.

### Search semantics — behavior change to note

`sqlite-vec` returned *distance* (lower = better, ascending order). chromem returns cosine
*`Similarity`* (higher = better), already sorted best-first. Therefore:

- `SearchResult.Score` becomes a similarity, not a distance.
- Result **ordering is unchanged** (best-first); only the meaning/direction of the printed
  number flips. The MCP output label is updated accordingly.
- `Search` clamps `limit = min(limit, Count())` and returns an empty slice when the
  collection is empty (chromem errors if `nResults > Count()`).

## Affected files

- `vector/storage.go` — replace `SQLiteStore` with `ChromemStore`; refactor the interface;
  delete the blob/`unsafe` helpers.
- `vector/storage_test.go` — rewrite against `ChromemStore` using a temp directory; no CGO.
- `embeddings.go` — change the concrete type `*vector.SQLiteStore` → `*vector.ChromemStore`;
  update the `UpsertDocument` / `InsertChunks` call sites (~lines 119, 162) to path-centric.
- `mcp/server.go` — unchanged except the score-label wording.
- `graph.go` — **untouched** (consumes path-keyed `GetAllDocumentEmbeddings` /
  `GetAllChunkEmbeddings`).
- `go.mod` / `go.sum` — drop `github.com/asg017/sqlite-vec-go-bindings` and
  `github.com/mattn/go-sqlite3`; add pinned `github.com/philippgille/chromem-go`.
- `.github/workflows/build.yml` — re-add Windows to the build matrix; set
  `CGO_ENABLED=0` for all targets; delete the SQLite-headers/version-pin steps and the
  disabled-Windows comment; add the Windows binary to release packaging.
- `config.go` / `dimandocs.json` / `README.md` / `CLAUDE.md` — document that `db_path` is
  now a directory and that builds no longer require CGO.

## Error handling

- Preserve the existing `fmt.Errorf("...: %w", err)` wrapping style.
- Keep the `sync.RWMutex` guard around the store: chromem is internally concurrency-safe,
  but the pending-metadata map and the dimension check are not.
- `GetDocument` returns `(nil, nil)` when a path is absent, matching today's
  `sql.ErrNoRows` contract.

## Testing

- Rewrite `vector/storage_test.go`: round-trip upsert→insert→search; `NeedsUpdate`
  true/false; delete; dimension-change wipe; empty-collection search; and
  `GetAllChunkEmbeddings` enumeration (asserts the `QueryEmbedding(Count())` enumeration
  returns every chunk).
- `go build` with `CGO_ENABLED=0` must succeed — the real acceptance test for the Windows
  fix.
- Existing `app_test.go`, `config_test.go`, and `graph_test.go` stay green.

## Out of scope (YAGNI)

- No SQLite→chromem data migrator.
- No dual-backend / pluggable abstraction.
- No `graph.go` changes.
- No embedding-provider changes.

## Acceptance criteria

1. `CGO_ENABLED=0 go build` succeeds on Linux, macOS, and Windows.
2. The CI release workflow builds and packages a Windows AMD64 binary.
3. `go.mod` contains no `sqlite` dependency.
4. Semantic search and the knowledge graph produce results equivalent to the SQLite
   backend after a fresh re-embed.
5. All tests pass.
