package practical

import (
	"archive/zip"
	"context"
	"os"
	"path/filepath"
	"testing"

	agentErrors "github.com/kart-io/goagent/errors"
	"github.com/kart-io/goagent/interfaces"
	"github.com/stretchr/testify/require"
)

// 压缩工具读写的每个位置都受 BasePath 约束：目标路径、归档条目落点与打包时跟随的链接。
func TestFileCompressionToolPathBoundary(t *testing.T) {
	dir := t.TempDir()
	base := filepath.Join(dir, "base")
	outside := filepath.Join(dir, "outside")
	for _, d := range []string{filepath.Join(base, "pkg"), outside} {
		require.NoError(t, os.MkdirAll(d, 0o755))
	}
	require.NoError(t, os.WriteFile(filepath.Join(base, "a.txt"), []byte("a"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(base, "pkg", "ok.txt"), []byte("ok"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(outside, "secret"), []byte("TOPSECRET"), 0o600))

	leakDir := filepath.Join(base, "leak")
	require.NoError(t, os.MkdirAll(leakDir, 0o755))
	require.NoError(t, os.Symlink(filepath.Join(outside, "secret"), filepath.Join(leakDir, "s")))

	slip := filepath.Join(base, "slip.zip")
	writeZip(t, slip, map[string]string{"../evil.txt": "evil"})

	tests := []struct {
		name    string
		args    map[string]interface{}
		created string
	}{
		{
			name:    "gzip 目标在根目录外",
			args:    map[string]interface{}{"operation": "compress", "path": filepath.Join(base, "a.txt"), "destination": filepath.Join(outside, "a.gz")},
			created: filepath.Join(outside, "a.gz"),
		},
		{
			name:    "zip 解压目标在根目录外",
			args:    map[string]interface{}{"operation": "decompress", "path": slip, "destination": filepath.Join(outside, "ex")},
			created: filepath.Join(outside, "ex"),
		},
		{
			name:    "zip 条目用 .. 跳出解压目录",
			args:    map[string]interface{}{"operation": "decompress", "path": slip, "destination": filepath.Join(base, "ex")},
			created: filepath.Join(base, "evil.txt"),
		},
		{
			name:    "打包目录时跟随链接读到根目录外",
			args:    map[string]interface{}{"operation": "compress", "path": leakDir, "destination": filepath.Join(base, "leak.zip"), "options": map[string]interface{}{"compression": "zip"}},
			created: "",
		},
	}
	tool := NewFileCompressionTool(&FileToolConfig{BasePath: base})
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := tool.Execute(context.Background(), &interfaces.ToolInput{Args: tt.args})
			require.Error(t, err)
			require.Equal(t, agentErrors.KindPermissionDenied, agentErrors.KindOf(err))
			if tt.created != "" {
				require.NoFileExists(t, tt.created)
				require.NoDirExists(t, tt.created)
			}
		})
	}

	t.Run("根目录内打包再解压", func(t *testing.T) {
		archive := filepath.Join(base, "pkg.zip")
		_, err := tool.Execute(context.Background(), &interfaces.ToolInput{Args: map[string]interface{}{
			"operation": "compress", "path": filepath.Join(base, "pkg"), "destination": archive,
			"options": map[string]interface{}{"compression": "zip"},
		}})
		require.NoError(t, err)
		_, err = tool.Execute(context.Background(), &interfaces.ToolInput{Args: map[string]interface{}{
			"operation": "decompress", "path": archive, "destination": filepath.Join(base, "out"),
		}})
		require.NoError(t, err)
		got, err := os.ReadFile(filepath.Join(base, "out", "ok.txt"))
		require.NoError(t, err)
		require.Equal(t, "ok", string(got))
	})
}

func writeZip(t *testing.T, path string, entries map[string]string) {
	t.Helper()
	f, err := os.Create(path)
	require.NoError(t, err)
	zw := zip.NewWriter(f)
	for name, body := range entries {
		w, err := zw.Create(name)
		require.NoError(t, err)
		_, err = w.Write([]byte(body))
		require.NoError(t, err)
	}
	require.NoError(t, zw.Close())
	require.NoError(t, f.Close())
}
