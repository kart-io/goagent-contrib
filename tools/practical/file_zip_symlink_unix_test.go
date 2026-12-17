//go:build unix

package practical

import (
	"archive/zip"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	agentErrors "github.com/kart-io/goagent/errors"
	"github.com/kart-io/goagent/interfaces"
	"github.com/stretchr/testify/require"
)

type zipEntry struct {
	name, body string
	mode       os.FileMode
}

func writeZipEntries(t *testing.T, path string, entries []zipEntry) {
	t.Helper()
	f, err := os.Create(path)
	require.NoError(t, err)
	zw := zip.NewWriter(f)
	for _, e := range entries {
		h := &zip.FileHeader{Name: e.name, Method: zip.Deflate}
		h.SetMode(e.mode)
		w, err := zw.CreateHeader(h)
		require.NoError(t, err)
		_, err = w.Write([]byte(e.body))
		require.NoError(t, err)
	}
	require.NoError(t, zw.Close())
	require.NoError(t, f.Close())
}

// 打包时链接存为链接条目，解压后还原成同一目标的链接，指向目录的链接不再导致打包失败。
func TestZipSymlinkRoundTrip(t *testing.T) {
	dir := t.TempDir()
	pkg := filepath.Join(dir, "pkg")
	require.NoError(t, os.MkdirAll(filepath.Join(pkg, "sub"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(pkg, "f.txt"), []byte("f"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(pkg, "sub", "g.txt"), []byte("g"), 0o600))
	require.NoError(t, os.Symlink("f.txt", filepath.Join(pkg, "lf")))
	require.NoError(t, os.Symlink("sub", filepath.Join(pkg, "ld")))
	cfg := &FileToolConfig{BasePath: dir}
	archive := filepath.Join(dir, "pkg.zip")
	_, err := NewFileCompressionTool(cfg).Execute(context.Background(), &interfaces.ToolInput{Args: map[string]interface{}{
		"operation": "compress", "path": pkg, "destination": archive,
		"options": map[string]interface{}{"compression": "zip"},
	}})
	require.NoError(t, err)

	zr, err := zip.OpenReader(archive)
	require.NoError(t, err)
	links := map[string]bool{}
	for _, f := range zr.File {
		if f.Mode()&os.ModeSymlink != 0 {
			links[filepath.Base(f.Name)] = true
		}
	}
	require.NoError(t, zr.Close())
	require.Equal(t, map[string]bool{"lf": true, "ld": true}, links)

	out := filepath.Join(dir, "out")
	require.NoError(t, decompress(t, cfg, archive, out))
	for link, target := range map[string]string{"lf": "f.txt", "ld": "sub"} {
		got, err := os.Readlink(filepath.Join(out, link))
		require.NoError(t, err, link)
		require.Equal(t, target, got)
	}
	got, err := os.ReadFile(filepath.Join(out, "ld", "g.txt"))
	require.NoError(t, err)
	require.Equal(t, "g", string(got))
}

// 链接目标只能是不含 ".." 的相对路径，否则拒绝且不留下链接。
func TestExtractSymlinkRejectsEscapingTargets(t *testing.T) {
	tests := []struct {
		name   string
		target string
	}{
		{"上级目录", "../x"},
		{"绝对路径", "/etc/passwd"},
		{"中途回退越界", "a/../../x"},
		{"中途回退未越界", "a/../b"},
		{"空目标", ""},
		{"超长目标", strings.Repeat("a", maxLinkTarget+1)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			src := filepath.Join(dir, "in.zip")
			writeZipEntries(t, src, []zipEntry{{name: "l", body: tt.target, mode: os.ModeSymlink | 0o777}})
			out := filepath.Join(dir, "out")
			err := decompress(t, &FileToolConfig{BasePath: dir}, src, out)
			require.Equal(t, agentErrors.KindPermissionDenied, agentErrors.KindOf(err), err)
			_, err = os.Lstat(filepath.Join(out, "l"))
			require.ErrorIs(t, err, os.ErrNotExist)
		})
	}
}

// 串联链接：单看每个链接的目标都在目录内，组合后却能逃出；目标禁止 ".." 后这条路被堵死。
func TestExtractChainedSymlinks(t *testing.T) {
	t.Run("组合越界被拒", func(t *testing.T) {
		dir := t.TempDir()
		src := filepath.Join(dir, "in.zip")
		writeZipEntries(t, src, []zipEntry{
			{name: "s/t/", mode: os.ModeDir | 0o755},
			{name: "s/t/l", body: "..", mode: os.ModeSymlink | 0o777},
			{name: "m", body: "s/t/l/../..", mode: os.ModeSymlink | 0o777},
		})
		err := decompress(t, &FileToolConfig{BasePath: dir}, src, filepath.Join(dir, "out"))
		require.Equal(t, agentErrors.KindPermissionDenied, agentErrors.KindOf(err), err)
	})

	t.Run("经合法链接写入落在目录内", func(t *testing.T) {
		dir := t.TempDir()
		src := filepath.Join(dir, "in.zip")
		writeZipEntries(t, src, []zipEntry{
			{name: "d/", mode: os.ModeDir | 0o755},
			{name: "l", body: "d", mode: os.ModeSymlink | 0o777},
			{name: "l/f.txt", body: "via link", mode: 0o644},
		})
		out := filepath.Join(dir, "out")
		require.NoError(t, decompress(t, &FileToolConfig{BasePath: dir}, src, out))
		got, err := os.ReadFile(filepath.Join(out, "d", "f.txt"))
		require.NoError(t, err)
		require.Equal(t, "via link", string(got))
	})

	t.Run("链接条目不覆盖已有目录", func(t *testing.T) {
		dir := t.TempDir()
		out := filepath.Join(dir, "out")
		require.NoError(t, os.MkdirAll(filepath.Join(out, "d"), 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(out, "d", "keep"), []byte("k"), 0o600))
		src := filepath.Join(dir, "in.zip")
		writeZipEntries(t, src, []zipEntry{{name: "d", body: "x", mode: os.ModeSymlink | 0o777}})
		require.Error(t, decompress(t, &FileToolConfig{BasePath: dir}, src, out))
		require.FileExists(t, filepath.Join(out, "d", "keep"))
		leftovers, err := filepath.Glob(filepath.Join(out, ".tmp-*"))
		require.NoError(t, err)
		require.Empty(t, leftovers)
	})
}
