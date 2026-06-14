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

func TestGetAllChunkEmbeddingsIncludesText(t *testing.T) {
	s := newTestStore(t)
	seedDoc(t, s, "guide/intro.md", "Intro", "h1", 2)

	all, err := s.GetAllChunkEmbeddings()
	if err != nil {
		t.Fatalf("GetAllChunkEmbeddings: %v", err)
	}
	ces := all["guide/intro.md"]
	if len(ces) != 2 {
		t.Fatalf("expected 2 chunk embeddings, got %d", len(ces))
	}
	if ces[0].Text != "Intro chunk A" {
		t.Errorf("chunk 0 text = %q, want %q", ces[0].Text, "Intro chunk A")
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

func TestGetDocument(t *testing.T) {
	s := newTestStore(t)
	seedDoc(t, s, "a/README.md", "Alpha", "hash-a", 2)

	rec, err := s.GetDocument("a/README.md")
	if err != nil {
		t.Fatalf("GetDocument: %v", err)
	}
	if rec == nil {
		t.Fatal("GetDocument returned nil for existing doc")
	}
	if rec.Title != "Alpha" || rec.ContentHash != "hash-a" || rec.Path != "a/README.md" {
		t.Errorf("got %+v, want Path=a/README.md Title=Alpha ContentHash=hash-a", rec)
	}

	missing, err := s.GetDocument("nope.md")
	if err != nil {
		t.Fatalf("GetDocument(missing): %v", err)
	}
	if missing != nil {
		t.Errorf("expected nil for missing doc, got %+v", missing)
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
