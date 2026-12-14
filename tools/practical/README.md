# tools/practical

`github.com/kart-io/goagent-contrib/tools/practical` 提供一组实现 `interfaces.Tool` 的通用工具：文件读写、文件管理、压缩、监控，HTTP API 调用和网页抓取。数据库查询工具在 [`tools/database`](../database)。

```bash
go get github.com/kart-io/goagent-contrib/tools/practical
```

## 工具一览

| 工具名 | 构造函数 | 操作 | 只读 | 输出不可信 |
| --- | --- | --- | --- | --- |
| `file_read` | `NewFileReadTool(config)` | `read`、`parse`、`info`、`analyze` | 是 | 否 |
| `file_write` | `NewFileWriteTool(config)` | `write`、`append` | 否 | 否 |
| `file_management` | `NewFileManagementTool(config)` | `delete`、`copy`、`move`、`list`、`search` | 否 | 否 |
| `file_compression` | `NewFileCompressionTool(config)` | `compress`、`decompress`（`gzip`、`zip`） | 否 | 否 |
| `file_watch` | `NewFileWatchTool(config)` | `watch` | 是 | 否 |
| `api_caller` | `NewAPICallerTool()` | `GET`、`POST`、`PUT`、`DELETE`、`PATCH` | 否 | 否 |
| `web_scraper` | `NewWebScraperTool()` | 抓取并提取标题、正文、链接、图片、元数据 | 是 | 是 |

后两列是工具通过 `Descriptor()` 声明的 `interfaces.ToolMetadata`，“否”表示没有声明。它们经 `tools.Dispatcher` 使用时生效，见[只读与不可信输出](#只读与不可信输出)。

`NewFileOperationsTool(basePath)` 已废弃，它把上面五个文件工具的操作合在一个工具里，新代码直接用专门的工具。

## 文件工具

五个文件工具共用 `FileToolConfig`，参数都是 `operation`、`path`，按操作再加 `content`、`destination`、`pattern` 和 `options`。完整的参数定义见各工具的 `ArgsSchema()`。

```go
package main

import (
	"context"
	"fmt"

	"github.com/kart-io/goagent-contrib/tools/practical"
	"github.com/kart-io/goagent/interfaces"
)

func main() {
	config := practical.DefaultFileToolConfig()
	config.BasePath = "/srv/agent-data"

	reader := practical.NewFileReadTool(config)
	output, err := reader.Execute(context.Background(), &interfaces.ToolInput{
		Args: map[string]interface{}{
			"operation": "read",
			"path":      "/srv/agent-data/notes.txt",
		},
	})
	if err != nil {
		fmt.Println("read failed:", err)
		return
	}
	fmt.Println(output.Result)
}
```

### 路径限制

每次操作前都会检查 `path`：

- 相对路径先按进程当前工作目录转成绝对路径，再做下面的检查。
- `ForbiddenPaths`：路径落在其中任一目录内就拒绝。默认是 `/etc`、`/sys`、`/proc`。
- `BasePath`：非空时，路径必须在这个目录内。默认为空，也就是不限制。
- `MaxFileSize`：只限制 `file_read` 的 `read` 操作，默认 100MB。`parse` 不受它限制；`info` 和 `analyze` 遇到超过上限的文件会跳过校验和与类型检测。

传 `nil` 等于用 `DefaultFileToolConfig()`。自己构造 `FileToolConfig` 时要设置 `MaxFileSize`，零值会让 `read` 把所有非空文件都当作超限拒绝；从 `DefaultFileToolConfig()` 出发再改字段更稳妥。

需要注意：

- 默认配置不设 `BasePath`，除 `ForbiddenPaths` 之外的路径都能访问。交给模型使用前应设置 `BasePath`。
- `AllowedPaths` 目前不参与检查，不能用它来限制访问范围。默认配置里它的值是 `/tmp`、`/var/tmp`，同样不起作用。
- 检查按路径字面进行，不解析符号链接；`BasePath` 内指向外部的符号链接可以被跟随。
- `copy`、`move` 的 `destination` 做同样的检查；`file_compression` 的 `destination` 不检查，zip 包内的条目路径也不检查，解压结果可能落在 `BasePath` 之外。

### file_watch

每秒检查一次文件的修改时间和大小，发现变化或文件被删除后返回，最长阻塞 30 秒。`options.follow` 为 `true` 时持续记录变化直到超时或 ctx 取消。超时和 ctx 取消都按成功返回，结果是已经记录到的变化，可能为空；超时的结果里 `info.timeout` 为 `true`。

## api_caller

发起 HTTP 请求，`url` 必填，只接受带主机名的 `http`、`https` 地址，其他地址不发请求、直接按输入错误返回。其余参数有 `method`、`headers`、`params`、`body`、`auth`、`retry`、`cache`、`follow_redirects`。参数定义里还有 `timeout`，但目前不生效，请求超时固定为 30 秒。

```go
caller := practical.NewAPICallerTool()
output, err := caller.Execute(ctx, &interfaces.ToolInput{
	Args: map[string]interface{}{
		"url":    "https://api.example.com/v1/items",
		"method": "GET",
		"params": map[string]interface{}{"page": 1},
		"auth": map[string]interface{}{
			"type":        "bearer",
			"credentials": map[string]interface{}{"token": token},
		},
	},
})
```

- 认证：`auth.type` 与 `auth.credentials` 的字段对应为 `basic`（`username`、`password`）、`bearer`（`token`）、`api_key`（`key`，另有 `location`、`name`）、`oauth2`（`access_token`，只是把它作为 Bearer 令牌发送，不做 OAuth 流程）。
- 限流：每个工具实例每分钟最多 100 次调用，超出返回 `KindRateLimited` 错误。
- 重试：网络错误和 5xx 响应会重试，对 `POST`、`PUT`、`DELETE`、`PATCH` 也一样，接口不幂等时可能重复提交。
- 缓存：`cache` 为 `true` 时缓存 GET 响应，每个实例最多 100 条，保留 5 分钟，满了先淘汰最早写入的；命中时结果里 `cached` 为 `true`。缓存键只由 `url` 和 `params` 组成，不区分 `headers` 和 `auth`，用不同凭据请求同一地址会拿到同一份缓存。命中的结果之间共用 `headers` 和 `body`，要修改先复制。

这个工具能发写请求，所以没有声明只读；它的输出也没有标为不可信。用它访问不受宿主控制的接口时，宿主需要自己决定如何对待返回内容。

## web_scraper

只发 GET 请求，只接受 `http` 和 `https` 地址，最多跟随 10 次重定向。`url` 必填；`selectors` 可以用 CSS 选择器指定 `title`、`content`、`links`、`images` 和自定义字段 `custom`；`extract_metadata` 默认 `true`；`max_content_length` 默认 10000。

```go
scraper := practical.NewWebScraperTool()
output, err := scraper.Execute(ctx, &interfaces.ToolInput{
	Args: map[string]interface{}{
		"url": "https://example.com/article",
		"selectors": map[string]interface{}{
			"content": "article",
		},
	},
})
```

工具本身不限制目标地址，也不拦截内网地址。要限制可抓取的范围，由宿主在授权环节对 `url` 做判断。

## 只读与不可信输出

`file_read`、`file_watch`、`web_scraper` 声明了 `ReadOnly`，`web_scraper` 另外声明了 `UntrustedOutput`。经 `tools.Dispatcher` 调用时：

- 只读工具在运行中断后恢复时会自动重跑；其余工具遇到已经开始但没有完成的调用不会重跑，而是交给宿主处理。
- 运行读到不可信输出之后会带上污点，此后调用非只读工具需要审批。抓过网页的运行再调用 `file_write`、`api_caller` 等工具就会走到这一步。污点记在 ctx 绑定的 `state.UnifiedState` 上，ctx 没有绑定时不记录，也就不会触发审批。
- `file_read` 没有声明 `UntrustedOutput`，读到的文件内容不会让运行带上污点，即使文件本身来自外部。
- 带污点的运行调用只读工具不需要审批，因此可以不经审批抓取任意地址。要防止数据被拼进地址带出去，在授权环节限制 `web_scraper` 的 `url`。
- 结果缓存中间件只缓存只读工具。不要给 `file_watch` 套结果缓存，否则缓存有效期内的调用都会拿到第一次监控的结果；`file_read` 需要读到最新内容时同样不要套。
