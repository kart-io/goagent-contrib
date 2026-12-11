package retrieval

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	agentErrors "github.com/kart-io/goagent/errors"
	"github.com/kart-io/goagent/interfaces"
)

// failingStore 的搜索固定返回 err，模拟宿主实现的向量库。
type failingStore struct {
	interfaces.VectorStore
	err error
}

func (s failingStore) SimilaritySearch(context.Context, string, int) ([]*interfaces.Document, error) {
	return nil, s.err
}

func (s failingStore) SimilaritySearchWithScore(context.Context, string, int) ([]*interfaces.Document, error) {
	return nil, s.err
}

// errRetriever 固定返回 err，模拟宿主实现的检索器。
type errRetriever struct {
	*BaseRetriever
	err error
}

func (r errRetriever) GetRelevantDocuments(context.Context, string) ([]*interfaces.Document, error) {
	return nil, r.err
}

// 错误的 Kind 决定调用方的路由与重试：透传型包装须保留内层 Kind，参数类错误须在消息里带出可定位的值。
func TestErrorKindsAndMessages(t *testing.T) {
	ctx := context.Background()
	invalid := agentErrors.New(agentErrors.KindInvalidInput, "unsupported metadata filter value")
	limited := agentErrors.New(agentErrors.KindRateLimited, "slow down")
	good := okRetriever{NewBaseRetriever()}

	tests := []struct {
		name     string
		call     func() error
		kind     agentErrors.Kind
		contains []string
	}{
		{
			name: "向量检索器保留向量库返回的 InvalidInput",
			call: func() error {
				r := NewVectorStoreRetriever(failingStore{err: invalid}, RetrieverConfig{TopK: 4})
				_, err := r.Retrieve(ctx, interfaces.RetrievalRequest{Query: "q"})
				return err
			},
			kind: agentErrors.KindInvalidInput,
		},
		{
			name: "向量检索器把向量库超时归为 Timeout",
			call: func() error {
				r := NewVectorStoreRetriever(failingStore{err: context.DeadlineExceeded}, RetrieverConfig{TopK: 4})
				_, err := r.GetRelevantDocuments(ctx, "q")
				return err
			},
			kind: agentErrors.KindTimeout,
		},
		{
			name: "混合检索保留内层 Kind 并指明失败的一侧",
			call: func() error {
				r := NewHybridRetriever(errRetriever{NewBaseRetriever(), limited}, good, 0.5, 0.5, RetrieverConfig{TopK: 4})
				_, err := r.GetRelevantDocuments(ctx, "q")
				return err
			},
			kind:     agentErrors.KindRateLimited,
			contains: []string{"hybrid vector retrieval failed"},
		},
		{
			name: "混合检索关键词侧失败时指明 keyword",
			call: func() error {
				r := NewHybridRetriever(good, errRetriever{NewBaseRetriever(), limited}, 0.5, 0.5, RetrieverConfig{TopK: 4})
				_, err := r.GetRelevantDocuments(ctx, "q")
				return err
			},
			kind:     agentErrors.KindRateLimited,
			contains: []string{"hybrid keyword retrieval failed"},
		},
		{
			name: "集成检索保留内层 Kind 并指明检索器序号",
			call: func() error {
				r := NewEnsembleRetriever([]Retriever{good, errRetriever{NewBaseRetriever(), limited}}, []float64{1, 1}, RetrieverConfig{TopK: 4})
				_, err := r.GetRelevantDocuments(ctx, "q")
				return err
			},
			kind:     agentErrors.KindRateLimited,
			contains: []string{"retriever 1"},
		},
		{
			name: "未知嵌入提供商带出名称",
			call: func() error {
				_, err := NewEmbedder(ctx, WithProvider("nope-provider"))
				return err
			},
			kind:     agentErrors.KindInvalidConfig,
			contains: []string{"nope-provider"},
		},
		{
			name: "未知融合策略带出策略名",
			call: func() error {
				r := NewHybridRetriever(good, good, 0.5, 0.5, RetrieverConfig{TopK: 4})
				r.FusionStrategy = "bogus-fusion"
				_, err := r.GetRelevantDocuments(ctx, "q")
				return err
			},
			kind:     agentErrors.KindInvalidConfig,
			contains: []string{"bogus-fusion"},
		},
		{
			name: "未知关键词算法带出算法名",
			call: func() error {
				r := NewKeywordRetriever([]*interfaces.Document{{ID: "1", PageContent: "a"}}, RetrieverConfig{TopK: 4})
				r.Algorithm = "bogus-algo"
				_, err := r.GetRelevantDocuments(ctx, "q")
				return err
			},
			kind:     agentErrors.KindInvalidInput,
			contains: []string{"bogus-algo"},
		},
		{
			name: "向量长度不一致带出两个长度",
			call: func() error {
				_, err := cosineSimilarity([]float32{1, 2, 3}, []float32{1, 2})
				return err
			},
			kind:     agentErrors.KindInvalidInput,
			contains: []string{"3 != 2"},
		},
		{
			name: "文档与向量数量不一致带出两个数量",
			call: func() error {
				s := NewMemoryVectorStore(MemoryVectorStoreConfig{})
				return s.Add(ctx, []*interfaces.Document{{ID: "1"}, {ID: "2"}}, [][]float32{{1}})
			},
			kind:     agentErrors.KindInvalidInput,
			contains: []string{"2 documents", "1 vectors"},
		},
		{
			name: "内存库查询不存在的文档",
			call: func() error {
				_, err := NewMemoryVectorStore(MemoryVectorStoreConfig{}).Get(ctx, "missing")
				return err
			},
			kind: agentErrors.KindNotFound,
		},
		{
			name: "内存库更新缺少文档 ID",
			call: func() error {
				return NewMemoryVectorStore(MemoryVectorStoreConfig{}).Update(ctx, []*interfaces.Document{{PageContent: "x"}})
			},
			kind: agentErrors.KindInvalidInput,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.call()
			require.Error(t, err)
			assert.Equal(t, tt.kind, agentErrors.KindOf(err))
			for _, s := range tt.contains {
				assert.Contains(t, err.Error(), s)
			}
		})
	}
}
