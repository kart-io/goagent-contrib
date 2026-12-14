package practical

import (
	"testing"

	"github.com/kart-io/goagent/interfaces"
)

// 只读声明决定中断后是否重跑、污点后是否免审批，写工具误标只读会重复产生副作用。
func TestToolDescriptors(t *testing.T) {
	tests := []struct {
		tool interfaces.Tool
		want interfaces.ToolMetadata
	}{
		{NewFileReadTool(nil), interfaces.ToolMetadata{ReadOnly: true}},
		{NewFileWatchTool(nil), interfaces.ToolMetadata{ReadOnly: true}},
		{NewWebScraperTool(), interfaces.ToolMetadata{ReadOnly: true, UntrustedOutput: true}},
		{NewFileWriteTool(nil), interfaces.ToolMetadata{}},
		{NewFileManagementTool(nil), interfaces.ToolMetadata{}},
		{NewFileCompressionTool(nil), interfaces.ToolMetadata{}},
		{NewFileOperationsTool(t.TempDir()), interfaces.ToolMetadata{}},
		{NewAPICallerTool(), interfaces.ToolMetadata{}},
	}
	for _, tt := range tests {
		t.Run(tt.tool.Name(), func(t *testing.T) {
			if got := interfaces.DescribeTool(tt.tool); got != tt.want {
				t.Errorf("元数据 = %+v，期望 %+v", got, tt.want)
			}
		})
	}
}
