package qdrant

import (
	"context"
	"os"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kart-io/goagent-contrib/retrieval"
	"github.com/kart-io/goagent/interfaces"
)

// newTestStore 连接 GOAGENT_TEST_QDRANT_ADDR 指定的服务并使用独立集合。未设置时跳过；设置了就必须连上，不能把故障当成跳过。
func newTestStore(t *testing.T, config QdrantConfig) *QdrantVectorStore {
	t.Helper()
	config.URL = os.Getenv("GOAGENT_TEST_QDRANT_ADDR")
	if config.URL == "" {
		t.Skip("real service endpoint not configured: GOAGENT_TEST_QDRANT_ADDR")
	}
	config.CollectionName = "goagent_test_" + uuid.NewString()
	store, err := NewQdrantVectorStore(context.Background(), config)
	require.NoError(t, err)
	t.Cleanup(func() {
		// 被测用例可能已关闭 store，所以用新连接清理。
		cleaner, err := NewQdrantVectorStore(context.Background(), config)
		require.NoError(t, err)
		defer func() { _ = cleaner.Close() }()
		require.NoError(t, cleaner.client.DeleteCollection(context.Background(), config.CollectionName))
	})
	return store
}

// TestQdrantVectorStore_Configuration tests Qdrant configuration validation
func TestQdrantVectorStore_Configuration(t *testing.T) {
	_, err := NewQdrantVectorStore(context.Background(), QdrantConfig{URL: "localhost:6334"})
	require.ErrorContains(t, err, "collection name is required")

	for name, config := range map[string]QdrantConfig{
		"全部字段": {VectorSize: 384, Distance: "cosine"},
		"默认值":  {},
		"欧氏距离": {Distance: "euclidean"},
		"点积":   {Distance: "dot"},
	} {
		t.Run(name, func(t *testing.T) {
			require.NoError(t, newTestStore(t, config).Close())
		})
	}
}

// TestQdrantVectorStore_ConvertToQdrantValue tests value conversion
func TestQdrantVectorStore_ConvertToQdrantValue(t *testing.T) {
	tests := []struct {
		name     string
		input    interface{}
		wantType string
	}{
		{
			name:     "string value",
			input:    "test string",
			wantType: "string",
		},
		{
			name:     "int value",
			input:    42,
			wantType: "int",
		},
		{
			name:     "int64 value",
			input:    int64(123),
			wantType: "int",
		},
		{
			name:     "float64 value",
			input:    3.14,
			wantType: "double",
		},
		{
			name:     "float32 value",
			input:    float32(2.71),
			wantType: "double",
		},
		{
			name:     "bool value",
			input:    true,
			wantType: "bool",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			val := convertToQdrantValue(tt.input)
			assert.NotNil(t, val)

			// Verify the value type by trying to extract it
			switch tt.wantType {
			case "string":
				assert.NotEmpty(t, val.GetStringValue())
			case "int":
				assert.NotZero(t, val.GetIntegerValue())
			case "double":
				assert.NotZero(t, val.GetDoubleValue())
			case "bool":
				assert.True(t, val.GetBoolValue())
			}
		})
	}
}

// TestQdrantVectorStore_DocumentOperations tests document CRUD operations
func TestQdrantVectorStore_DocumentOperations(t *testing.T) {
	ctx := context.Background()

	// Create test store
	store := newTestStore(t, QdrantConfig{
		VectorSize: 100,
		Distance:   "cosine",
	})
	defer store.Close()

	// Test documents
	docs := []*interfaces.Document{
		{
			ID:          "doc1",
			PageContent: "This is a test document about machine learning",
			Metadata: map[string]interface{}{
				"category": "tech",
				"year":     2024,
			},
		},
		{
			ID:          "doc2",
			PageContent: "Another document about artificial intelligence",
			Metadata: map[string]interface{}{
				"category": "tech",
				"year":     2024,
			},
		},
	}

	// Generate vectors
	vectors := make([][]float32, len(docs))
	for i := range vectors {
		vectors[i] = make([]float32, 100)
		for j := range vectors[i] {
			vectors[i][j] = float32(i+j) / 100.0
		}
	}

	// Test Add
	err := store.Add(ctx, docs, vectors)
	require.NoError(t, err)

	// Test Search
	results, err := store.SearchByVector(ctx, vectors[0], 2)
	require.NoError(t, err)
	assert.Greater(t, len(results), 0)

	// Test Update
	docs[0].PageContent = "Updated content about machine learning"
	err = store.Update(ctx, []*interfaces.Document{docs[0]})
	require.NoError(t, err)

	// Test Delete
	err = store.Delete(ctx, []string{"doc1", "doc2"})
	require.NoError(t, err)
}

// TestQdrantVectorStore_AddDocuments tests AddDocuments with auto-embedding
func TestQdrantVectorStore_AddDocuments(t *testing.T) {
	ctx := context.Background()

	store := newTestStore(t, QdrantConfig{
		VectorSize: 100,
	})
	defer store.Close()

	docs := []*interfaces.Document{
		retrieval.NewDocument("Test document one", map[string]interface{}{"id": "1"}),
		retrieval.NewDocument("Test document two", map[string]interface{}{"id": "2"}),
	}

	err := store.AddDocuments(ctx, docs)
	require.NoError(t, err)
}

// TestQdrantVectorStore_Search tests various search scenarios
func TestQdrantVectorStore_Search(t *testing.T) {
	ctx := context.Background()

	store := newTestStore(t, QdrantConfig{
		VectorSize: 100,
	})
	defer store.Close()

	// Test empty search
	results, err := store.Search(ctx, "test query", 5)
	require.NoError(t, err)
	assert.Empty(t, results)

	// Test search with zero topK (should use default)
	results, err = store.SearchByVector(ctx, make([]float32, 100), 0)
	require.NoError(t, err)
	assert.Empty(t, results)
}

// TestQdrantVectorStore_EmptyOperations tests operations on empty collections
func TestQdrantVectorStore_EmptyOperations(t *testing.T) {
	ctx := context.Background()

	store := newTestStore(t, QdrantConfig{
		VectorSize: 100,
	})
	defer store.Close()

	// Test operations with empty inputs
	err := store.Add(ctx, []*interfaces.Document{}, [][]float32{})
	assert.NoError(t, err)

	err = store.Delete(ctx, []string{})
	assert.NoError(t, err)

	err = store.Update(ctx, []*interfaces.Document{})
	assert.NoError(t, err)
}

// TestQdrantVectorStore_BatchOperations tests batch processing
func TestQdrantVectorStore_BatchOperations(t *testing.T) {
	ctx := context.Background()

	store := newTestStore(t, QdrantConfig{
		VectorSize: 100,
	})
	defer store.Close()

	// Create large batch (more than batch size of 100)
	numDocs := 250
	docs := make([]*interfaces.Document, numDocs)
	vectors := make([][]float32, numDocs)

	for i := 0; i < numDocs; i++ {
		docs[i] = &interfaces.Document{
			PageContent: "Batch test document",
			Metadata:    map[string]interface{}{"index": i},
		}
		vectors[i] = make([]float32, 100)
		for j := range vectors[i] {
			vectors[i][j] = float32(i+j) / 100.0
		}
	}

	// Test batch add
	err := store.Add(ctx, docs, vectors)
	require.NoError(t, err)
}

// TestQdrantVectorStore_ErrorCases tests error handling
func TestQdrantVectorStore_ErrorCases(t *testing.T) {
	ctx := context.Background()

	store := newTestStore(t, QdrantConfig{
		VectorSize: 100,
	})
	defer store.Close()

	// Test mismatched docs and vectors
	docs := []*interfaces.Document{
		retrieval.NewDocument("Test", nil),
		retrieval.NewDocument("Test 2", nil),
	}
	vectors := [][]float32{
		make([]float32, 100),
	}

	err := store.Add(ctx, docs, vectors)
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "number of documents and vectors must match")
}

// TestQdrantVectorStore_Close tests cleanup
func TestQdrantVectorStore_Close(t *testing.T) {
	store := newTestStore(t, QdrantConfig{
		VectorSize: 100,
	})

	// Test close
	err := store.Close()
	assert.NoError(t, err)

	// Test close again (should be idempotent)
	err = store.Close()
	assert.NoError(t, err)
}
