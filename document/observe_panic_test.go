package document

import (
	"context"
	"net/http"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kart-io/goagent/interfaces"
)

// panicLoader 的 Load 直接 panic，模拟宿主注入的加载器出错。
type panicLoader struct{ *BaseDocumentLoader }

func (panicLoader) Load(context.Context) ([]*interfaces.Document, error) { panic("loader boom") }

func (l panicLoader) LoadAndSplit(ctx context.Context, s TextSplitter) ([]*interfaces.Document, error) {
	return l.BaseDocumentLoader.LoadAndSplit(ctx, l, s)
}

type panicTransport struct{}

func (panicTransport) RoundTrip(*http.Request) (*http.Response, error) { panic("loader boom") }

// 加载过程 panic 时记为 panic 失败事件，panic 原样继续向上抛出，不被吞成错误返回值。
func TestLoaderPanicObservedAsError(t *testing.T) {
	inner := panicLoader{NewBaseDocumentLoader(nil)}
	tests := []struct {
		name string
		load func(context.Context)
		want []string
	}{
		{"directory", func(ctx context.Context) {
			_, _ = NewDirectoryLoader(DirectoryLoaderConfig{
				DirPath: filepath.Dir(writeText(t, "hi")), Glob: "*.txt",
				Loader: func(string) DocumentLoader { return inner },
			}).Load(ctx)
		}, []string{"document_loader_start directory ", "document_loader_error directory panic"}},
		{"web", func(ctx context.Context) {
			l := NewWebLoader(WebLoaderConfig{URL: "http://example.invalid"})
			l.client.Resty().SetTransport(panicTransport{})
			_, _ = l.Load(ctx)
		}, []string{"document_loader_start web ", "document_loader_error web panic"}},
		{"load_and_split", func(ctx context.Context) {
			_, _ = NewBaseDocumentLoader(nil).LoadAndSplit(ctx, inner, nil)
		}, []string{"document_loader_start load_and_split ", "document_loader_error load_and_split panic"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx, log := observed(t)
			require.PanicsWithValue(t, "loader boom", func() { tt.load(ctx) })
			assert.Equal(t, tt.want, log.summary())
		})
	}
}
