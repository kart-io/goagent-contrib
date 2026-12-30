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

// 写文件先写临时文件再改名：权限语义与直接创建一致，失败不破坏原有内容也不留临时文件。
func TestFileWriteAtomicAndPermissions(t *testing.T) {
	dir := t.TempDir()
	write := func(path, content, perm string) error {
		args := map[string]interface{}{"operation": "write", "path": path, "content": content}
		if perm != "" {
			args["options"] = map[string]interface{}{"permissions": perm}
		}
		_, err := NewFileWriteTool(&FileToolConfig{BasePath: dir}).Execute(context.Background(), &interfaces.ToolInput{Args: args})
		return err
	}
	perm := func(path string) os.FileMode {
		fi, err := os.Lstat(path)
		require.NoError(t, err)
		return fi.Mode().Perm()
	}
	noTemps := func() {
		leftovers, err := filepath.Glob(filepath.Join(dir, ".tmp-*"))
		require.NoError(t, err)
		require.Empty(t, leftovers)
	}

	t.Run("新文件权限与直接创建一致", func(t *testing.T) {
		ref := filepath.Join(dir, "ref")
		f, err := os.OpenFile(ref, os.O_CREATE|os.O_WRONLY, 0o640)
		require.NoError(t, err)
		require.NoError(t, f.Close())
		dst := filepath.Join(dir, "new.txt")
		require.NoError(t, write(dst, "x", "0640"))
		require.Equal(t, perm(ref), perm(dst))
	})

	for _, bad := range []string{"1000", "abc", "0644x", "-1", "0o644"} {
		t.Run("非法权限 "+bad, func(t *testing.T) {
			dst := filepath.Join(dir, "bad.txt")
			err := write(dst, "x", bad)
			require.Equal(t, agentErrors.KindInvalidInput, agentErrors.KindOf(err), err)
			require.NoFileExists(t, dst)
		})
	}

	t.Run("覆盖沿用原权限并替换内容", func(t *testing.T) {
		dst := filepath.Join(dir, "keep.txt")
		require.NoError(t, os.WriteFile(dst, []byte("old content"), 0o600))
		require.NoError(t, os.Chmod(dst, 0o640))
		require.NoError(t, write(dst, "new", "0600"))
		require.Equal(t, os.FileMode(0o640), perm(dst))
		got, err := os.ReadFile(dst)
		require.NoError(t, err)
		require.Equal(t, "new", string(got))
	})

	t.Run("目标是目录时报错且目录完好", func(t *testing.T) {
		d := filepath.Join(dir, "adir")
		require.NoError(t, os.MkdirAll(d, 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(d, "inner"), []byte("i"), 0o600))
		require.Error(t, write(d, "x", ""))
		require.FileExists(t, filepath.Join(d, "inner"))
		noTemps()
	})

	t.Run("目标是链接时替换链接本身", func(t *testing.T) {
		target := filepath.Join(dir, "target.txt")
		require.NoError(t, os.WriteFile(target, []byte("target"), 0o600))
		link := filepath.Join(dir, "link.txt")
		require.NoError(t, os.Symlink(target, link))
		require.NoError(t, write(link, "replaced", ""))
		fi, err := os.Lstat(link)
		require.NoError(t, err)
		require.True(t, fi.Mode().IsRegular())
		got, err := os.ReadFile(target)
		require.NoError(t, err)
		require.Equal(t, "target", string(got))
	})

	noTemps()
}
