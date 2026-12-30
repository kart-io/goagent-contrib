package practical

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/kart-io/goagent/interfaces"
)

// 同一工具实例由多个主体共用：一次调用收到的 Cookie 不能进入之后的调用。
func TestHTTPToolsDoNotShareCookies(t *testing.T) {
	var mu sync.Mutex
	cookies := map[string]string{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		cookies[r.URL.Path] = r.Header.Get("Cookie")
		mu.Unlock()
		http.SetCookie(w, &http.Cookie{Name: "sid", Value: "zhangsan-session", Path: "/"})
		_, _ = fmt.Fprint(w, "<html><body>欢迎</body></html>")
	}))
	defer srv.Close()
	for name, tool := range map[string]interfaces.Tool{"api": NewAPICallerTool(), "web": NewWebScraperTool()} {
		for _, path := range []string{"/" + name + "/登录", "/" + name + "/我的"} {
			_, err := tool.Invoke(context.Background(), &interfaces.ToolInput{Args: map[string]any{"url": srv.URL + path, "method": "GET"}})
			require.NoError(t, err)
		}
		mu.Lock()
		got, visited := cookies["/"+name+"/我的"]
		mu.Unlock()
		require.True(t, visited)
		require.Empty(t, got, name)
	}
}

// 认证或请求头不同的调用不能命中彼此的缓存，相同的调用仍然命中。
func TestAPICallerCacheSeparatesIdentities(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = fmt.Fprint(w, r.Header.Get("Authorization"), r.Header.Get("X-Tenant"))
	}))
	defer srv.Close()
	tool := NewAPICallerTool()
	call := func(extra map[string]any) (body any, cached any) {
		args := map[string]any{"url": srv.URL + "/账单", "method": "GET", "cache": true}
		for k, v := range extra {
			args[k] = v
		}
		out, err := tool.Execute(context.Background(), &interfaces.ToolInput{Args: args})
		require.NoError(t, err)
		result := out.Result.(map[string]interface{})
		return result["body"], result["cached"]
	}
	bearer := func(token string) map[string]any {
		return map[string]any{"auth": map[string]any{"type": "bearer", "credentials": map[string]any{"token": token}}}
	}
	for want, extra := range map[string]map[string]any{
		"Bearer zhangsan": bearer("zhangsan"),
		"Bearer lisi":     bearer("lisi"),
		"tenant-a":        {"headers": map[string]any{"X-Tenant": "tenant-a"}},
		"tenant-b":        {"headers": map[string]any{"X-Tenant": "tenant-b"}},
	} {
		body, cached := call(extra)
		require.Equal(t, want, body)
		require.Equal(t, false, cached)
		body, cached = call(extra)
		require.Equal(t, want, body)
		require.Equal(t, true, cached)
	}
}
