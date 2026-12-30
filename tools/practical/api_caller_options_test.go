package practical

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	agentErrors "github.com/kart-io/goagent/errors"
	"github.com/kart-io/goagent/interfaces"
)

func callAPI(tool *APICallerTool, args map[string]any) (map[string]any, error) {
	out, err := tool.Execute(context.Background(), &interfaces.ToolInput{Args: args})
	if out == nil {
		return nil, err
	}
	return out.Result.(map[string]any), err
}

// follow_redirects 为 false 时原样返回重定向响应，不访问目标，也不当作失败重试。
func TestAPICallerFollowRedirects(t *testing.T) {
	var requests, targetHits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if r.URL.Path == "/旧订单" {
			http.Redirect(w, r, "/new", http.StatusFound)
			return
		}
		targetHits.Add(1)
		_, _ = fmt.Fprint(w, `"新订单"`)
	}))
	defer srv.Close()

	tool := NewAPICallerTool()
	args := map[string]any{"url": srv.URL + "/旧订单", "follow_redirects": false, "cache": true}
	result, err := callAPI(tool, args)
	require.NoError(t, err)
	require.Equal(t, http.StatusFound, result["status_code"])
	require.Equal(t, "/new", result["headers"].(map[string]string)["Location"])
	require.EqualValues(t, 1, requests.Load())
	require.Zero(t, targetHits.Load())

	// 默认跟随；是否跟随决定响应内容，不能命中上面的缓存。
	delete(args, "follow_redirects")
	result, err = callAPI(tool, args)
	require.NoError(t, err)
	require.Equal(t, "新订单", result["body"])
	require.EqualValues(t, 1, targetHits.Load())
}

// 自定义重试或超时会另建客户端，同样不能保存 Cookie。
func TestAPICallerRedirectDropsCookies(t *testing.T) {
	var cookie atomic.Value
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/login" {
			http.SetCookie(w, &http.Cookie{Name: "sid", Value: "zhangsan-session", Path: "/"})
			http.Redirect(w, r, "/home", http.StatusFound)
			return
		}
		cookie.Store(r.Header.Get("Cookie"))
	}))
	defer srv.Close()

	for name, extra := range map[string]map[string]any{
		"默认":    {},
		"自定义重试": {"retry": map[string]any{"max_attempts": 2}},
		"自定义超时": {"timeout": 5},
	} {
		t.Run(name, func(t *testing.T) {
			extra["url"] = srv.URL + "/login"
			_, err := callAPI(NewAPICallerTool(), extra)
			require.NoError(t, err)
			require.Equal(t, "", cookie.Load())
		})
	}
}

func TestAPICallerTimeout(t *testing.T) {
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-release:
		case <-r.Context().Done():
		}
	}))
	defer srv.Close()
	defer close(release)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_, err := NewAPICallerTool().Execute(ctx, &interfaces.ToolInput{Args: map[string]any{
		"url": srv.URL, "timeout": 1, "retry": map[string]any{"max_attempts": 1},
	}})
	require.Error(t, err)
	require.NoError(t, ctx.Err(), "应由 timeout 参数中止，而不是等到 ctx 超时")
}

func TestAPICallerRejectsNegativeTimeout(t *testing.T) {
	_, err := callAPI(NewAPICallerTool(), map[string]any{"url": "http://127.0.0.1:1", "timeout": -1})
	require.Equal(t, agentErrors.KindInvalidInput, agentErrors.KindOf(err))
}

// 不传 retry 与显式传默认值 3 的总尝试次数须一致。
func TestAPICallerDefaultAttempts(t *testing.T) {
	for name, args := range map[string]map[string]any{
		"不传 retry": {},
		"显式传 3":    {"retry": map[string]any{"max_attempts": 3}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			var requests atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				requests.Add(1)
				w.WriteHeader(http.StatusServiceUnavailable)
			}))
			defer srv.Close()
			args["url"] = srv.URL
			_, err := callAPI(NewAPICallerTool(), args)
			require.Error(t, err)
			require.EqualValues(t, 3, requests.Load())
		})
	}
}

// 模型传来的数字是 float64，Go 调用方通常写 int，两者都须生效。
func TestWebScraperMaxContentLengthTypes(t *testing.T) {
	for _, v := range []any{5, int64(5), float64(5)} {
		params, err := NewWebScraperTool().parseInput(map[string]any{"url": "https://example.com", "max_content_length": v})
		require.NoError(t, err)
		require.Equal(t, 5, params.MaxContentLength, "%T", v)
	}
}
