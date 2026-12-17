package practical

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	agentErrors "github.com/kart-io/goagent/errors"
	"github.com/kart-io/goagent/interfaces"
	"github.com/stretchr/testify/require"
)

// 设了 BasePath 时相对路径以它为基准，与进程工作目录无关。
func TestFileToolsResolveRelativeToBasePath(t *testing.T) {
	base := t.TempDir()
	cwd := t.TempDir()
	t.Chdir(cwd)
	require.NoError(t, os.WriteFile(filepath.Join(base, "a.txt"), []byte("in base"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(cwd, "a.txt"), []byte("in cwd"), 0o600))
	cfg := &FileToolConfig{BasePath: base}
	ctx := context.Background()
	exec := func(tool interface {
		Execute(context.Context, *interfaces.ToolInput) (*interfaces.ToolOutput, error)
	}, args map[string]interface{},
	) error {
		_, err := tool.Execute(ctx, &interfaces.ToolInput{Args: args})
		return err
	}

	out, err := NewFileReadTool(cfg).Execute(ctx, &interfaces.ToolInput{Args: map[string]interface{}{"operation": "read", "path": "a.txt"}})
	require.NoError(t, err)
	require.Contains(t, out.Result.(map[string]interface{})["result"], "in base")

	require.NoError(t, exec(NewFileWriteTool(cfg), map[string]interface{}{"operation": "write", "path": "sub/w.txt", "content": "x"}))
	require.FileExists(t, filepath.Join(base, "sub", "w.txt"))

	mgmt := NewFileManagementTool(cfg)
	require.NoError(t, exec(mgmt, map[string]interface{}{"operation": "copy", "path": "a.txt", "destination": "c.txt"}))
	require.FileExists(t, filepath.Join(base, "c.txt"))
	require.NoError(t, exec(mgmt, map[string]interface{}{"operation": "move", "path": "c.txt", "destination": "m.txt"}))
	require.FileExists(t, filepath.Join(base, "m.txt"))

	comp := NewFileCompressionTool(cfg)
	require.NoError(t, exec(comp, map[string]interface{}{"operation": "compress", "path": "a.txt", "destination": "a.gz"}))
	require.FileExists(t, filepath.Join(base, "a.gz"))
	require.NoError(t, exec(comp, map[string]interface{}{"operation": "compress", "path": "a.txt", "options": map[string]interface{}{"compression": "zip"}}))
	require.FileExists(t, filepath.Join(base, "a.txt.zip"))
	require.NoError(t, exec(comp, map[string]interface{}{"operation": "decompress", "path": "a.gz", "destination": "out.txt"}))
	got, err := os.ReadFile(filepath.Join(base, "out.txt"))
	require.NoError(t, err)
	require.Equal(t, "in base", string(got))

	entries, err := os.ReadDir(cwd)
	require.NoError(t, err)
	require.Len(t, entries, 1, "工作目录不应被写入")

	for _, p := range []string{"../a.txt", "sub/../../a.txt"} {
		err := exec(NewFileReadTool(cfg), map[string]interface{}{"operation": "read", "path": p})
		require.Equal(t, agentErrors.KindPermissionDenied, agentErrors.KindOf(err), p)
	}
	err = exec(mgmt, map[string]interface{}{"operation": "copy", "path": "a.txt", "destination": "../x.txt"})
	require.Equal(t, agentErrors.KindPermissionDenied, agentErrors.KindOf(err))
}

// 未设 BasePath 时相对路径仍按进程工作目录解析。
func TestFileToolsRelativeWithoutBasePath(t *testing.T) {
	cwd := t.TempDir()
	t.Chdir(cwd)
	require.NoError(t, os.WriteFile(filepath.Join(cwd, "a.txt"), []byte("in cwd"), 0o600))
	out, err := NewFileReadTool(&FileToolConfig{}).Execute(context.Background(), &interfaces.ToolInput{Args: map[string]interface{}{"operation": "read", "path": "a.txt"}})
	require.NoError(t, err)
	require.Contains(t, out.Result.(map[string]interface{})["result"], "in cwd")
}

func TestResolveToolPath(t *testing.T) {
	base := t.TempDir()
	cfg := &FileToolConfig{BasePath: base}
	tests := []struct {
		name string
		path string
		want string
		kind agentErrors.Kind
	}{
		{name: "相对路径", path: "a/b.txt", want: filepath.Join(base, "a", "b.txt")},
		{name: "空路径", path: "", kind: agentErrors.KindInvalidInput},
		{name: "根内绝对路径", path: filepath.Join(base, "x"), want: filepath.Join(base, "x")},
		{name: "根外绝对路径", path: filepath.Join(filepath.Dir(base), "x"), kind: agentErrors.KindPermissionDenied},
		{name: "拼接前的点点", path: "a/../b", kind: agentErrors.KindPermissionDenied},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := resolveToolPath(cfg, tt.path)
			if tt.kind != "" {
				require.Equal(t, tt.kind, agentErrors.KindOf(err))
				return
			}
			require.NoError(t, err)
			require.Equal(t, tt.want, got)
		})
	}
}
