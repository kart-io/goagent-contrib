//go:build unix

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

// 根目录内的硬链接与根目录外的文件共用同一份数据，经它读写、打包、解压覆盖都会触及根目录外的文件。
func TestFileToolsRejectHardLinks(t *testing.T) {
	dir := t.TempDir()
	base := filepath.Join(dir, "base")
	outside := filepath.Join(dir, "outside")
	pkg := filepath.Join(base, "pkg")
	for _, d := range []string{pkg, outside} {
		require.NoError(t, os.MkdirAll(d, 0o755))
	}
	secret := filepath.Join(outside, "secret")
	require.NoError(t, os.WriteFile(secret, []byte("TOPSECRET"), 0o600))
	hl := filepath.Join(base, "hl")
	require.NoError(t, os.Link(secret, hl))
	require.NoError(t, os.Link(secret, filepath.Join(pkg, "hl")))
	overwrite := filepath.Join(base, "overwrite.zip")
	writeZip(t, overwrite, map[string]string{"hl": "overwritten"})

	config := &FileToolConfig{BasePath: base}
	tests := []struct {
		name string
		tool interface {
			Execute(context.Context, *interfaces.ToolInput) (*interfaces.ToolOutput, error)
		}
		args map[string]interface{}
	}{
		{"读取硬链接", NewFileReadTool(config), map[string]interface{}{"operation": "read", "path": hl}},
		{"写入硬链接", NewFileWriteTool(config), map[string]interface{}{"operation": "write", "path": hl, "content": "pwn"}},
		{"复制硬链接到根目录内", NewFileManagementTool(config), map[string]interface{}{"operation": "copy", "path": hl, "destination": filepath.Join(base, "copy")}},
		{"打包含硬链接的目录", NewFileCompressionTool(config), map[string]interface{}{"operation": "compress", "path": pkg, "destination": filepath.Join(base, "pkg.zip"), "options": map[string]interface{}{"compression": "zip"}}},
		{"解压覆盖硬链接", NewFileCompressionTool(config), map[string]interface{}{"operation": "decompress", "path": overwrite, "destination": base}},
		{"压缩单个硬链接文件", NewFileCompressionTool(config), map[string]interface{}{"operation": "compress", "path": hl, "destination": filepath.Join(base, "hl.gz")}},
		{"删除硬链接", NewFileManagementTool(config), map[string]interface{}{"operation": "delete", "path": hl}},
		{"移动硬链接", NewFileManagementTool(config), map[string]interface{}{"operation": "move", "path": hl, "destination": filepath.Join(base, "moved")}},
		{"监控硬链接", NewFileWatchTool(config), map[string]interface{}{"operation": "watch", "path": hl}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := tt.tool.Execute(context.Background(), &interfaces.ToolInput{Args: tt.args})
			require.Error(t, err)
			require.Equal(t, agentErrors.KindPermissionDenied, agentErrors.KindOf(err))
			got, err := os.ReadFile(secret)
			require.NoError(t, err)
			require.Equal(t, "TOPSECRET", string(got))
		})
	}
	for _, name := range []string{"copy", "pkg.zip", "hl.gz", "moved"} {
		require.NoFileExists(t, filepath.Join(base, name))
	}
	require.FileExists(t, hl)
}

// 只有一个名字的文件与目录（目录的链接数天然大于 1）不受影响。
func TestValidatePathHardLinkScope(t *testing.T) {
	dir := t.TempDir()
	sub := filepath.Join(dir, "sub", "inner")
	require.NoError(t, os.MkdirAll(sub, 0o755))
	single := filepath.Join(dir, "single.txt")
	require.NoError(t, os.WriteFile(single, []byte("x"), 0o600))

	config := &FileToolConfig{BasePath: dir}
	for _, path := range []string{single, filepath.Join(dir, "sub"), filepath.Join(dir, "missing.txt")} {
		require.NoError(t, validatePath(config, path), path)
	}
}
