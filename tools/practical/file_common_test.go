package practical

import (
	"path/filepath"
	"testing"

	agentErrors "github.com/kart-io/goagent/errors"
	"github.com/stretchr/testify/require"
)

// 路径边界按目录分段判断，不能按字符串前缀：/a/sub 不应放行 /a/subx。
func TestValidatePathDirectoryBoundary(t *testing.T) {
	dir := t.TempDir()
	base := filepath.Join(dir, "sub")
	forbidden := filepath.Join(dir, "secret")

	tests := []struct {
		name    string
		config  FileToolConfig
		path    string
		allowed bool
	}{
		{"根目录内的文件", FileToolConfig{BasePath: base}, filepath.Join(base, "a.txt"), true},
		{"根目录本身", FileToolConfig{BasePath: base}, base, true},
		{"同前缀的兄弟目录", FileToolConfig{BasePath: base}, filepath.Join(dir, "subx", "a.txt"), false},
		{"用 .. 跳出根目录", FileToolConfig{BasePath: base}, filepath.Join(base, "..", "subx", "a.txt"), false},
		{"根目录末尾带分隔符", FileToolConfig{BasePath: base + string(filepath.Separator)}, filepath.Join(base, "a.txt"), true},
		{"相对根目录按绝对路径比较", FileToolConfig{BasePath: relTo(t, base)}, filepath.Join(base, "a.txt"), true},
		{"禁止目录内的文件", FileToolConfig{ForbiddenPaths: []string{forbidden}}, filepath.Join(forbidden, "k"), false},
		{"禁止目录本身", FileToolConfig{ForbiddenPaths: []string{forbidden}}, forbidden, false},
		{"与禁止目录同前缀的兄弟目录", FileToolConfig{ForbiddenPaths: []string{forbidden}}, filepath.Join(dir, "secretary", "k"), true},
		{"文件系统根作为根目录", FileToolConfig{BasePath: string(filepath.Separator)}, filepath.Join(dir, "a.txt"), true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := validatePath(&tt.config, tt.path)
			if tt.allowed {
				require.NoError(t, err)
				return
			}
			require.Error(t, err)
			require.Equal(t, agentErrors.KindPermissionDenied, agentErrors.KindOf(err))
		})
	}
}

func relTo(t *testing.T, path string) string {
	t.Helper()
	wd, err := filepath.Abs(".")
	require.NoError(t, err)
	rel, err := filepath.Rel(wd, path)
	require.NoError(t, err)
	return rel
}
