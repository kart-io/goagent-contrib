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
