# tools/practical

`github.com/kart-io/goagent-contrib/tools/practical` 提供一组实现 `interfaces.Tool` 的通用工具：文件读写、文件管理、压缩、监控，HTTP API 调用和网页抓取。数据库查询工具在 [`tools/database`](../database)。

```bash
go get github.com/kart-io/goagent-contrib/tools/practical
```

## 工具一览

| 工具名 | 构造函数 | 操作 | 自报只读 | 自报输出不可信 |
| --- | --- | --- | --- | --- |
| `file_read` | `NewFileReadTool(config)` | `read`、`parse`、`info`、`analyze` | 是 | 否 |
| `file_write` | `NewFileWriteTool(config)` | `write`、`append` | 否 | 否 |
| `file_management` | `NewFileManagementTool(config)` | `delete`、`copy`、`move`、`list`、`search` | 否 | 否 |
| `file_compression` | `NewFileCompressionTool(config)` | `compress`、`decompress`（`gzip`、`zip`） | 否 | 否 |
| `file_watch` | `NewFileWatchTool(config)` | `watch` | 是 | 否 |
| `api_caller` | `NewAPICallerTool()` | `GET`、`POST`、`PUT`、`DELETE`、`PATCH` | 否 | 否 |
| `web_scraper` | `NewWebScraperTool()` | 抓取并提取标题、正文、链接、图片、元数据 | 是 | 是 |

后两列是工具通过 `Descriptor()` 声明的 `interfaces.ToolMetadata`，“否”表示没有声明。`tools.Dispatcher` 不直接采信自报的只读，须由宿主登记，见[只读声明需宿主确认](#只读声明需宿主确认)。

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

`path` 以及 `copy`、`move`、`file_compression` 的 `destination` 在操作前都按下面的规则检查：

- 相对路径以 `BasePath` 为基准；没有设 `BasePath` 时才以进程当前工作目录为基准。含 `..` 分段的路径一律拒绝。
- `BasePath`：非空时，路径必须在这个目录内。
- `AllowedPaths`：非空时，路径必须在其中某个目录内。它与 `BasePath` 同时设置时，两者都要满足。
- `ForbiddenPaths`：路径落在其中任一目录内就拒绝。默认是 `/etc`、`/sys`、`/proc`。

判断依据是符号链接解析后的真实位置，所以 `BasePath` 内指向外部的链接会被拒绝。目标不存在的链接、成环的链接，以及有多个名字的硬链接文件也会被拒绝。

`BasePath` 和 `AllowedPaths` 默认都为空，此时除 `ForbiddenPaths` 之外的路径都能访问，交给模型使用前至少应设置其中一个。检查与实际操作之间有时间差，如果有其他进程能在这个间隙改动目录内的链接，仍须靠操作系统权限或容器隔离。

传 `nil` 等于用 `DefaultFileToolConfig()`。

### 大小限制

- `MaxFileSize` 限制 `read` 能读取的文件大小，也限制一次解压写出的总字节数。默认 100MB，不大于 0 时按默认值。
- `parse` 不受它限制；`info` 和 `analyze` 遇到达到上限的文件会跳过校验和与类型检测。
- `MaxExtractEntries` 限制一次 zip 解压的条目数。默认 10000，不大于 0 时按默认值。

### 写入与解压

- `file_write` 的 `write`、压缩和解压都先写临时文件再改名，中途失败不会留下写了一半的目标文件。`append` 与 `copy` 直接写目标文件。
- `write` 的 `options.permissions` 是 `0` 到 `0777` 的八进制字符串，例如 `"0600"`，只在新建文件时使用，覆盖已有文件沿用原权限。
- `copy` 的目标与源是同一个文件时返回错误，包括经符号链接指向同一文件的情况。
- zip 内每个条目的落点都要通过上面的路径检查。条目是符号链接时，只还原指向解压目录内、且不含 `..` 的相对链接。

### file_watch

每秒检查一次文件的修改时间和大小，发现变化或文件被删除后返回，最长阻塞 30 秒。`options.follow` 为 `true` 时持续记录变化直到超时或 ctx 取消。超时和 ctx 取消都按成功返回，结果是已经记录到的变化，可能为空；超时的结果里 `info.timeout` 为 `true`。

## api_caller

发起 HTTP 请求，`url` 必填，只接受带主机名的 `http`、`https` 地址，其他地址不发请求、直接按输入错误返回。其余参数有 `method`、`headers`、`params`、`body`、`auth`、`retry`、`cache`、`follow_redirects`、`timeout`。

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
- 超时：`timeout` 是每次尝试的秒数，默认 30，负值返回错误。它不限制含重试的总时长，总时长用 `ctx` 控制。
- 重试：网络错误和 5xx 响应会重试，对 `POST`、`PUT`、`DELETE`、`PATCH` 也一样，接口不幂等时可能重复提交。`retry.max_attempts` 是含首次在内的总次数；`retry`、`timeout`、`follow_redirects` 都用默认值时最多请求 4 次。
- 重定向：默认跟随。`follow_redirects` 为 `false` 时原样返回 3xx 响应，目标地址在结果的 `headers` 里。
- 缓存：`cache` 为 `true` 时缓存 GET 响应，每个实例最多 100 条，保留 5 分钟，满了先淘汰最早写入的；命中时结果里 `cached` 为 `true`。缓存键由 `url`、`params`、`headers`、`auth` 和 `follow_redirects` 算出。命中的结果之间共用 `headers` 和 `body`，要修改先复制。

这个工具能发写请求，所以没有声明只读；它的输出也没有标为不可信。用它访问不受宿主控制的接口时，宿主需要自己决定如何对待返回内容。

## web_scraper

只发 GET 请求，只接受 `http` 和 `https` 地址，最多跟随 10 次重定向。`url` 必填；`selectors` 可以用 CSS 选择器指定 `title`、`content`、`links`、`images` 和自定义字段 `custom`；`extract_metadata` 默认 `true`；`max_content_length` 默认 10000，在 Go 代码里直接构造参数时须传 `float64`，传 `int` 会被忽略。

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

## 多个主体共用一个工具实例

- `api_caller` 与 `web_scraper` 不保存 Cookie：响应的 `Set-Cookie` 不会进入之后的调用，也不会进入重定向后的请求。需要登录态时由调用方在 `api_caller` 的 `headers` 中显式传入。
- `api_caller` 的响应缓存（`cache: true`）按 URL、查询参数、请求头和认证信息区分，不同主体不会读到彼此的响应。缓存键是摘要，不含凭据原文。

## 只读声明需宿主确认

本模块的 `file_read`、`file_watch`、`web_scraper` 自报只读，但 `tools.Dispatcher` 只认宿主登记的值。未登记时它们按非只读处理：污点上下文中的调用转人工审批，中断的调用不会自动重试。确认后在 `DispatchConfig.MetadataOverrides` 中登记：

```go
dispatcher, err := tools.NewDispatcher(registry, tools.DispatchConfig{
    MetadataOverrides: map[string]tools.MetadataOverride{
        "file_read":  {Danger: interfaces.DangerLow, ReadOnly: true},
        "file_watch": {Danger: interfaces.DangerLow, ReadOnly: true},
        // 覆盖是整体替换，漏掉 UntrustedOutput 会清除网页内容的不可信标记。
        "web_scraper": {Danger: interfaces.DangerLow, ReadOnly: true, UntrustedOutput: true},
    },
})
```

用 `builder` 装配裸工具时，同样的内容填在 `builder.Spec.ToolOverrides`。

登记与否的影响：

- 运行中断后恢复时，登记为只读的工具会自动重跑。其余工具遇到已经开始但没有完成的调用时，除非声明了持久策略，否则交给宿主处理。
- 读到不可信输出之后运行会带上污点，此后调用非只读工具需要审批。抓过网页的运行再调用 `file_write`、`api_caller` 等工具就会走到这一步。污点记在 ctx 绑定的 `state.UnifiedState` 上，ctx 没有绑定时不记录，也就不会触发审批。
- `web_scraper` 自报的 `UntrustedOutput` 不需要登记就生效，但登记的内容会整体替换自报值，所以上面的例子里要写上它。
- `file_read` 和 `api_caller` 没有声明 `UntrustedOutput`，读到的内容不会让运行带上污点，即使它来自外部。需要时在登记时加上。
- 带污点的运行调用只读工具不需要审批，因此登记 `web_scraper` 为只读后，它可以不经审批抓取任意地址。要防止数据被拼进地址带出去，在授权环节限制它的 `url`。

结果缓存中间件与上面的登记无关，它只缓存 `CachingConfig.ReadOnlyTools`（或 `WithReadOnlyTools`）列出的工具。不要把 `file_watch` 列进去，否则缓存有效期内的调用都会拿到第一次监控的结果；`file_read` 需要读到最新内容时同样不要列。
