package practical

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kart-io/goagent/core/state"
	"github.com/kart-io/goagent/interfaces"
	"github.com/kart-io/goagent/tools"
)

func dispatch(t *testing.T, ctx context.Context, tool interfaces.Tool, args map[string]interface{}) (*interfaces.ToolOutput, error) {
	t.Helper()
	registry := tools.NewRegistry()
	require.NoError(t, registry.Register(tool))
	dispatcher, err := tools.NewDispatcher(registry, tools.DispatchConfig{})
	require.NoError(t, err)
	return dispatcher.Invoke(ctx, tools.ToolRequest{Name: tool.Name(), Input: &interfaces.ToolInput{Args: args}})
}

// 调度器只接受 Success 为真的结果，工具漏设时每次调用都会被当作失败。
func TestToolsSucceedThroughDispatcher(t *testing.T) {
	dir := t.TempDir()
	config := DefaultFileToolConfig()
	config.BasePath = dir
	source := filepath.Join(dir, "source.txt")
	require.NoError(t, os.WriteFile(source, []byte("hello"), 0o600))
	watched := filepath.Join(dir, "watched.txt")
	require.NoError(t, os.WriteFile(watched, []byte("a"), 0o600))

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte("<html><head><title>page</title></head><body><p>body</p></body></html>"))
	}))
	defer server.Close()

	tests := []struct {
		name   string
		tool   interfaces.Tool
		args   map[string]interface{}
		before func()
	}{
		{name: "file_read", tool: NewFileReadTool(config), args: map[string]interface{}{"operation": "read", "path": source}},
		{name: "file_write", tool: NewFileWriteTool(config), args: map[string]interface{}{"operation": "write", "path": filepath.Join(dir, "out.txt"), "content": "x"}},
		{name: "file_management", tool: NewFileManagementTool(config), args: map[string]interface{}{"operation": "list", "path": dir}},
		{name: "file_compression", tool: NewFileCompressionTool(config), args: map[string]interface{}{"operation": "compress", "path": source}},
		{
			name: "file_watch", tool: NewFileWatchTool(config), args: map[string]interface{}{"operation": "watch", "path": watched},
			before: func() {
				time.AfterFunc(200*time.Millisecond, func() { _ = os.WriteFile(watched, []byte("changed"), 0o600) })
			},
		},
		{name: "file_operations", tool: NewFileOperationsTool(dir), args: map[string]interface{}{"operation": "read", "path": source}},
		{name: "api_caller", tool: NewAPICallerTool(), args: map[string]interface{}{"url": server.URL}},
		{name: "web_scraper", tool: NewWebScraperTool(), args: map[string]interface{}{"url": server.URL}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if tt.before != nil {
				tt.before()
			}
			out, err := dispatch(t, context.Background(), tt.tool, tt.args)
			require.NoError(t, err)
			require.NotNil(t, out)
			assert.True(t, out.Success)
			assert.NotNil(t, out.Result)
		})
	}
}

func TestFailedToolFailsThroughDispatcher(t *testing.T) {
	dir := t.TempDir()
	config := DefaultFileToolConfig()
	config.BasePath = dir
	_, err := dispatch(t, context.Background(), NewFileReadTool(config), map[string]interface{}{"operation": "read", "path": filepath.Join(dir, "missing.txt")})
	require.ErrorContains(t, err, "missing.txt")
}

func TestAPICallerCacheHitSucceedsThroughDispatcher(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("ok"))
	}))
	defer server.Close()

	tool := NewAPICallerTool()
	args := map[string]interface{}{"url": server.URL, "cache": true}
	_, err := dispatch(t, context.Background(), tool, args)
	require.NoError(t, err)

	out, err := dispatch(t, context.Background(), tool, args)
	require.NoError(t, err)
	assert.True(t, out.Success)
	assert.Equal(t, true, out.Result.(map[string]interface{})["cached"])
}

// 抓到的网页内容不可信，运行要带上污点，之后的非只读调用才会进审批。
func TestWebScraperTaintsRunThroughDispatcher(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("<html><body>x</body></html>"))
	}))
	defer server.Close()

	unified := state.NewUnifiedState(state.GoalAnchor{})
	ctx := state.WithUnifiedState(context.Background(), unified)
	_, err := dispatch(t, ctx, NewWebScraperTool(), map[string]interface{}{"url": server.URL})
	require.NoError(t, err)
	assert.Equal(t, []string{"tool:web_scraper"}, unified.TaintedBy())
}
