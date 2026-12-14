package practical

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	agentErrors "github.com/kart-io/goagent/errors"
	"github.com/kart-io/goagent/interfaces"
)

// 工具错误的 Kind 决定模型能否看到原文：非故障类错误须归到可被模型纠正的 Kind，并在文本中带上出错的参数。
func TestToolErrorKindsAndMessages(t *testing.T) {
	dir := t.TempDir()
	big := filepath.Join(dir, "big.txt")
	if err := os.WriteFile(big, []byte("0123456789"), 0o600); err != nil {
		t.Fatal(err)
	}
	badJSON := filepath.Join(dir, "bad.json")
	if err := os.WriteFile(badJSON, []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "boom", http.StatusTeapot)
	}))
	defer srv.Close()

	fileCfg := func(mut func(*FileToolConfig)) *FileToolConfig {
		c := DefaultFileToolConfig()
		c.BasePath = ""
		c.ForbiddenPaths = nil
		mut(c)
		return c
	}
	run := func(tool interface {
		Execute(context.Context, *interfaces.ToolInput) (*interfaces.ToolOutput, error)
	}, args map[string]interface{},
	) error {
		_, err := tool.Execute(context.Background(), &interfaces.ToolInput{Args: args})
		return err
	}

	tests := []struct {
		name     string
		call     func() error
		kind     agentErrors.Kind
		contains []string
		absent   []string
	}{
		{
			name: "禁止路径归 PermissionDenied 并带路径",
			call: func() error {
				return run(NewFileReadTool(fileCfg(func(c *FileToolConfig) { c.ForbiddenPaths = []string{dir} })),
					map[string]interface{}{"operation": "read", "path": big})
			},
			kind:     agentErrors.KindPermissionDenied,
			contains: []string{big},
		},
		{
			name: "基础路径之外归 PermissionDenied 并带路径",
			call: func() error {
				return run(NewFileReadTool(fileCfg(func(c *FileToolConfig) { c.BasePath = filepath.Join(dir, "sub") })),
					map[string]interface{}{"operation": "read", "path": big})
			},
			kind:     agentErrors.KindPermissionDenied,
			contains: []string{big},
		},
		{
			name: "文件超限归 InvalidInput 并带大小",
			call: func() error {
				return run(NewFileReadTool(fileCfg(func(c *FileToolConfig) { c.MaxFileSize = 4 })),
					map[string]interface{}{"operation": "read", "path": big})
			},
			kind:     agentErrors.KindInvalidInput,
			contains: []string{"10", "4"},
		},
		{
			name: "不支持的读取操作带操作名",
			call: func() error {
				return run(NewFileReadTool(fileCfg(func(*FileToolConfig) {})),
					map[string]interface{}{"operation": "shred", "path": big})
			},
			kind:     agentErrors.KindInvalidInput,
			contains: []string{`"shred"`},
		},
		{
			name: "解析失败带路径与格式",
			call: func() error {
				return run(NewFileReadTool(fileCfg(func(*FileToolConfig) {})),
					map[string]interface{}{"operation": "parse", "path": badJSON, "options": map[string]interface{}{"format": "json"}})
			},
			kind:     agentErrors.KindInternal,
			contains: []string{badJSON, "json"},
		},
		{
			name: "非法正则带模式",
			call: func() error {
				return run(NewFileManagementTool(fileCfg(func(*FileToolConfig) {})),
					map[string]interface{}{"operation": "search", "path": dir, "pattern": "a("})
			},
			kind:     agentErrors.KindInvalidInput,
			contains: []string{"a(", "missing closing )"},
		},
		{
			name: "不支持的压缩格式带格式名",
			call: func() error {
				return run(NewFileCompressionTool(fileCfg(func(*FileToolConfig) {})),
					map[string]interface{}{"operation": "compress", "path": big, "options": map[string]interface{}{"compression": "rar"}})
			},
			kind:     agentErrors.KindInvalidInput,
			contains: []string{`"rar"`},
		},
		{
			name: "api_caller 非法 URL 归 InvalidInput 且不泄漏 query 凭据",
			call: func() error {
				return run(NewAPICallerTool(), map[string]interface{}{"url": "http://a b/?key=SECRETKEY"})
			},
			kind:     agentErrors.KindInvalidInput,
			contains: []string{"invalid URL", "invalid character"},
			absent:   []string{"SECRETKEY"},
		},
		{
			name: "api_caller 只接受 HTTP(S) 地址",
			call: func() error {
				return run(NewAPICallerTool(), map[string]interface{}{"url": "file:///etc/hostname"})
			},
			kind:     agentErrors.KindInvalidInput,
			contains: []string{"only HTTP(S) URLs are supported"},
		},
		{
			name: "api_caller 地址缺主机名",
			call: func() error {
				return run(NewAPICallerTool(), map[string]interface{}{"url": "http:///v1"})
			},
			kind:     agentErrors.KindInvalidInput,
			contains: []string{"URL has no host"},
		},
		{
			name: "限流归 RateLimited",
			call: func() error {
				tool := NewAPICallerTool()
				tool.rateLimiter = NewRateLimiter(0, time.Hour)
				return run(tool, map[string]interface{}{"url": srv.URL})
			},
			kind: agentErrors.KindRateLimited,
		},
		{
			name: "认证参数缺失保留 InvalidInput 并带认证类型",
			call: func() error {
				return run(NewAPICallerTool(), map[string]interface{}{
					"url":  srv.URL,
					"auth": map[string]interface{}{"type": "bearer", "credentials": map[string]interface{}{}},
				})
			},
			kind:     agentErrors.KindInvalidInput,
			contains: []string{"bearer", "token"},
		},
		{
			name: "非法 URL 归 InvalidInput 且不泄漏 query 凭据",
			call: func() error {
				return run(NewWebScraperTool(), map[string]interface{}{"url": "http://a b/?key=SECRETKEY"})
			},
			kind:     agentErrors.KindInvalidInput,
			contains: []string{"invalid URL", "invalid character"},
			absent:   []string{"SECRETKEY"},
		},
		{
			name: "输入解析失败向模型说明原因",
			call: func() error {
				return run(NewFileReadTool(fileCfg(func(*FileToolConfig) {})), map[string]interface{}{"path": 42})
			},
			kind:     agentErrors.KindInvalidInput,
			contains: []string{"invalid input", "path"},
		},
		{
			name: "不支持的认证类型带类型名",
			call: func() error {
				return run(NewAPICallerTool(), map[string]interface{}{
					"url":  srv.URL,
					"auth": map[string]interface{}{"type": "kerberos"},
				})
			},
			kind:     agentErrors.KindInvalidInput,
			contains: []string{`"kerberos"`},
		},
		{
			name: "不支持的 HTTP 方法带方法名",
			call: func() error {
				return run(NewAPICallerTool(), map[string]interface{}{"url": srv.URL, "method": "TRACE"})
			},
			kind:     agentErrors.KindInvalidInput,
			contains: []string{`"TRACE"`},
		},

		{
			name: "API HTTP 错误带状态码、方法与脱敏 URL",
			call: func() error {
				return run(NewAPICallerTool(), map[string]interface{}{
					"url": srv.URL + "/v1?key=SECRETKEY", "method": "POST", "retry": map[string]interface{}{"max_attempts": 1},
				})
			},
			kind:     agentErrors.KindInternal,
			contains: []string{"418", "POST", srv.URL + "/v1"},
			absent:   []string{"SECRETKEY"},
		},
		{
			name: "网页抓取 HTTP 错误带状态码与脱敏 URL",
			call: func() error {
				return run(NewWebScraperTool(), map[string]interface{}{"url": srv.URL + "/page?token=SECRETKEY"})
			},
			kind:     agentErrors.KindInternal,
			contains: []string{"418", srv.URL + "/page"},
			absent:   []string{"SECRETKEY"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.call()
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
			for _, s := range tt.absent {
				if strings.Contains(err.Error(), s) || strings.Contains(agentErrors.PublicMessage(err), s) {
					t.Errorf("错误文本不应含 %q：%v", s, err)
				}
			}
		})
	}
}
