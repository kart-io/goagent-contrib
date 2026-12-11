package pdf

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	agentErrors "github.com/kart-io/goagent/errors"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestPDFLoader_DownloadKeepsTimeoutKind 下载超时保留 Timeout（而不是一律归为 Internal），且消息不泄漏 URL 凭据
func TestPDFLoader_DownloadKeepsTimeoutKind(t *testing.T) {
	release := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { <-release }))
	defer server.Close()
	defer close(release)

	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()

	_, err := NewPDFLoader(PDFLoaderConfig{Source: server.URL + "/doc.pdf?token=secret-xyz"}).Load(ctx)
	require.Error(t, err)
	assert.Equal(t, agentErrors.KindTimeout, agentErrors.KindOf(err))
	assert.Contains(t, err.Error(), "failed to download PDF")
	assert.NotContains(t, err.Error(), "secret-xyz")
}

// 下载返回非 200 时按状态码归类，不一律报 KindInternal。
func TestPDFLoader_DownloadStatusKind(t *testing.T) {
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
			_, err := NewPDFLoader(PDFLoaderConfig{Source: server.URL + "/doc.pdf"}).Load(context.Background())
			require.Error(t, err)
			assert.Equal(t, tt.kind, agentErrors.KindOf(err))
		})
	}
}
