package practical

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kart-io/goagent/interfaces"
)

func cachedGet(t *testing.T, tool *APICallerTool, url string) map[string]interface{} {
	t.Helper()
	out, err := tool.Execute(context.Background(), &interfaces.ToolInput{
		Args: map[string]interface{}{"url": url, "cache": true},
	})
	require.NoError(t, err)
	return out.Result.(map[string]interface{})
}

// 缓存命中不能改到别的调用方手里的结果。
func TestAPICallerTool_CacheHitLeavesEarlierResultsAlone(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer server.Close()

	tool := NewAPICallerTool()
	first := cachedGet(t, tool, server.URL)
	second := cachedGet(t, tool, server.URL)
	second["extra"] = "调用方自己加的"
	third := cachedGet(t, tool, server.URL)

	assert.Equal(t, false, first["cached"])
	assert.Equal(t, true, second["cached"])
	assert.Equal(t, true, third["cached"])
	assert.NotContains(t, third, "extra")
}

// 同一个工具实例会被并发调用，靠 -race 抓限流器、缓存与尝试计数上的竞争。
func TestAPICallerTool_ConcurrentCachedCalls(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer server.Close()

	tool := NewAPICallerTool()
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			out, err := tool.Execute(context.Background(), &interfaces.ToolInput{
				Args: map[string]interface{}{"url": server.URL, "cache": true},
			})
			if assert.NoError(t, err) {
				// 尝试次数按请求各算各的，不能被并发的其他调用带高
				assert.Equal(t, 1, out.Result.(map[string]interface{})["attempts"])
			}
		}()
	}
	wg.Wait()
}
