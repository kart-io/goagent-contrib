package practical

import (
	"archive/zip"
	"compress/gzip"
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

	gzArchive := filepath.Join(base, "a.txt.gz")
	gzf, err := os.Create(gzArchive)
	require.NoError(t, err)
	gw := gzip.NewWriter(gzf)
	_, err = gw.Write([]byte("a"))
	require.NoError(t, err)
	require.NoError(t, gw.Close())
	require.NoError(t, gzf.Close())

	slip := filepath.Join(base, "slip.zip")
	writeZip(t, slip, map[string]string{"../evil.txt": "evil"})

	// 解压目录内预置指向根目录外的链接，条目名本身合法，只有解析落点才能拦住。
	pre := filepath.Join(base, "pre")
	require.NoError(t, os.MkdirAll(pre, 0o755))
	require.NoError(t, os.Symlink(outside, filepath.Join(pre, "ol")))
	require.NoError(t, os.Symlink(filepath.Join(outside, "secret"), filepath.Join(pre, "sec")))
	viaDirLink := filepath.Join(base, "via_dir.zip")
	writeZip(t, viaDirLink, map[string]string{"ol/pwn": "pwn"})
	viaFileLink := filepath.Join(base, "via_file.zip")
	writeZip(t, viaFileLink, map[string]string{"sec": "overwritten"})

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
			name:    "gzip 解压目标在根目录外",
			args:    map[string]interface{}{"operation": "decompress", "path": gzArchive, "destination": filepath.Join(outside, "a.txt")},
			created: filepath.Join(outside, "a.txt"),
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
			name:    "解压目录内的目录链接把条目带出根目录",
			args:    map[string]interface{}{"operation": "decompress", "path": viaDirLink, "destination": pre},
			created: filepath.Join(outside, "pwn"),
		},
		{
			name:    "解压目录内的文件链接把条目写到根目录外",
			args:    map[string]interface{}{"operation": "decompress", "path": viaFileLink, "destination": pre},
			created: "",
		},
		{
			name:    "打包目录时跟随链接读到根目录外",
			args:    map[string]interface{}{"operation": "compress", "path": leakDir, "destination": filepath.Join(base, "leak.zip"), "options": map[string]interface{}{"compression": "zip"}},
			created: filepath.Join(base, "leak.zip"),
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
			secret, err := os.ReadFile(filepath.Join(outside, "secret"))
			require.NoError(t, err)
			require.Equal(t, "TOPSECRET", string(secret))
		})
	}

	// 归档里的权限位不可信：无权限目录会让后续条目与整棵根目录的递归 list/search 失败。
	t.Run("归档条目的权限位不照搬", func(t *testing.T) {
		archive := filepath.Join(base, "mode.zip")
		f, err := os.Create(archive)
		require.NoError(t, err)
		zw := zip.NewWriter(f)
		dh := &zip.FileHeader{Name: "d/"}
		dh.SetMode(os.ModeDir)
		_, err = zw.CreateHeader(dh)
		require.NoError(t, err)
		fh := &zip.FileHeader{Name: "d/f"}
		fh.SetMode(0o4777)
		w, err := zw.CreateHeader(fh)
		require.NoError(t, err)
		_, err = w.Write([]byte("f"))
		require.NoError(t, err)
		require.NoError(t, zw.Close())
		require.NoError(t, f.Close())

		dst := filepath.Join(base, "mode")
		_, err = tool.Execute(context.Background(), &interfaces.ToolInput{Args: map[string]interface{}{
			"operation": "decompress", "path": archive, "destination": dst,
		}})
		require.NoError(t, err)
		di, err := os.Stat(filepath.Join(dst, "d"))
		require.NoError(t, err)
		require.Equal(t, os.FileMode(0o755), di.Mode().Perm())
		fi, err := os.Stat(filepath.Join(dst, "d", "f"))
		require.NoError(t, err)
		require.Zero(t, fi.Mode()&(os.ModeSetuid|0o111))
	})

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

// 压缩先写临时文件再改名：失败不留半成品也不破坏已有目标，成功时报告的大小是关闭写入器后的完整归档大小。
func TestFileCompressionToolAtomicOutput(t *testing.T) {
	dir := t.TempDir()
	pkg := filepath.Join(dir, "pkg")
	require.NoError(t, os.MkdirAll(pkg, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(pkg, "a.txt"), []byte("hello hello hello"), 0o600))
	outside := filepath.Join(t.TempDir(), "secret")
	require.NoError(t, os.WriteFile(outside, []byte("s"), 0o600))
	bad := filepath.Join(dir, "bad")
	require.NoError(t, os.MkdirAll(bad, 0o755))
	require.NoError(t, os.Symlink(outside, filepath.Join(bad, "s")))
	tool := NewFileCompressionTool(&FileToolConfig{BasePath: dir})

	tests := []struct {
		name        string
		path        string
		dst         string
		compression string
	}{
		{"gzip", filepath.Join(pkg, "a.txt"), filepath.Join(dir, "a.gz"), "gzip"},
		{"zip 目录", pkg, filepath.Join(dir, "pkg.zip"), "zip"},
		{"zip 单文件", filepath.Join(pkg, "a.txt"), filepath.Join(dir, "a.zip"), "zip"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			out, err := tool.Execute(context.Background(), &interfaces.ToolInput{Args: map[string]interface{}{
				"operation": "compress", "path": tt.path, "destination": tt.dst,
				"options": map[string]interface{}{"compression": tt.compression},
			}})
			require.NoError(t, err)
			fi, err := os.Stat(tt.dst)
			require.NoError(t, err)
			info := out.Result.(map[string]interface{})["info"].(map[string]interface{})
			require.Equal(t, fi.Size(), info["compressed_size"])

			_, err = tool.Execute(context.Background(), &interfaces.ToolInput{Args: map[string]interface{}{
				"operation": "decompress", "path": tt.dst, "destination": filepath.Join(dir, "out-"+filepath.Base(tt.dst)),
				"options": map[string]interface{}{"compression": tt.compression},
			}})
			require.NoError(t, err)
		})
	}

	t.Run("失败保留已有目标", func(t *testing.T) {
		dst := filepath.Join(dir, "keep.zip")
		require.NoError(t, os.WriteFile(dst, []byte("old"), 0o600))
		_, err := tool.Execute(context.Background(), &interfaces.ToolInput{Args: map[string]interface{}{
			"operation": "compress", "path": bad, "destination": dst,
			"options": map[string]interface{}{"compression": "zip"},
		}})
		require.Error(t, err)
		got, err := os.ReadFile(dst)
		require.NoError(t, err)
		require.Equal(t, "old", string(got))
		leftovers, err := filepath.Glob(filepath.Join(dir, ".tmp-*"))
		require.NoError(t, err)
		require.Empty(t, leftovers)
	})
}
