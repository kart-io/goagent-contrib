package document

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	agentErrors "github.com/kart-io/goagent/errors"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// 非 200 响应按状态码归类，不一律报 KindInternal。
func TestWebLoader_StatusKind(t *testing.T) {
	tests := []struct {
		status int
		kind   agentErrors.Kind
	}{
		{http.StatusBadRequest, agentErrors.KindInvalidInput},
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
			_, err := NewWebLoader(WebLoaderConfig{URL: server.URL}).Load(context.Background())
			require.Error(t, err)
			assert.Equal(t, tt.kind, agentErrors.KindOf(err))
		})
	}
}
