//go:build unix

package practical

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kart-io/goagent/interfaces"
	"github.com/stretchr/testify/require"
)

// 原子写不改变权限语义：新文件与直接创建一样受 umask 约束，覆盖已有文件沿用其权限；目标位置的特殊情形不泄漏临时文件。
func TestWriteFileAtomicTargets(t *testing.T) {
	dir := t.TempDir()
	pkg := filepath.Join(dir, "pkg")
	require.NoError(t, os.MkdirAll(pkg, 0o755))
	src := filepath.Join(pkg, "a.txt")
	require.NoError(t, os.WriteFile(src, []byte("hello"), 0o600))
	tool := NewFileCompressionTool(&FileToolConfig{BasePath: dir})
	run := func(op, path, dst, compression string) error {
		_, err := tool.Execute(context.Background(), &interfaces.ToolInput{Args: map[string]interface{}{
			"operation": op, "path": path, "destination": dst,
			"options": map[string]interface{}{"compression": compression},
		}})
		return err
	}
	perm := func(path string) os.FileMode {
		fi, err := os.Lstat(path)
		require.NoError(t, err)
		return fi.Mode().Perm()
	}
	noTemps := func(dir string) {
		leftovers, err := filepath.Glob(filepath.Join(dir, ".tmp-*"))
		require.NoError(t, err)
		require.Empty(t, leftovers)
	}

	t.Run("新文件与直接创建的权限一致", func(t *testing.T) {
		ref := filepath.Join(dir, "ref")
		f, err := os.Create(ref)
		require.NoError(t, err)
		require.NoError(t, f.Close())
		dst := filepath.Join(dir, "new.gz")
		require.NoError(t, run("compress", src, dst, "gzip"))
		require.Equal(t, perm(ref), perm(dst))
	})

	t.Run("覆盖已有文件沿用其权限", func(t *testing.T) {
		dst := filepath.Join(dir, "keep.gz")
		require.NoError(t, os.WriteFile(dst, []byte("old"), 0o600))
		require.NoError(t, run("compress", src, dst, "gzip"))
		require.Equal(t, os.FileMode(0o600), perm(dst))

		out := filepath.Join(dir, "keep.txt")
		require.NoError(t, os.WriteFile(out, []byte("old"), 0o640))
		require.NoError(t, run("decompress", dst, out, "gzip"))
		require.Equal(t, os.FileMode(0o640), perm(out))
		got, err := os.ReadFile(out)
		require.NoError(t, err)
		require.Equal(t, "hello", string(got))

		wo := filepath.Join(dir, "writeonly.txt")
		require.NoError(t, os.WriteFile(wo, []byte("old"), 0o200))
		require.NoError(t, run("decompress", dst, wo, "gzip"))
		require.Equal(t, os.FileMode(0o200), perm(wo))
		require.NoError(t, os.Chmod(wo, 0o600))
		got, err = os.ReadFile(wo)
		require.NoError(t, err)
		require.Equal(t, "hello", string(got))
	})

	t.Run("写入失败或 panic 时不留临时文件", func(t *testing.T) {
		sub := filepath.Join(dir, "fail")
		require.NoError(t, os.MkdirAll(sub, 0o755))
		dst := filepath.Join(sub, "out")
		_, err := writeFileAtomic(dst, 0o666, func(*os.File) error { return errors.New("boom") })
		require.Error(t, err)
		require.Panics(t, func() {
			_, _ = writeFileAtomic(dst, 0o666, func(*os.File) error { panic("boom") })
		})
		require.NoFileExists(t, dst)
		noTemps(sub)
	})

	t.Run("目标是符号链接时替换链接本身", func(t *testing.T) {
		target := filepath.Join(dir, "target.gz")
		require.NoError(t, os.WriteFile(target, []byte("target"), 0o600))
		link := filepath.Join(dir, "link.gz")
		require.NoError(t, os.Symlink(target, link))
		require.NoError(t, run("compress", src, link, "gzip"))
		fi, err := os.Lstat(link)
		require.NoError(t, err)
		require.True(t, fi.Mode().IsRegular())
		got, err := os.ReadFile(target)
		require.NoError(t, err)
		require.Equal(t, "target", string(got))
	})

	t.Run("目标是目录时报错且不留临时文件", func(t *testing.T) {
		dst := filepath.Join(dir, "adir")
		require.NoError(t, os.MkdirAll(filepath.Join(dst, "keep"), 0o755))
		require.Error(t, run("compress", src, dst, "zip"))
		require.DirExists(t, filepath.Join(dst, "keep"))
		noTemps(dir)
	})

	t.Run("目标在被打包目录内时不打进临时文件", func(t *testing.T) {
		dst := filepath.Join(pkg, "self.zip")
		require.NoError(t, run("compress", pkg, dst, "zip"))
		r, err := zip.OpenReader(dst)
		require.NoError(t, err)
		defer func() { require.NoError(t, r.Close()) }()
		var names []string
		for _, f := range r.File {
			names = append(names, f.Name)
		}
		require.ElementsMatch(t, []string{"./", "a.txt"}, names)
		noTemps(pkg)
	})

	t.Run("解压条目校验失败时保留已有文件", func(t *testing.T) {
		var buf bytes.Buffer
		zw := zip.NewWriter(&buf)
		w, err := zw.CreateHeader(&zip.FileHeader{Name: "k.txt", Method: zip.Store})
		require.NoError(t, err)
		_, err = w.Write([]byte("new content"))
		require.NoError(t, err)
		require.NoError(t, zw.Close())
		data := bytes.Replace(buf.Bytes(), []byte("new content"), []byte("bad content"), 1)
		archive := filepath.Join(dir, "corrupt.zip")
		require.NoError(t, os.WriteFile(archive, data, 0o600))

		out := filepath.Join(dir, "corrupt")
		require.NoError(t, os.MkdirAll(out, 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(out, "k.txt"), []byte("old"), 0o600))
		require.Error(t, run("decompress", archive, out, "zip"))
		got, err := os.ReadFile(filepath.Join(out, "k.txt"))
		require.NoError(t, err)
		require.Equal(t, "old", string(got))
		noTemps(out)
	})

	t.Run("只读的已有文件不被覆盖", func(t *testing.T) {
		if os.Geteuid() == 0 {
			t.Skip("root 不受文件写权限限制")
		}
		dst := filepath.Join(dir, "ro.gz")
		require.NoError(t, os.WriteFile(dst, []byte("old"), 0o444))
		require.Error(t, run("compress", src, dst, "gzip"))
		got, err := os.ReadFile(dst)
		require.NoError(t, err)
		require.Equal(t, "old", string(got))
		noTemps(dir)
	})

	t.Run("目标名接近长度上限", func(t *testing.T) {
		dst := filepath.Join(dir, strings.Repeat("n", 250)+".gz")
		require.NoError(t, run("compress", src, dst, "gzip"))
		require.FileExists(t, dst)
	})
}
