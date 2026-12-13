# tools/search

`github.com/kart-io/goagent-contrib/tools/search` 为 GoAgent 核心包 `github.com/kart-io/goagent/tools/search` 提供生产可用的 `SearchEngine` 实现，零额外第三方依赖（仅依赖标准库 `net/http` 与 GoAgent 内核）。

## 内置搜索引擎

| 引擎 | 构造函数 | 认证方式 | 备注 |
| --- | --- | --- | --- |
| Tavily | `NewTavilyEngine(TavilyConfig{...})` | `Authorization: Bearer <APIKey>` | 面向 AI Agent 优化，原生返回 `score` 与 `content` |
| Brave Search | `NewBraveEngine(BraveConfig{...})` | `X-Subscription-Token: <APIKey>` | Web 搜索 API，支持 `Country`/`SearchLang`/`Freshness` |
| SerpAPI | `NewSerpAPIEngine(SerpAPIConfig{...})` | `api_key` 查询参数（错误自动脱敏） | 支持多上游引擎（`google`、`bing`、`duckduckgo` 等） |
| SearXNG | `NewSearXNGEngine(SearXNGConfig{...})` | 可选自定义 `Headers`（适配反代鉴权） | 自托管元搜索引擎，需在 `settings.yml` 的 `search.formats` 中开启 `json` |

## 使用示例

```go
package main

import (
	"os"

	contribsearch "github.com/kart-io/goagent-contrib/tools/search"
	coresearch "github.com/kart-io/goagent/tools/search"
)

func buildSearchTool() (*coresearch.SearchTool, error) {
	tavily, err := contribsearch.NewTavilyEngine(contribsearch.TavilyConfig{
		APIKey:      os.Getenv("TAVILY_API_KEY"),
		SearchDepth: "basic",
	})
	if err != nil {
		return nil, err
	}

	brave, err := contribsearch.NewBraveEngine(contribsearch.BraveConfig{
		APIKey: os.Getenv("BRAVE_API_KEY"),
	})
	if err != nil {
		return nil, err
	}

	// 可单独注入，也可使用核心聚合器并发查询并去重排序
	engine := coresearch.NewAggregatedSearchEngine(tavily, brave)
	return coresearch.NewSearchTool(engine), nil
}
```
