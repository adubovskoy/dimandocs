package vector

import (
	"context"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"

	chromem "github.com/philippgille/chromem-go"
)

const (
	// DefaultEmbeddingDimension matches text-embedding-3-large.
	DefaultEmbeddingDimension = 3072

	collectionName   = "chunks"
	metaPath         = "path"
	metaTitle        = "title"
	metaContentHash  = "content_hash"
	metaChunkIndex   = "chunk_index"
	metaSectionTitle = "section_title"
	dimFileName      = "dimension.txt"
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
}

// SearchResult represents a search result with similarity score.
type SearchResult struct {
	Chunk    Chunk
	Document DocumentRecord
	Score    float32 // cosine similarity; higher = more similar
}

// ChunkEmbedding is a single chunk's section title, text, and embedding vector.
type ChunkEmbedding struct {
	Section   string
	Text      string
	Embedding []float32
}

// Ensure ChromemStore satisfies the Store interface at compile time.
var _ Store = (*ChromemStore)(nil)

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
	if s.collection != nil {
		return fmt.Errorf("SetDimension must be called before Initialize")
	}
	s.dimension = dim
	return nil
}

// Initialize opens the persistent DB and the chunks collection, recreating the
// collection if the stored dimension differs from the configured one.
func (s *ChromemStore) Initialize() error {
	s.mu.Lock()
	defer s.mu.Unlock()

	want := strconv.Itoa(s.dimension)
	dimFile := filepath.Join(s.dir, dimFileName)

	// Read the stored dimension (if any).
	storedDim := ""
	if data, err := os.ReadFile(dimFile); err == nil {
		storedDim = strings.TrimSpace(string(data))
	}

	db, err := chromem.NewPersistentDB(s.dir, false)
	if err != nil {
		return fmt.Errorf("failed to open chromem db: %w", err)
	}
	s.db = db

	coll := db.GetCollection(collectionName, noopEmbed)
	if coll != nil && storedDim == want {
		// Dimension unchanged: reuse existing collection.
		s.collection = coll
		return nil
	}
	if coll != nil {
		// Dimension changed (or unknown): wipe and recreate.
		log.Printf("Embedding dimension changed to %d, re-indexing all documents...", s.dimension)
		if err := db.DeleteCollection(collectionName); err != nil {
			return fmt.Errorf("failed to delete stale collection: %w", err)
		}
	}

	// Persist the dimension BEFORE creating the collection so that a crash
	// between the two steps cannot leave a valid collection paired with a
	// missing/stale dim file (which would cause the collection to be wiped
	// on the next open).
	if err := os.WriteFile(dimFile, []byte(want), 0o600); err != nil {
		return fmt.Errorf("failed to write dimension file: %w", err)
	}

	coll, err = db.CreateCollection(collectionName, nil, noopEmbed)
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
		return nil, nil // chromem only errors here when the ID is absent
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
		delete(s.pending, path)
		return nil
	}
	if err := s.collection.AddDocuments(context.Background(), docs, 1); err != nil {
		return fmt.Errorf("failed to add chunks for %q: %w", path, err)
	}
	delete(s.pending, path)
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
			ce:  ChunkEmbedding{Section: r.Metadata[metaSectionTitle], Text: r.Content, Embedding: r.Embedding},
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
		return true, nil // chromem only errors here when the ID is absent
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
	// Passing the total count as nResults is safe even with a where filter:
	// chromem validates nResults against the total document count (pre-filter),
	// then trims the result to the number of matching documents. The probe
	// direction is irrelevant because we request every matching document and
	// callers re-sort by chunk index.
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
