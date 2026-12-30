package practical

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	agentErrors "github.com/kart-io/goagent/errors"
	"github.com/kart-io/goagent/interfaces"
)

// 目标就是源文件时，先截断目标会清空源文件。
func TestCopyOntoItselfKeepsContent(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "合同.txt")
	require.NoError(t, os.WriteFile(src, []byte("甲方：张三"), 0o600))
	link := filepath.Join(dir, "合同链接.txt")
	require.NoError(t, os.Symlink("合同.txt", link))

	for _, dst := range []string{src, link} {
		_, err := NewFileManagementTool(&FileToolConfig{BasePath: dir}).Execute(context.Background(), &interfaces.ToolInput{Args: map[string]any{
			"operation": "copy", "path": src, "destination": dst,
		}})
		require.Equal(t, agentErrors.KindInvalidInput, agentErrors.KindOf(err))
		content, err := os.ReadFile(src)
		require.NoError(t, err)
		require.Equal(t, "甲方：张三", string(content))
	}
}
