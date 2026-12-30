package database

import (
	"context"
	"strings"
	"testing"

	agentErrors "github.com/kart-io/goagent/errors"
	"github.com/kart-io/goagent/interfaces"
)

// 数据库工具错误须带上出错的驱动、连接、操作或事务步骤，便于模型与运维定位。
func TestDatabaseErrorMessages(t *testing.T) {
	tests := []struct {
		name     string
		args     map[string]interface{}
		kind     agentErrors.Kind
		contains []string
	}{
		{
			name: "未知驱动属调用方输入错误并带驱动与连接 ID",
			args: map[string]interface{}{
				"connection": map[string]interface{}{"driver": "nosuchdriver", "dsn": "x", "connection_id": "c1"},
				"query":      "SELECT 1",
			},
			kind:     agentErrors.KindInvalidInput,
			contains: []string{"nosuchdriver", "c1"},
		},
		{
			name: "网络不通视为依赖不可用",
			args: map[string]interface{}{
				"connection": map[string]interface{}{"driver": "mysql", "dsn": "u:p@tcp(127.0.0.1:1)/db?timeout=2s", "connection_id": "c2"},
				"query":      "SELECT 1",
			},
			kind:     agentErrors.KindUnavailable,
			contains: []string{"mysql", "c2"},
		},
		{
			name: "DSN 指向的库打不开属调用方输入错误，重试无用",
			args: map[string]interface{}{
				"connection": map[string]interface{}{"driver": "sqlite", "dsn": "file:/nonexistent-dir-goagent/x.db?mode=ro", "connection_id": "c3"},
				"query":      "SELECT 1",
			},
			kind:     agentErrors.KindInvalidInput,
			contains: []string{"sqlite", "c3"},
		},
		{
			name:     "参数校验失败向模型说明原因",
			args:     map[string]interface{}{"connection": map[string]interface{}{"dsn": ":memory:"}, "query": "SELECT 1"},
			kind:     agentErrors.KindInvalidInput,
			contains: []string{"invalid input", "database driver is required"},
		},
		{
			name: "不支持的操作带操作名",
			args: map[string]interface{}{
				"connection": map[string]interface{}{"driver": "sqlite", "dsn": ":memory:"},
				"operation":  "drop",
			},
			kind:     agentErrors.KindInvalidInput,
			contains: []string{`"drop"`},
		},
		{
			name: "事务中非法语句带步骤序号",
			args: map[string]interface{}{
				"connection": map[string]interface{}{"driver": "sqlite", "dsn": ":memory:"},
				"operation":  "transaction",
				"transaction": []interface{}{
					map[string]interface{}{"query": "INSERT INTO t VALUES (1)"},
					map[string]interface{}{"query": "DELETE FROM t; DROP TABLE t"},
				},
			},
			kind:     agentErrors.KindInvalidInput,
			contains: []string{"step 1", "multiple SQL statements"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tool := NewDatabaseQueryTool()
			defer func() { _ = tool.Close() }()
			_, err := tool.Execute(context.Background(), &interfaces.ToolInput{Args: tt.args})
			if err == nil {
				t.Fatal("期望返回错误")
			}
			if got := agentErrors.KindOf(err); got != tt.kind {
				t.Errorf("Kind = %s，期望 %s；err=%v", got, tt.kind, err)
			}
			// 非故障错误的 PublicMessage 会交给模型，关键参数须在其中；故障错误对模型只显示 internal error，上下文留在 Error() 供运维排查。
			text := agentErrors.PublicMessage(err)
			if agentErrors.IsFault(err) {
				if text != "internal error" {
					t.Errorf("故障错误不应向模型暴露原文：%q", text)
				}
				text = err.Error()
			}
			for _, s := range tt.contains {
				if !strings.Contains(text, s) {
					t.Errorf("错误文本缺少 %q：%q", s, text)
				}
			}
		})
	}
}
