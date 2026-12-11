package practical

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	agentErrors "github.com/kart-io/goagent/errors"
	"github.com/kart-io/goagent/interfaces"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// 目标接口返回 4xx 时按状态码归类，不一律报 KindInternal。5xx 会触发重试，归类由共用映射保证，不在此重复等待。
func TestAPICallerTool_StatusKind(t *testing.T) {
	tests := []struct {
		status int
		kind   agentErrors.Kind
	}{
		{http.StatusBadRequest, agentErrors.KindInvalidInput},
		{http.StatusForbidden, agentErrors.KindPermissionDenied},
		{http.StatusNotFound, agentErrors.KindNotFound},
		{http.StatusTooManyRequests, agentErrors.KindRateLimited},
	}
	for _, tt := range tests {
		t.Run(http.StatusText(tt.status), func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(tt.status)
			}))
			defer server.Close()
			_, err := NewAPICallerTool().Execute(context.Background(), &interfaces.ToolInput{
				Args: map[string]interface{}{"url": server.URL, "method": "GET"},
			})
			require.Error(t, err)
			assert.Equal(t, tt.kind, agentErrors.KindOf(err))
		})
	}
}
