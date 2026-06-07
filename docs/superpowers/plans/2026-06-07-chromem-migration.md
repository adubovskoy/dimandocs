# chromem-go Migration Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Replace the sqlite-vec vector store with pure-Go chromem-go so the project builds with `CGO_ENABLED=0` and the Windows release can be re-enabled.

**Architecture:** A new `ChromemStore` (in `vector/storage.go`) implements a slimmed, path-centric `Store` interface backed by a single chromem-go persistent collection (`"chunks"`). Document-level fields are denormalized onto each chunk's metadata. `embeddings.go` switches its concrete store type and two call sites; `graph.go` and `mcp/server.go` are essentially untouched.

**Tech Stack:** Go 1.23, `github.com/philippgille/chromem-go@v0.7.0` (pure Go, no CGO), OpenAI/Ollama/Voyage embedding services (unchanged).

---

## Key facts (verified against chromem-go v0.7.0)

- Pin **`github.com/philippgille/chromem-go@v0.7.0`**. Its public `Collection` API is: `Count() int`, `GetByID(ctx, id) (Document, error)`, `Delete(ctx, where, whereDocument, ids...) error`, `QueryEmbedding(ctx, vec, nResults, where, whereDocument) ([]Result, error)`, `AddDocument(ctx, Document) error`, `AddDocuments(ctx, []Document, concurrency) error`. **No `ListDocuments`/`ListIDs`/`GetByMetadata`.**
- `Document{ ID string; Metadata map[string]string; Embedding []float32; Content string }`. Metadata values are strings only.
- `Result{ ID; Metadata; Embedding []float32; Content; Similarity float32 }`. `Similarity` is cosine, higher = more similar, range `[-1,1]`.
- `NewPersistentDB(path string, compress bool) (*DB, error)` — `path` is a **directory**.
- `db.CreateCollection(name, metadata map[string]string, embeddingFunc EmbeddingFunc) (*Collection, error)`, `db.GetCollection(name, embeddingFunc) *Collection`, `db.DeleteCollection(name) error`. `EmbeddingFunc = func(ctx, text) ([]float32, error)`.
- A document supplied **with** a non-empty `Embedding` does NOT trigger the embedding func. chromem **normalizes embeddings to unit length on add and persists the normalized form** — so embeddings read back are unit vectors.
- `QueryEmbedding` errors if `nResults <= 0`, if `nResults > Count()` (total docs, pre-filter), or if the vector is empty.
- Enumeration of all chunks (for the graph) uses `QueryEmbedding(ctx, probe, Count(), nil, nil)` with a synthetic same-dimension probe vector.

## File structure

- `vector/storage.go` — **rewrite**: `ChromemStore` + refactored path-centric `Store` interface + slimmed structs. Delete `unsafe` blob helpers.
- `vector/storage_test.go` — **rewrite**: behavior tests against `ChromemStore` using a temp directory.
- `embeddings.go` — **modify**: store field type + `UpsertDocument`/`InsertChunks` call sites.
- `mcp/server.go` — **modify**: one output-label word.
- `go.mod` / `go.sum` — **modify**: drop sqlite deps, add chromem-go.
- `.github/workflows/build.yml` — **modify**: Windows matrix + `CGO_ENABLED=0`.
- `config.go` — **modify**: default `DBPath` to a directory name.
- `dimandocs.json`, `README.md`, `CLAUDE.md` — **modify**: docs.
- `graph.go`, `graph_test.go`, `app.go`, `app_test.go`, `config_test.go`, `main.go` — **untouched** (verified during the build/test tasks).

---

## Task 1: Add the chromem-go dependency, remove sqlite deps

**Files:**
- Modify: `go.mod`, `go.sum`

- [ ] **Step 1: Add chromem-go at the pinned version**

Run:
```bash
GOFLAGS=-mod=mod go get github.com/philippgille/chromem-go@v0.7.0
```
Expected: `go.mod` now lists `github.com/philippgille/chromem-go v0.7.0`.

- [ ] **Step 2: Verify the v0.7.0 API surface is what the plan assumes**

Run:
```bash
go doc github.com/philippgille/chromem-go Collection | grep -E "func .*(Count|GetByID|Delete|QueryEmbedding|AddDocument)"
go doc github.com/philippgille/chromem-go Result
```
Expected: the five method signatures listed in "Key facts" appear, and `Result` has an `Embedding []float32` field and a `Similarity float32` field. If `QueryEmbedding` or `Result.Embedding` is missing, STOP — the plan's enumeration strategy does not hold for the resolved version.

- [ ] **Step 3: Commit the dependency addition**

```bash
git add go.mod go.sum
git commit -m "build: add chromem-go v0.7.0 dependency"
```

(The sqlite `require` lines are removed automatically by `go mod tidy` in Task 6 once no code imports them. Do not hand-edit them out yet — code in `vector/storage.go` still imports them until Task 3.)

---

## Task 2: Write the new ChromemStore tests (failing)

These tests define the behavior of the rewritten store. They will not compile until Task 3 exists; that is expected.

**Files:**
- Rewrite: `vector/storage_test.go`

- [ ] **Step 1: Replace the entire test file**

Replace the full contents of `vector/storage_test.go` with:

```go
package vector

import (
	"testing"
)

// makeEmbedding returns a deterministic unit-ish vector of the given dimension.
// Index seeds the values so different chunks get distinct directions.
func makeEmbedding(dim, seed int) []float32 {
	v := make([]float32, dim)
	for i := range v {
		v[i] = float32((i+seed)%7) + 1
	}
	return v
}

func newTestStore(t *testing.T) *ChromemStore {
	t.Helper()
	dir := t.TempDir()
	s := NewChromemStore(dir)
	if err := s.SetDimension(8); err != nil {
		t.Fatalf("SetDimension: %v", err)
	}
	if err := s.Initialize(); err != nil {
		t.Fatalf("Initialize: %v", err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
}

func seedDoc(t *testing.T, s *ChromemStore, path, title, hash string, n int) {
	t.Helper()
	if err := s.UpsertDocument(path, title, hash); err != nil {
		t.Fatalf("UpsertDocument: %v", err)
	}
	chunks := make([]Chunk, n)
	for i := 0; i < n; i++ {
		chunks[i] = Chunk{
			ChunkIndex:   i,
			ChunkText:    title + " chunk " + string(rune('A'+i)),
			SectionTitle: "Section " + string(rune('A'+i)),
			Embedding:    makeEmbedding(8, i+1),
		}
	}
	if err := s.InsertChunks(path, chunks); err != nil {
		t.Fatalf("InsertChunks: %v", err)
	}
}

func TestUpsertInsertAndSearch(t *testing.T) {
	s := newTestStore(t)
	seedDoc(t, s, "a/README.md", "Alpha", "hash-a", 3)

	results, err := s.Search(makeEmbedding(8, 1), 2)
	if err != nil {
		t.Fatalf("Search: %v", err)
	}
	if len(results) != 2 {
		t.Fatalf("got %d results, want 2", len(results))
	}
	if results[0].Document.Path != "a/README.md" {
		t.Errorf("path = %q, want a/README.md", results[0].Document.Path)
	}
	if results[0].Document.Title != "Alpha" {
		t.Errorf("title = %q, want Alpha", results[0].Document.Title)
	}
	if results[0].Chunk.ChunkText == "" {
		t.Error("chunk text is empty")
	}
	// Higher similarity should sort first.
	if results[0].Score < results[1].Score {
		t.Errorf("results not sorted by descending similarity: %v < %v", results[0].Score, results[1].Score)
	}
}

func TestSearchEmptyCollection(t *testing.T) {
	s := newTestStore(t)
	results, err := s.Search(makeEmbedding(8, 1), 5)
	if err != nil {
		t.Fatalf("Search on empty store: %v", err)
	}
	if len(results) != 0 {
		t.Fatalf("got %d results, want 0", len(results))
	}
}

func TestSearchLimitClampedToCount(t *testing.T) {
	s := newTestStore(t)
	seedDoc(t, s, "a/README.md", "Alpha", "hash-a", 2)
	results, err := s.Search(makeEmbedding(8, 1), 100)
	if err != nil {
		t.Fatalf("Search: %v", err)
	}
	if len(results) != 2 {
		t.Fatalf("got %d results, want 2", len(results))
	}
}

func TestNeedsUpdate(t *testing.T) {
	s := newTestStore(t)

	needs, err := s.NeedsUpdate("a/README.md", "hash-a")
	if err != nil {
		t.Fatalf("NeedsUpdate (missing): %v", err)
	}
	if !needs {
		t.Error("missing document should need update")
	}

	seedDoc(t, s, "a/README.md", "Alpha", "hash-a", 1)

	needs, err = s.NeedsUpdate("a/README.md", "hash-a")
	if err != nil {
		t.Fatalf("NeedsUpdate (same hash): %v", err)
	}
	if needs {
		t.Error("unchanged document should not need update")
	}

	needs, err = s.NeedsUpdate("a/README.md", "hash-b")
	if err != nil {
		t.Fatalf("NeedsUpdate (new hash): %v", err)
	}
	if !needs {
		t.Error("changed hash should need update")
	}
}

func TestDeleteDocument(t *testing.T) {
	s := newTestStore(t)
	seedDoc(t, s, "a/README.md", "Alpha", "hash-a", 2)

	if err := s.DeleteDocument("a/README.md"); err != nil {
		t.Fatalf("DeleteDocument: %v", err)
	}
	needs, err := s.NeedsUpdate("a/README.md", "hash-a")
	if err != nil {
		t.Fatalf("NeedsUpdate after delete: %v", err)
	}
	if !needs {
		t.Error("deleted document should need update")
	}
}

func TestInsertChunksReplacesExisting(t *testing.T) {
	s := newTestStore(t)
	seedDoc(t, s, "a/README.md", "Alpha", "hash-a", 3)
	// Re-insert with fewer chunks; old chunks must be gone.
	seedDoc(t, s, "a/README.md", "Alpha", "hash-a2", 1)

	chunks, err := s.GetChunksByDocument("a/README.md")
	if err != nil {
		t.Fatalf("GetChunksByDocument: %v", err)
	}
	if len(chunks) != 1 {
		t.Fatalf("got %d chunks after replace, want 1", len(chunks))
	}
	if chunks[0].ChunkIndex != 0 {
		t.Errorf("chunk index = %d, want 0", chunks[0].ChunkIndex)
	}
}

func TestGetAllChunkEmbeddings(t *testing.T) {
	s := newTestStore(t)
	seedDoc(t, s, "a/README.md", "Alpha", "hash-a", 2)
	seedDoc(t, s, "b/README.md", "Beta", "hash-b", 3)

	all, err := s.GetAllChunkEmbeddings()
	if err != nil {
		t.Fatalf("GetAllChunkEmbeddings: %v", err)
	}
	if len(all["a/README.md"]) != 2 {
		t.Errorf("doc a: got %d chunks, want 2", len(all["a/README.md"]))
	}
	if len(all["b/README.md"]) != 3 {
		t.Errorf("doc b: got %d chunks, want 3", len(all["b/README.md"]))
	}
	if len(all["a/README.md"]) > 0 && len(all["a/README.md"][0].Embedding) != 8 {
		t.Errorf("embedding dim = %d, want 8", len(all["a/README.md"][0].Embedding))
	}
}

func TestGetAllDocumentEmbeddings(t *testing.T) {
	s := newTestStore(t)
	seedDoc(t, s, "a/README.md", "Alpha", "hash-a", 2)
	seedDoc(t, s, "b/README.md", "Beta", "hash-b", 1)

	means, err := s.GetAllDocumentEmbeddings()
	if err != nil {
		t.Fatalf("GetAllDocumentEmbeddings: %v", err)
	}
	if len(means) != 2 {
		t.Fatalf("got %d documents, want 2", len(means))
	}
	if len(means["a/README.md"]) != 8 {
		t.Errorf("mean dim = %d, want 8", len(means["a/README.md"]))
	}
}

func TestDimensionChangeWipesData(t *testing.T) {
	dir := t.TempDir()
	s := NewChromemStore(dir)
	if err := s.SetDimension(8); err != nil {
		t.Fatalf("SetDimension(8): %v", err)
	}
	if err := s.Initialize(); err != nil {
		t.Fatalf("Initialize: %v", err)
	}
	seedDoc(t, s, "a/README.md", "Alpha", "hash-a", 2)
	if err := s.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	// Reopen with a different dimension -> data must be wiped.
	s2 := NewChromemStore(dir)
	if err := s2.SetDimension(16); err != nil {
		t.Fatalf("SetDimension(16): %v", err)
	}
	if err := s2.Initialize(); err != nil {
		t.Fatalf("Initialize 2: %v", err)
	}
	t.Cleanup(func() { _ = s2.Close() })

	needs, err := s2.NeedsUpdate("a/README.md", "hash-a")
	if err != nil {
		t.Fatalf("NeedsUpdate after dim change: %v", err)
	}
	if !needs {
		t.Error("document should be wiped after dimension change")
	}
}

func TestPersistenceAcrossReopen(t *testing.T) {
	dir := t.TempDir()
	s := NewChromemStore(dir)
	if err := s.SetDimension(8); err != nil {
		t.Fatalf("SetDimension: %v", err)
	}
	if err := s.Initialize(); err != nil {
		t.Fatalf("Initialize: %v", err)
	}
	seedDoc(t, s, "a/README.md", "Alpha", "hash-a", 2)
	if err := s.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	s2 := NewChromemStore(dir)
	if err := s2.SetDimension(8); err != nil {
		t.Fatalf("SetDimension reopen: %v", err)
	}
	if err := s2.Initialize(); err != nil {
		t.Fatalf("Initialize reopen: %v", err)
	}
	t.Cleanup(func() { _ = s2.Close() })

	needs, err := s2.NeedsUpdate("a/README.md", "hash-a")
	if err != nil {
		t.Fatalf("NeedsUpdate after reopen: %v", err)
	}
	if needs {
		t.Error("persisted document should survive reopen with same dimension")
	}
}
```

- [ ] **Step 2: Confirm the tests fail to compile (no ChromemStore yet)**

Run:
```bash
go test ./vector/ 2>&1 | head -20
```
Expected: compile errors like `undefined: ChromemStore` / `undefined: NewChromemStore`. This is the expected red state.

- [ ] **Step 3: Commit the failing tests**

```bash
git add vector/storage_test.go
git commit -m "test: add ChromemStore behavior tests"
```

---

## Task 3: Implement ChromemStore (make the tests pass)

**Files:**
- Rewrite: `vector/storage.go`

- [ ] **Step 1: Replace the entire file**

Replace the full contents of `vector/storage.go` with:

```go
package vector

import (
	"context"
	"fmt"
	"log"
	"sort"
	"strconv"
	"sync"
	"time"

	chromem "github.com/philippgille/chromem-go"
)

const (
	// DefaultEmbeddingDimension matches text-embedding-3-large.
	DefaultEmbeddingDimension = 3072

	collectionName     = "chunks"
	metaPath           = "path"
	metaTitle          = "title"
	metaContentHash    = "content_hash"
	metaChunkIndex     = "chunk_index"
	metaSectionTitle   = "section_title"
	collectionDimKey   = "dimension"
)

// Chunk represents a document chunk with its embedding.
type Chunk struct {
	ChunkIndex   int
	ChunkText    string
	SectionTitle string
	Embedding    []float32
}

// DocumentRecord represents a document in the vector store.
type DocumentRecord struct {
	Path        string
	Title       string
	ContentHash string
	UpdatedAt   time.Time
}

// SearchResult represents a search result with similarity score.
type SearchResult struct {
	Chunk    Chunk
	Document DocumentRecord
	Score    float32 // cosine similarity; higher = more similar
}

// ChunkEmbedding is a single chunk's section title and embedding vector.
type ChunkEmbedding struct {
	Section   string
	Embedding []float32
}

// Store defines the interface for vector storage operations.
type Store interface {
	Initialize() error
	Close() error
	SetDimension(dim int) error
	UpsertDocument(path, title, contentHash string) error
	GetDocument(path string) (*DocumentRecord, error)
	DeleteDocument(path string) error
	InsertChunks(path string, chunks []Chunk) error
	Search(queryEmbedding []float32, limit int) ([]SearchResult, error)
	GetChunksByDocument(path string) ([]Chunk, error)
	GetAllDocumentEmbeddings() (map[string][]float32, error)
	GetAllChunkEmbeddings() (map[string][]ChunkEmbedding, error)
	NeedsUpdate(path, contentHash string) (bool, error)
}

// ChromemStore implements Store using chromem-go (pure Go, no CGO).
type ChromemStore struct {
	dir        string
	dimension  int
	db         *chromem.DB
	collection *chromem.Collection
	// pending holds document-level fields between UpsertDocument and InsertChunks.
	pending map[string]docMeta
	mu      sync.RWMutex
}

type docMeta struct {
	title       string
	contentHash string
}

// noopEmbed is never called because every document carries a precomputed embedding,
// but CreateCollection requires a non-nil EmbeddingFunc.
func noopEmbed(_ context.Context, _ string) ([]float32, error) {
	return nil, fmt.Errorf("embedding function should not be called: documents must carry precomputed embeddings")
}

// NewChromemStore creates a new chromem-backed vector store persisting to dir.
func NewChromemStore(dir string) *ChromemStore {
	return &ChromemStore{
		dir:       dir,
		dimension: DefaultEmbeddingDimension,
		pending:   make(map[string]docMeta),
	}
}

// SetDimension sets the embedding dimension. Must be called before Initialize.
func (s *ChromemStore) SetDimension(dim int) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.dimension = dim
	return nil
}

// Initialize opens the persistent DB and the chunks collection, recreating the
// collection if the stored dimension differs from the configured one.
func (s *ChromemStore) Initialize() error {
	s.mu.Lock()
	defer s.mu.Unlock()

	db, err := chromem.NewPersistentDB(s.dir, false)
	if err != nil {
		return fmt.Errorf("failed to open chromem db: %w", err)
	}
	s.db = db

	want := strconv.Itoa(s.dimension)
	coll := db.GetCollection(collectionName, noopEmbed)
	if coll != nil {
		if coll.Metadata != nil && coll.Metadata[collectionDimKey] == want {
			s.collection = coll
			return nil
		}
		// Dimension changed (or unknown): wipe and recreate.
		log.Printf("Embedding dimension changed to %d, re-indexing all documents...", s.dimension)
		if err := db.DeleteCollection(collectionName); err != nil {
			return fmt.Errorf("failed to delete stale collection: %w", err)
		}
	}

	coll, err = db.CreateCollection(collectionName, map[string]string{collectionDimKey: want}, noopEmbed)
	if err != nil {
		return fmt.Errorf("failed to create collection: %w", err)
	}
	s.collection = coll
	return nil
}

// Close releases resources. chromem persists on write, so there is nothing to flush.
func (s *ChromemStore) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.db = nil
	s.collection = nil
	return nil
}

// UpsertDocument records the document-level fields to be stamped onto its chunks.
func (s *ChromemStore) UpsertDocument(path, title, contentHash string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.pending[path] = docMeta{title: title, contentHash: contentHash}
	return nil
}

// GetDocument retrieves a document record by path, or (nil, nil) if absent.
func (s *ChromemStore) GetDocument(path string) (*DocumentRecord, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	doc, err := s.collection.GetByID(context.Background(), chunkID(path, 0))
	if err != nil {
		return nil, nil // not found
	}
	return &DocumentRecord{
		Path:        path,
		Title:       doc.Metadata[metaTitle],
		ContentHash: doc.Metadata[metaContentHash],
	}, nil
}

// DeleteDocument removes all chunks for a path.
func (s *ChromemStore) DeleteDocument(path string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.deleteByPathLocked(path)
}

func (s *ChromemStore) deleteByPathLocked(path string) error {
	err := s.collection.Delete(context.Background(), map[string]string{metaPath: path}, nil)
	if err != nil {
		return fmt.Errorf("failed to delete chunks for %q: %w", path, err)
	}
	return nil
}

// InsertChunks replaces all chunks for a path with the given chunks.
func (s *ChromemStore) InsertChunks(path string, chunks []Chunk) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if err := s.deleteByPathLocked(path); err != nil {
		return err
	}

	meta := s.pending[path]
	docs := make([]chromem.Document, 0, len(chunks))
	for _, c := range chunks {
		docs = append(docs, chromem.Document{
			ID:        chunkID(path, c.ChunkIndex),
			Content:   c.ChunkText,
			Embedding: c.Embedding,
			Metadata: map[string]string{
				metaPath:         path,
				metaTitle:        meta.title,
				metaContentHash:  meta.contentHash,
				metaChunkIndex:   strconv.Itoa(c.ChunkIndex),
				metaSectionTitle: c.SectionTitle,
			},
		})
	}
	if len(docs) == 0 {
		return nil
	}
	if err := s.collection.AddDocuments(context.Background(), docs, 1); err != nil {
		return fmt.Errorf("failed to add chunks for %q: %w", path, err)
	}
	return nil
}

// Search performs semantic similarity search, returning best-first results.
func (s *ChromemStore) Search(queryEmbedding []float32, limit int) ([]SearchResult, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	count := s.collection.Count()
	if count == 0 {
		return nil, nil
	}
	if limit > count {
		limit = count
	}

	res, err := s.collection.QueryEmbedding(context.Background(), queryEmbedding, limit, nil, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to search: %w", err)
	}

	out := make([]SearchResult, 0, len(res))
	for _, r := range res {
		out = append(out, resultFrom(r))
	}
	return out, nil
}

// GetChunksByDocument retrieves all chunks for a path, ordered by chunk index.
func (s *ChromemStore) GetChunksByDocument(path string) ([]Chunk, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	all, err := s.queryAllLocked(map[string]string{metaPath: path})
	if err != nil {
		return nil, err
	}
	chunks := make([]Chunk, 0, len(all))
	for _, r := range all {
		idx, _ := strconv.Atoi(r.Metadata[metaChunkIndex])
		chunks = append(chunks, Chunk{
			ChunkIndex:   idx,
			ChunkText:    r.Content,
			SectionTitle: r.Metadata[metaSectionTitle],
			Embedding:    r.Embedding,
		})
	}
	sort.Slice(chunks, func(i, j int) bool { return chunks[i].ChunkIndex < chunks[j].ChunkIndex })
	return chunks, nil
}

// GetAllDocumentEmbeddings returns a mean-pooled embedding per document path.
func (s *ChromemStore) GetAllDocumentEmbeddings() (map[string][]float32, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	all, err := s.queryAllLocked(nil)
	if err != nil {
		return nil, err
	}

	sums := make(map[string][]float64)
	counts := make(map[string]int)
	for _, r := range all {
		path := r.Metadata[metaPath]
		vec := r.Embedding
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

// GetAllChunkEmbeddings returns every chunk's section title and embedding,
// grouped by document path and ordered by chunk index.
func (s *ChromemStore) GetAllChunkEmbeddings() (map[string][]ChunkEmbedding, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	all, err := s.queryAllLocked(nil)
	if err != nil {
		return nil, err
	}

	type indexed struct {
		idx int
		ce  ChunkEmbedding
	}
	tmp := make(map[string][]indexed)
	for _, r := range all {
		if len(r.Embedding) == 0 {
			continue
		}
		path := r.Metadata[metaPath]
		idx, _ := strconv.Atoi(r.Metadata[metaChunkIndex])
		tmp[path] = append(tmp[path], indexed{
			idx: idx,
			ce:  ChunkEmbedding{Section: r.Metadata[metaSectionTitle], Embedding: r.Embedding},
		})
	}

	result := make(map[string][]ChunkEmbedding, len(tmp))
	for path, items := range tmp {
		sort.Slice(items, func(i, j int) bool { return items[i].idx < items[j].idx })
		ces := make([]ChunkEmbedding, len(items))
		for i, it := range items {
			ces[i] = it.ce
		}
		result[path] = ces
	}
	return result, nil
}

// NeedsUpdate reports whether a path must be re-embedded.
func (s *ChromemStore) NeedsUpdate(path, contentHash string) (bool, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	doc, err := s.collection.GetByID(context.Background(), chunkID(path, 0))
	if err != nil {
		return true, nil // not found -> needs indexing
	}
	return doc.Metadata[metaContentHash] != contentHash, nil
}

// queryAllLocked returns every document matching where (nil = all) using a
// synthetic probe vector. Caller must hold at least a read lock.
func (s *ChromemStore) queryAllLocked(where map[string]string) ([]chromem.Result, error) {
	count := s.collection.Count()
	if count == 0 {
		return nil, nil
	}
	probe := make([]float32, s.dimension)
	probe[0] = 1
	res, err := s.collection.QueryEmbedding(context.Background(), probe, count, where, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to enumerate collection: %w", err)
	}
	return res, nil
}

func resultFrom(r chromem.Result) SearchResult {
	idx, _ := strconv.Atoi(r.Metadata[metaChunkIndex])
	return SearchResult{
		Chunk: Chunk{
			ChunkIndex:   idx,
			ChunkText:    r.Content,
			SectionTitle: r.Metadata[metaSectionTitle],
			Embedding:    r.Embedding,
		},
		Document: DocumentRecord{
			Path:        r.Metadata[metaPath],
			Title:       r.Metadata[metaTitle],
			ContentHash: r.Metadata[metaContentHash],
		},
		Score: r.Similarity,
	}
}

func chunkID(path string, index int) string {
	return path + "#" + strconv.Itoa(index)
}
```

- [ ] **Step 2: Run the vector tests**

Run:
```bash
go test ./vector/ -v
```
Expected: all tests from Task 2 PASS.

Note on `TestSearchLimitClampedToCount`: a `where`-filtered query is not used in `Search` (it queries the whole collection), so clamping to `Count()` is correct. If `QueryEmbedding` ever returns an "nResults must be <= ..." error, re-check the clamp.

- [ ] **Step 3: Commit the implementation**

```bash
git add vector/storage.go
git commit -m "feat: implement ChromemStore vector backend"
```

---

## Task 4: Update embeddings.go to the path-centric API

**Files:**
- Modify: `embeddings.go:18`, `embeddings.go:30`, `embeddings.go:119-122`, `embeddings.go:150-164`

- [ ] **Step 1: Change the store field type**

In `embeddings.go`, change the struct field (line ~18) from:
```go
	store   *vector.SQLiteStore
```
to:
```go
	store   *vector.ChromemStore
```

- [ ] **Step 2: Change the constructor call**

Change line ~30 from:
```go
	store := vector.NewSQLiteStore(cfg.DBPath)
```
to:
```go
	store := vector.NewChromemStore(cfg.DBPath)
```

Note: the current code calls `Initialize()` at line ~31 and `SetDimension()` at line ~70. `ChromemStore` requires the dimension to be set BEFORE `Initialize()`, so Step 3 removes the early `Initialize()` call and moves it after `SetDimension()`.

- [ ] **Step 3: Set dimension before Initialize**

`ChromemStore.SetDimension` only records the dimension and must run before `Initialize` opens/recreates the collection. The current code initializes first, then sets the dimension. Restructure `NewEmbeddingManager` so the store is initialized after the embedding service is created and the dimension is known.

Replace the block that currently reads (lines ~29-33):
```go
	// Initialize vector store
	store := vector.NewSQLiteStore(cfg.DBPath)
	if err := store.Initialize(); err != nil {
		return nil, fmt.Errorf("failed to initialize vector store: %w", err)
	}
```
with just:
```go
	// Create vector store (initialized after the embedding dimension is known)
	store := vector.NewChromemStore(cfg.DBPath)
```

Then replace the block that currently reads (lines ~69-71):
```go
	// Update vector store dimension based on embedding service
	store.SetDimension(embedService.Dimension())
```
with:
```go
	// Set dimension, then initialize (recreates the collection if the dimension changed)
	if err := store.SetDimension(embedService.Dimension()); err != nil {
		return nil, fmt.Errorf("failed to set vector dimension: %w", err)
	}
	if err := store.Initialize(); err != nil {
		return nil, fmt.Errorf("failed to initialize vector store: %w", err)
	}
```

- [ ] **Step 4: Update the UpsertDocument call**

Replace lines ~118-122:
```go
	// Upsert document record
	docID, err := m.store.UpsertDocument(doc.RelPath, doc.Title, contentHash)
	if err != nil {
		return fmt.Errorf("failed to upsert document: %w", err)
	}
```
with:
```go
	// Upsert document record
	if err := m.store.UpsertDocument(doc.RelPath, doc.Title, contentHash); err != nil {
		return fmt.Errorf("failed to upsert document: %w", err)
	}
```

- [ ] **Step 5: Update chunk construction and InsertChunks**

Replace lines ~149-164:
```go
	// Create vector chunks
	vectorChunks := make([]vector.Chunk, len(chunks))
	for i, chunk := range chunks {
		vectorChunks[i] = vector.Chunk{
			DocID:        docID,
			ChunkIndex:   chunk.Index,
			ChunkText:    chunk.Text,
			SectionTitle: chunk.SectionTitle,
			Embedding:    embeddings[i],
		}
	}

	// Insert chunks
	if err := m.store.InsertChunks(docID, vectorChunks); err != nil {
		return fmt.Errorf("failed to insert chunks: %w", err)
	}
```
with:
```go
	// Create vector chunks
	vectorChunks := make([]vector.Chunk, len(chunks))
	for i, chunk := range chunks {
		vectorChunks[i] = vector.Chunk{
			ChunkIndex:   chunk.Index,
			ChunkText:    chunk.Text,
			SectionTitle: chunk.SectionTitle,
			Embedding:    embeddings[i],
		}
	}

	// Insert chunks
	if err := m.store.InsertChunks(doc.RelPath, vectorChunks); err != nil {
		return fmt.Errorf("failed to insert chunks: %w", err)
	}
```

- [ ] **Step 6: Build the package**

Run:
```bash
go build ./...
```
Expected: success. If `GetVectorStore()` (returns `vector.Store`) fails to compile, confirm `*ChromemStore` satisfies the `Store` interface — every interface method must be present with matching signatures.

- [ ] **Step 7: Commit**

```bash
git add embeddings.go
git commit -m "refactor: switch EmbeddingManager to path-centric ChromemStore"
```

---

## Task 5: Update the MCP score label

**Files:**
- Modify: `mcp/server.go:170`

- [ ] **Step 1: Update the label wording**

Change line ~170 from:
```go
		output.WriteString(fmt.Sprintf("## Result %d (score: %.4f)\n", i+1, r.Score))
```
to:
```go
		output.WriteString(fmt.Sprintf("## Result %d (similarity: %.4f)\n", i+1, r.Score))
```

- [ ] **Step 2: Build**

Run:
```bash
go build ./...
```
Expected: success.

- [ ] **Step 3: Commit**

```bash
git add mcp/server.go
git commit -m "refactor: label MCP search score as similarity"
```

---

## Task 6: Tidy modules and verify a CGO-free build

**Files:**
- Modify: `go.mod`, `go.sum`

- [ ] **Step 1: Tidy modules (drops now-unused sqlite deps)**

Run:
```bash
go mod tidy
```
Expected: `github.com/asg017/sqlite-vec-go-bindings` and `github.com/mattn/go-sqlite3` are removed from `go.mod`.

- [ ] **Step 2: Confirm no sqlite remnants anywhere**

Run:
```bash
grep -rn "sqlite" --include="*.go" . ; grep -n "sqlite" go.mod
```
Expected: no matches. If any `.go` file still imports sqlite, that file was missed — fix it before continuing.

- [ ] **Step 3: Build with CGO disabled (the real acceptance test)**

Run:
```bash
CGO_ENABLED=0 go build ./...
```
Expected: success with no linker/CGO errors.

- [ ] **Step 4: Run the full test suite with CGO disabled**

Run:
```bash
CGO_ENABLED=0 go test ./...
```
Expected: all packages PASS (`vector`, plus existing `.` / graph / config tests).

- [ ] **Step 5: Commit**

```bash
git add go.mod go.sum
git commit -m "build: drop sqlite dependencies after chromem migration"
```

---

## Task 7: Re-enable the Windows CI build

**Files:**
- Modify: `.github/workflows/build.yml`

- [ ] **Step 1: Add Windows to the build matrix and set CGO_ENABLED=0**

In `.github/workflows/build.yml`, replace the matrix `include` block (the one containing the "Windows build disabled" comment) with:
```yaml
        include:
          - os: ubuntu-latest
            goos: linux
            goarch: amd64
            artifact: dimandocs-linux-amd64
          - os: macos-latest
            goos: darwin
            goarch: arm64
            artifact: dimandocs-macos-arm64
          - os: windows-latest
            goos: windows
            goarch: amd64
            artifact: dimandocs-windows-amd64.exe
```

- [ ] **Step 2: Force CGO off in the build step**

In the "Build binary" step's `env:` block, change:
```yaml
        env:
          CGO_ENABLED: 1
          GOOS: ${{ matrix.goos }}
          GOARCH: ${{ matrix.goarch }}
```
to:
```yaml
        env:
          CGO_ENABLED: 0
          GOOS: ${{ matrix.goos }}
          GOARCH: ${{ matrix.goarch }}
```

- [ ] **Step 3: Remove any SQLite-specific CI steps**

Search the workflow for SQLite header/version-pin steps (e.g. steps mentioning `sqlite3.h`, `libsqlite`, or a Windows SQLite version pin) and delete them. If none exist in this file, skip.

Run to check:
```bash
grep -ni "sqlite" .github/workflows/build.yml
```
Expected after edits: no matches.

- [ ] **Step 4: Add the Windows binary to release packaging**

In the `release` job, update the "Prepare release files" step to copy the Windows binary. After the existing macOS copy line, add:
```yaml
          cp artifacts/dimandocs-windows-amd64.exe/dimandocs-windows-amd64.exe release/
```

Then in the "Create GitHub Release" `files:` list (currently lines ~127-131), add the Windows binary so it reads:
```yaml
          files: |
            release/dimandocs-linux-amd64
            release/dimandocs-macos-arm64
            release/dimandocs-windows-amd64.exe
            release/dimandocs.json
            release/README.md
```

- [ ] **Step 5: Validate the YAML parses**

Run:
```bash
python3 -c "import yaml,sys; yaml.safe_load(open('.github/workflows/build.yml')); print('yaml ok')"
```
Expected: `yaml ok`.

- [ ] **Step 6: Commit**

```bash
git add .github/workflows/build.yml
git commit -m "ci: re-enable Windows build with CGO disabled"
```

---

## Task 8: Update config default and documentation

**Files:**
- Modify: `config.go:41-43`, `dimandocs.json`, `README.md`, `CLAUDE.md`

- [ ] **Step 1: Default the DB path to a directory name**

In `config.go`, change lines ~41-43 from:
```go
	if a.Config.Embeddings.DBPath == "" {
		a.Config.Embeddings.DBPath = "embeddings.db"
	}
```
to:
```go
	if a.Config.Embeddings.DBPath == "" {
		a.Config.Embeddings.DBPath = "embeddings-db"
	}
```

- [ ] **Step 2: Update dimandocs.json if it sets db_path**

Run:
```bash
grep -n "db_path" dimandocs.json
```
If a `db_path` key exists and points at a `*.db` file, change its value to a directory name (e.g. `"embeddings-db"`). If the key is absent, skip — the default applies.

- [ ] **Step 3: Update README.md**

Run:
```bash
grep -ni "sqlite\|db_path\|CGO\|embeddings.db" README.md
```
For each match: replace mentions of SQLite/sqlite-vec with chromem-go (pure Go, no CGO); note that `db_path` is now a **directory**; update any `embeddings.db` example to `embeddings-db`; if the README states Windows builds are unavailable, remove that limitation. Make the edits using the Edit tool on the specific lines reported.

- [ ] **Step 4: Update CLAUDE.md**

Run:
```bash
grep -ni "sqlite\|CGO\|embeddings.db" CLAUDE.md
```
Update the CI/CD and architecture notes: the vector store is now chromem-go (pure Go, no CGO); the Windows build is enabled; `db_path` is a directory. Edit the specific lines reported.

- [ ] **Step 5: Final full verification**

Run:
```bash
CGO_ENABLED=0 go build ./... && CGO_ENABLED=0 go test ./...
```
Expected: build succeeds and all tests pass.

- [ ] **Step 6: Commit**

```bash
git add config.go dimandocs.json README.md CLAUDE.md
git commit -m "docs: update config and docs for chromem-go backend"
```

---

## Final acceptance checklist

- [ ] `CGO_ENABLED=0 go build ./...` succeeds.
- [ ] `CGO_ENABLED=0 go test ./...` passes (vector + existing suites).
- [ ] `grep -rn "sqlite" --include="*.go" .` and `grep -n sqlite go.mod` return nothing.
- [ ] `.github/workflows/build.yml` includes a `windows-latest` matrix entry with `CGO_ENABLED=0` and packages `dimandocs-windows-amd64.exe`.
- [ ] Running the app against a docs tree produces semantic-search results and a knowledge graph after a fresh re-embed.
