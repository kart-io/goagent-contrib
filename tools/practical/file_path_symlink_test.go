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

// 白名单经工具执行时同样生效：名单外的写入被拒且不落盘。
func TestFileWriteToolAllowedPaths(t *testing.T) {
	dir := t.TempDir()
	allowed := filepath.Join(dir, "allowed")
	require.NoError(t, os.MkdirAll(allowed, 0o755))
	tool := NewFileWriteTool(&FileToolConfig{AllowedPaths: []string{allowed}})

	tests := []struct {
		name    string
		path    string
		allowed bool
	}{
		{"写入白名单目录内", filepath.Join(allowed, "f.txt"), true},
		{"写入白名单目录外", filepath.Join(dir, "other", "f.txt"), false},
		{"前缀相同的兄弟目录", filepath.Join(dir, "allowedx", "f.txt"), false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := tool.Execute(context.Background(), &interfaces.ToolInput{Args: map[string]interface{}{
				"operation": "write", "path": tt.path, "content": "x",
			}})
			if tt.allowed {
				require.NoError(t, err)
				require.FileExists(t, tt.path)
				return
			}
			require.Error(t, err)
			require.Equal(t, agentErrors.KindPermissionDenied, agentErrors.KindOf(err))
			require.NoFileExists(t, tt.path)
		})
	}
}

// 中间段是文件时报参数错误；成环链接落点不明，仍按无权访问拒绝。
func TestValidatePathResolveErrorKind(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "file.txt")
	require.NoError(t, os.WriteFile(file, []byte("x"), 0o600))
	loop := filepath.Join(dir, "loop")
	require.NoError(t, os.Symlink(loop, loop))

	tests := []struct {
		name   string
		config FileToolConfig
		path   string
		want   agentErrors.Kind
	}{
		{"中间段是文件", FileToolConfig{BasePath: dir}, filepath.Join(file, "x"), agentErrors.KindInvalidInput},
		{"链接成环", FileToolConfig{BasePath: dir}, filepath.Join(loop, "x"), agentErrors.KindPermissionDenied},
		{"根目录配置的中间段是文件", FileToolConfig{BasePath: filepath.Join(file, "root")}, filepath.Join(dir, "a.txt"), agentErrors.KindInvalidInput},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := validatePath(&tt.config, tt.path)
			require.Error(t, err)
			require.Equal(t, tt.want, agentErrors.KindOf(err))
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
