package document

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kart-io/goagent/core/observe"
)

type eventLog struct{ events []observe.Event }

func (l *eventLog) Observe(_ context.Context, e observe.Event) { l.events = append(l.events, e) }

func (l *eventLog) summary() []string {
	out := make([]string, 0, len(l.events))
	for _, e := range l.events {
		out = append(out, e.Type+" "+e.Path+" "+e.ErrorKind)
	}
	return out
}

func observed(t *testing.T) (context.Context, *eventLog) {
	t.Helper()
	log := &eventLog{}
	return observe.WithObserver(context.Background(), log), log
}

func writeText(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "a.txt")
	require.NoError(t, os.WriteFile(path, []byte(content), 0o600))
	return path
}

// 各加载器 Load 成功与失败时分别发出 document_loader 开始与结束/出错事件，Path 为加载器名称。
func TestLoaderObserveEvents(t *testing.T) {
	dir := t.TempDir()
	missing := filepath.Join(dir, "missing")
	tests := []struct {
		name   string
		loader DocumentLoader
		want   []string
	}{
		{"text 成功", NewTextLoader(TextLoaderConfig{FilePath: writeText(t, "hello")}), []string{"document_loader_start text ", "document_loader_end text "}},
		{"text 失败", NewTextLoader(TextLoaderConfig{FilePath: missing}), []string{"document_loader_start text ", "document_loader_error text execution"}},
		{"markdown 失败", NewMarkdownLoader(MarkdownLoaderConfig{FilePath: missing}), []string{"document_loader_start markdown ", "document_loader_error markdown execution"}},
		{"json 失败", NewJSONLoader(JSONLoaderConfig{FilePath: missing}), []string{"document_loader_start json ", "document_loader_error json execution"}},
		{"directory 空目录", NewDirectoryLoader(DirectoryLoaderConfig{DirPath: dir, Glob: "*.txt"}), []string{"document_loader_start directory ", "document_loader_end directory "}},
		{"directory 子加载器挂在目录路径下", NewDirectoryLoader(DirectoryLoaderConfig{DirPath: filepath.Dir(writeText(t, "hi")), Glob: "*.txt"}), []string{
			"document_loader_start directory ",
			"document_loader_start directory/text ",
			"document_loader_end directory/text ",
			"document_loader_end directory ",
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx, log := observed(t)
			_, _ = tt.loader.Load(ctx)
			assert.Equal(t, tt.want, log.summary())
		})
	}
}

// LoadAndSplit 自身是一段生命周期，内部 Load 事件挂在其路径下。
func TestLoadAndSplitObserveEvents(t *testing.T) {
	ctx, log := observed(t)
	loader := NewTextLoader(TextLoaderConfig{FilePath: writeText(t, "hello world")})
	docs, err := loader.LoadAndSplit(ctx, NewCharacterTextSplitter(CharacterTextSplitterConfig{ChunkSize: 5, ChunkOverlap: 0, Separator: " "}))
	require.NoError(t, err)
	require.NotEmpty(t, docs)
	assert.Equal(t, []string{
		"document_loader_start load_and_split ",
		"document_loader_start load_and_split/text ",
		"document_loader_end load_and_split/text ",
		"document_loader_end load_and_split ",
	}, log.summary())
}

// 内部 Load 失败时 LoadAndSplit 的生命周期同样以出错结束。
func TestLoadAndSplitObserveFailure(t *testing.T) {
	ctx, log := observed(t)
	loader := NewTextLoader(TextLoaderConfig{FilePath: filepath.Join(t.TempDir(), "missing")})
	_, err := loader.LoadAndSplit(ctx, NewCharacterTextSplitter(CharacterTextSplitterConfig{ChunkSize: 5}))
	require.Error(t, err)
	assert.Equal(t, []string{
		"document_loader_start load_and_split ",
		"document_loader_start load_and_split/text ",
		"document_loader_error load_and_split/text execution",
		"document_loader_error load_and_split execution",
	}, log.summary())
}

// 观察者 panic 不改变加载结果：只读观察不能替换返回值。
func TestLoaderObserverPanicKeepsResult(t *testing.T) {
	ctx := observe.WithObserver(context.Background(), observe.ObserverFunc(func(context.Context, observe.Event) { panic("观察者 panic") }))
	_, err := NewTextLoader(TextLoaderConfig{FilePath: filepath.Join(t.TempDir(), "missing.txt")}).Load(ctx)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to read file")

	docs, err := NewTextLoader(TextLoaderConfig{FilePath: writeText(t, "hello")}).Load(ctx)
	require.NoError(t, err)
	require.Len(t, docs, 1)
}

func secretURL(t *testing.T, status int) string {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(status)
		_, _ = w.Write([]byte("<html><body>x</body></html>"))
	}))
	t.Cleanup(server.Close)
	return strings.Replace(server.URL, "http://", "http://user:pass@", 1) + "/doc?token=secret#frag"
}

// 观察事件不携带远程地址，返回的错误也不泄露凭据与查询串；文档 Metadata["source"] 属于数据，保留原值。
func TestWebLoaderObserveNoURL(t *testing.T) {
	for _, status := range []int{http.StatusOK, http.StatusNotFound} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			raw := secretURL(t, status)
			ctx, log := observed(t)
			docs, err := NewWebLoader(WebLoaderConfig{URL: raw}).Load(ctx)
			if status == http.StatusOK {
				require.NoError(t, err)
				require.Len(t, docs, 1)
				assert.Equal(t, raw, docs[0].Metadata["source"])
				assert.Equal(t, []string{"document_loader_start web ", "document_loader_end web "}, log.summary())
			} else {
				require.Error(t, err)
				assert.Equal(t, []string{"document_loader_start web ", "document_loader_error web execution"}, log.summary())
				for _, secret := range []string{"user:pass", "token", "secret", "frag"} {
					assert.NotContains(t, err.Error(), secret)
				}
			}
			dump := fmt.Sprintf("%+v", log.events)
			for _, secret := range []string{"127.0.0.1", "user:pass", "token", "secret", "frag"} {
				assert.NotContains(t, dump, secret)
			}
		})
	}
}
