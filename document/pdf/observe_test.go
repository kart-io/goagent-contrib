package pdf

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kart-io/goagent-contrib/document"
	"github.com/kart-io/goagent/core/observe"
)

type eventLog struct{ events []observe.Event }

func (l *eventLog) Observe(_ context.Context, e observe.Event) { l.events = append(l.events, e) }

// Load 与 LoadByPage 失败时分别发出 pdf、pdf_pages 加载事件，事件不携带远程地址或本地路径。
func TestPDFLoaderObserveEvents(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNotFound) }))
	t.Cleanup(server.Close)
	remote := strings.Replace(server.URL, "http://", "http://user:pass@", 1) + "/doc?token=secret#frag"
	local := filepath.Join(t.TempDir(), "a?b#c.pdf")
	loads := map[string]func(*PDFLoader, context.Context) error{
		"Load": func(l *PDFLoader, ctx context.Context) error {
			_, err := l.Load(ctx)
			return err
		},
		"LoadByPage": func(l *PDFLoader, ctx context.Context) error {
			_, err := l.LoadByPage(ctx)
			return err
		},
	}
	// 两个入口的事件路径不同，观察者才能区分整篇加载与按页加载。
	paths := map[string]string{"Load": "pdf", "LoadByPage": "pdf_pages"}
	for name, load := range loads {
		for _, source := range []string{remote, local} {
			t.Run(name+" "+source, func(t *testing.T) {
				log := &eventLog{}
				err := load(NewPDFLoader(PDFLoaderConfig{Source: source}), observe.WithObserver(context.Background(), log))
				require.Error(t, err)
				for _, secret := range []string{"user:pass", "token", "secret", "frag"} {
					assert.NotContains(t, err.Error(), secret)
				}
				require.Len(t, log.events, 2)
				assert.Equal(t, "document_loader_start", log.events[0].Type)
				assert.Equal(t, "document_loader_error", log.events[1].Type)
				assert.Equal(t, paths[name], log.events[1].Path)
				dump := fmt.Sprintf("%+v", log.events)
				for _, leak := range []string{"127.0.0.1", "user:pass", "token", local} {
					assert.NotContains(t, dump, leak)
				}
			})
		}
	}
}

type panicTransport struct{}

func (panicTransport) RoundTrip(*http.Request) (*http.Response, error) { panic("transport boom") }

// 下载过程 panic 时记为 panic 失败事件，panic 原样继续向上抛出。改写全局 DefaultClient，不可并行。
func TestPDFLoaderPanicObservedAsError(t *testing.T) {
	old := http.DefaultClient.Transport
	http.DefaultClient.Transport = panicTransport{}
	t.Cleanup(func() { http.DefaultClient.Transport = old })
	loads := map[string]func(*PDFLoader, context.Context){
		"Load":       func(l *PDFLoader, ctx context.Context) { _, _ = l.Load(ctx) },
		"LoadByPage": func(l *PDFLoader, ctx context.Context) { _, _ = l.LoadByPage(ctx) },
	}
	for name, load := range loads {
		t.Run(name, func(t *testing.T) {
			log := &eventLog{}
			ctx := observe.WithObserver(context.Background(), log)
			require.PanicsWithValue(t, "transport boom", func() {
				load(NewPDFLoader(PDFLoaderConfig{Source: "http://127.0.0.1:1/a.pdf"}), ctx)
			})
			require.NotEmpty(t, log.events)
			last := log.events[len(log.events)-1]
			assert.Equal(t, document.EventTypeLoader+"_error", last.Type)
			assert.Equal(t, observe.ErrorKindPanic, last.ErrorKind)
		})
	}
}
