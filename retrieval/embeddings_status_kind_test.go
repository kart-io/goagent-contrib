package retrieval

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	agentErrors "github.com/kart-io/goagent/errors"
	"github.com/kart-io/goagent/llm"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// 非 200 响应按状态码归类，并以 llm.ProviderError 返回，供重试与降级判断。
func TestHuggingFaceEmbedder_StatusKind(t *testing.T) {
	tests := []struct {
		status int
		kind   agentErrors.Kind
	}{
		{http.StatusBadRequest, agentErrors.KindInvalidInput},
		{http.StatusUnauthorized, agentErrors.KindInvalidConfig},
		{http.StatusForbidden, agentErrors.KindPermissionDenied},
		{http.StatusNotFound, agentErrors.KindNotFound},
		{http.StatusTooManyRequests, agentErrors.KindRateLimited},
		{http.StatusServiceUnavailable, agentErrors.KindUnavailable},
	}
	for _, tt := range tests {
		t.Run(http.StatusText(tt.status), func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(tt.status)
			}))
			defer server.Close()
			embedder, err := NewHuggingFaceEmbedder(HuggingFaceEmbedderConfig{APIKey: "k", Endpoint: server.URL})
			require.NoError(t, err)
			_, err = embedder.EmbedBatch(context.Background(), []string{"x"})
			require.Error(t, err)
			assert.Equal(t, tt.kind, agentErrors.KindOf(err))
			var pe *llm.ProviderError
			require.True(t, errors.As(err, &pe), "期望 *llm.ProviderError，得到 %T", err)
			assert.Equal(t, tt.status, pe.StatusCode)
		})
	}
}
