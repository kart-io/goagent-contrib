package practical

import (
	"os"
	"path/filepath"
	"testing"

	agentErrors "github.com/kart-io/goagent/errors"
	"github.com/stretchr/testify/require"
)

// 路径边界按符号链接解析后的真实位置判断，链接不能把访问带出根目录或带进禁止目录。
func TestValidatePathSymlinks(t *testing.T) {
	dir := t.TempDir()
	base := filepath.Join(dir, "base")
	outside := filepath.Join(dir, "outside")
	forbidden := filepath.Join(dir, "secret")
	for _, d := range []string{base, outside, forbidden, filepath.Join(base, "real"), filepath.Join(outside, "deep")} {
		require.NoError(t, os.MkdirAll(d, 0o755))
	}
	require.NoError(t, os.WriteFile(filepath.Join(outside, "x.txt"), []byte("x"), 0o600))
	links := map[string]string{
		filepath.Join(base, "out"):        outside,
		filepath.Join(base, "out.txt"):    filepath.Join(outside, "x.txt"),
		filepath.Join(base, "in"):         filepath.Join(base, "real"),
		filepath.Join(base, "dangle"):     filepath.Join(outside, "missing.txt"),
		filepath.Join(dir, "baselink"):    base,
		filepath.Join(outside, "toforb"):  forbidden,
		filepath.Join(base, "real", "up"): filepath.Join(outside, "deep"),
	}
	for link, target := range links {
		require.NoError(t, os.Symlink(target, link))
	}

	tests := []struct {
		name    string
		config  FileToolConfig
		path    string
		allowed bool
	}{
		{"经目录链接读取根目录外的文件", FileToolConfig{BasePath: base}, filepath.Join(base, "out", "x.txt"), false},
		{"经目录链接在根目录外新建文件", FileToolConfig{BasePath: base}, filepath.Join(base, "out", "new.txt"), false},
		{"文件链接指向根目录外", FileToolConfig{BasePath: base}, filepath.Join(base, "out.txt"), false},
		{"悬空链接写入会落到根目录外", FileToolConfig{BasePath: base}, filepath.Join(base, "dangle"), false},
		{"链接指向根目录内", FileToolConfig{BasePath: base}, filepath.Join(base, "in", "a.txt"), true},
		{"根目录本身是链接", FileToolConfig{BasePath: filepath.Join(dir, "baselink")}, filepath.Join(base, "real", "a.txt"), true},
		{"经链接进入禁止目录", FileToolConfig{ForbiddenPaths: []string{forbidden}}, filepath.Join(outside, "toforb", "k"), false},
		{"根目录内尚不存在的文件", FileToolConfig{BasePath: base}, filepath.Join(base, "new", "a.txt"), true},
		// 不能用 filepath.Join 拼：它会先把 up/.. 词法抵消，而内核是先跟随 up 再取父目录。
		{"链接后接 .. 落到根目录外", FileToolConfig{BasePath: base}, base + "/real/up/../x.txt", false},
		{"不含链接的 .. 同样拒绝", FileToolConfig{BasePath: base}, base + "/real/../a.txt", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assertPathAccess(t, &tt.config, tt.path, tt.allowed)
		})
	}
}

// AllowedPaths 非空时路径须落在其中之一；为空表示不限制。默认配置不限制，由宿主按需收紧。
func TestValidatePathAllowedPaths(t *testing.T) {
	dir := t.TempDir()
	a := filepath.Join(dir, "a")
	b := filepath.Join(dir, "b")

	tests := []struct {
		name    string
		config  FileToolConfig
		path    string
		allowed bool
	}{
		{"位于白名单目录内", FileToolConfig{AllowedPaths: []string{a, b}}, filepath.Join(b, "f"), true},
		{"不在任何白名单目录内", FileToolConfig{AllowedPaths: []string{a}}, filepath.Join(dir, "ax", "f"), false},
		{"白名单为空不限制", FileToolConfig{}, filepath.Join(dir, "c", "f"), true},
		{"默认配置不限制", *DefaultFileToolConfig(), filepath.Join(dir, "c", "f"), true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assertPathAccess(t, &tt.config, tt.path, tt.allowed)
		})
	}
}

func assertPathAccess(t *testing.T, config *FileToolConfig, path string, allowed bool) {
	t.Helper()
	err := validatePath(config, path)
	if allowed {
		require.NoError(t, err)
		return
	}
	require.Error(t, err)
	require.Equal(t, agentErrors.KindPermissionDenied, agentErrors.KindOf(err))
}
