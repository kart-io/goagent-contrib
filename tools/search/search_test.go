package search

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/kart-io/goagent/codec/json"
	agentErrors "github.com/kart-io/goagent/errors"
	"github.com/kart-io/goagent/interfaces"
	coresearch "github.com/kart-io/goagent/tools/search"
)

func TestTavilyEngine_SearchSuccess(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			t.Errorf("expected POST, got %s", r.Method)
		}
		if got := r.Header.Get("Authorization"); got != "Bearer tvly-secret" {
			t.Errorf("unexpected auth header: %q", got)
		}
		raw, err := io.ReadAll(r.Body)
		if err != nil {
			t.Fatalf("read request body: %v", err)
		}
		var req tavilyRequest
		if err := json.Unmarshal(raw, &req); err != nil {
			t.Fatalf("decode request: %v", err)
		}
		if req.Query != "goagent" || req.MaxResults != 2 || req.SearchDepth != "advanced" || req.Topic != "news" {
			t.Fatalf("unexpected request payload: %+v", req)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"results": [
				{
					"title": "GoAgent Kernel",
					"url": "https://github.com/kart-io/goagent",
					"content": "Go Agent execution kernel",
					"score": 0.92,
					"published_date": "2026-10-01T12:00:00Z"
				},
				{
					"title": "Extra Result",
					"url": "https://example.org/docs",
					"content": "Second item",
					"score": 0.75,
					"published_date": "2026-09-15"
				},
				{
					"title": "Trimmed Result",
					"url": "https://example.net/third",
					"content": "Should be trimmed",
					"score": 0.50
				}
			]
		}`))
	}))
	defer srv.Close()

	engine, err := NewTavilyEngine(TavilyConfig{
		APIKey:      "tvly-secret",
		BaseURL:     srv.URL,
		SearchDepth: "advanced",
		Topic:       "news",
		HTTPClient:  srv.Client(),
	})
	if err != nil {
		t.Fatalf("NewTavilyEngine: %v", err)
	}

	results, err := engine.Search(context.Background(), " goagent ", 2)
	if err != nil {
		t.Fatalf("Search: %v", err)
	}
	if len(results) != 2 {
		t.Fatalf("expected 2 results, got %d", len(results))
	}
	if results[0].Title != "GoAgent Kernel" || results[0].Source != "github.com" || results[0].Score != 0.92 {
		t.Fatalf("unexpected first result: %+v", results[0])
	}
	if results[0].PublishDate.Year() != 2026 || results[0].PublishDate.Month() != time.October {
		t.Fatalf("unexpected publish date: %v", results[0].PublishDate)
	}
	if results[1].PublishDate.Year() != 2026 || results[1].PublishDate.Month() != time.September {
		t.Fatalf("unexpected second publish date: %v", results[1].PublishDate)
	}
}

func TestBraveEngine_SearchSuccess(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Errorf("expected GET, got %s", r.Method)
		}
		if got := r.Header.Get("X-Subscription-Token"); got != "brave-token" {
			t.Errorf("unexpected token header: %q", got)
		}
		q := r.URL.Query()
		if q.Get("q") != "golang" || q.Get("count") != "3" || q.Get("country") != "US" || q.Get("search_lang") != "en" || q.Get("freshness") != "pw" {
			t.Fatalf("unexpected query params: %v", q)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"web": {
				"results": [
					{
						"title": "The Go Programming Language",
						"url": "https://go.dev/",
						"description": "Build simple, secure, scalable systems with Go.",
						"page_age": "2026-11-01T08:30:00",
						"profile": {"name": "Go"}
					},
					{
						"title": "Go Packages",
						"url": "https://pkg.go.dev/",
						"description": "Package discovery"
					}
				]
			}
		}`))
	}))
	defer srv.Close()

	engine, err := NewBraveEngine(BraveConfig{
		APIKey:     "brave-token",
		BaseURL:    srv.URL,
		Country:    "US",
		SearchLang: "en",
		Freshness:  "pw",
		HTTPClient: srv.Client(),
	})
	if err != nil {
		t.Fatalf("NewBraveEngine: %v", err)
	}

	results, err := engine.Search(context.Background(), "golang", 3)
	if err != nil {
		t.Fatalf("Search: %v", err)
	}
	if len(results) != 2 {
		t.Fatalf("expected 2 results, got %d", len(results))
	}
	if results[0].Source != "Go" || results[1].Source != "pkg.go.dev" {
		t.Fatalf("unexpected sources: %+v", results)
	}
	if results[0].Score <= results[1].Score || results[1].Score <= 0 {
		t.Fatalf("expected descending positive rank scores, got %f and %f", results[0].Score, results[1].Score)
	}
}

func TestSerpAPIEngine_SearchAndRedaction(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if q.Get("engine") != "google" || q.Get("q") != "goagent" || q.Get("num") != "2" || q.Get("api_key") != "serp-secret-key" || q.Get("hl") != "en" || q.Get("gl") != "us" {
			t.Fatalf("unexpected query params: %v", q)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"organic_results": [
				{
					"title": "GoAgent Repo",
					"link": "https://github.com/kart-io/goagent",
					"snippet": "Execution kernel",
					"source": "GitHub",
					"date": "Oct 12, 2026"
				}
			]
		}`))
	}))
	defer srv.Close()

	engine, err := NewSerpAPIEngine(SerpAPIConfig{
		APIKey:     "serp-secret-key",
		BaseURL:    srv.URL,
		HL:         "en",
		GL:         "us",
		HTTPClient: srv.Client(),
	})
	if err != nil {
		t.Fatalf("NewSerpAPIEngine: %v", err)
	}

	results, err := engine.Search(context.Background(), "goagent", 2)
	if err != nil {
		t.Fatalf("Search: %v", err)
	}
	if len(results) != 1 || results[0].Source != "GitHub" || results[0].URL != "https://github.com/kart-io/goagent" {
		t.Fatalf("unexpected results: %+v", results)
	}

	// Verify api_key is redacted when transport returns a *url.Error.
	closedSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	closedURL := closedSrv.URL
	closedSrv.Close()

	failingEngine, err := NewSerpAPIEngine(SerpAPIConfig{
		APIKey:  "super-secret-api-key-12345",
		BaseURL: closedURL,
	})
	if err != nil {
		t.Fatalf("NewSerpAPIEngine: %v", err)
	}
	_, err = failingEngine.Search(context.Background(), "goagent", 2)
	if err == nil {
		t.Fatal("expected transport error")
	}
	if strings.Contains(err.Error(), "super-secret-api-key-12345") {
		t.Fatalf("expected api_key to be redacted from error, got: %v", err)
	}
	if !agentErrors.IsKind(err, agentErrors.KindUnavailable) {
		t.Fatalf("expected KindUnavailable, got %v", agentErrors.KindOf(err))
	}
}

func TestStatusCodeMapping(t *testing.T) {
	cases := []struct {
		status int
		want   agentErrors.Kind
	}{
		{http.StatusBadRequest, agentErrors.KindInvalidInput},
		{http.StatusUnauthorized, agentErrors.KindPermissionDenied},
		{http.StatusForbidden, agentErrors.KindPermissionDenied},
		{http.StatusTooManyRequests, agentErrors.KindRateLimited},
		{http.StatusGatewayTimeout, agentErrors.KindTimeout},
		{http.StatusInternalServerError, agentErrors.KindUnavailable},
	}

	for _, tc := range cases {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(tc.status)
			_, _ = w.Write([]byte(`{"error":"boom"}`))
		}))
		engine, err := NewTavilyEngine(TavilyConfig{
			APIKey:     "k",
			BaseURL:    srv.URL,
			HTTPClient: srv.Client(),
		})
		if err != nil {
			srv.Close()
			t.Fatalf("NewTavilyEngine: %v", err)
		}
		_, err = engine.Search(context.Background(), "test", 3)
		srv.Close()
		if err == nil {
			t.Fatalf("expected error for HTTP %d", tc.status)
		}
		if !agentErrors.IsKind(err, tc.want) {
			t.Fatalf("HTTP %d: want kind %v, got %v (err=%v)", tc.status, tc.want, agentErrors.KindOf(err), err)
		}
	}
}

func TestConfigValidationAndEmptyArgs(t *testing.T) {
	if _, err := NewTavilyEngine(TavilyConfig{}); !agentErrors.IsKind(err, agentErrors.KindInvalidConfig) {
		t.Fatalf("expected KindInvalidConfig for missing Tavily APIKey, got %v", err)
	}
	if _, err := NewBraveEngine(BraveConfig{APIKey: "k", BaseURL: "://bad"}); !agentErrors.IsKind(err, agentErrors.KindInvalidConfig) {
		t.Fatalf("expected KindInvalidConfig for invalid Brave BaseURL, got %v", err)
	}
	if _, err := NewSerpAPIEngine(SerpAPIConfig{}); !agentErrors.IsKind(err, agentErrors.KindInvalidConfig) {
		t.Fatalf("expected KindInvalidConfig for missing SerpAPI APIKey, got %v", err)
	}

	engine, err := NewTavilyEngine(TavilyConfig{APIKey: "k"})
	if err != nil {
		t.Fatalf("NewTavilyEngine: %v", err)
	}
	if _, err := engine.Search(context.Background(), "   ", 5); !agentErrors.IsKind(err, agentErrors.KindInvalidInput) {
		t.Fatalf("expected KindInvalidInput for blank query, got %v", err)
	}
	res, err := engine.Search(context.Background(), "golang", 0)
	if err != nil || len(res) != 0 {
		t.Fatalf("expected empty slice for maxResults=0, got res=%v err=%v", res, err)
	}
}

func TestIntegrationWithCoreSearchToolAndAggregator(t *testing.T) {
	tavilySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"results":[{"title":"Shared","url":"https://example.com/1","content":"from tavily","score":0.9}]}`))
	}))
	defer tavilySrv.Close()

	braveSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"web":{"results":[{"title":"Shared","url":"https://example.com/1","description":"from brave"},{"title":"Brave Only","url":"https://example.com/2","description":"second"}]}}`))
	}))
	defer braveSrv.Close()

	tavily, err := NewTavilyEngine(TavilyConfig{APIKey: "k1", BaseURL: tavilySrv.URL, HTTPClient: tavilySrv.Client()})
	if err != nil {
		t.Fatalf("NewTavilyEngine: %v", err)
	}
	brave, err := NewBraveEngine(BraveConfig{APIKey: "k2", BaseURL: braveSrv.URL, HTTPClient: braveSrv.Client()})
	if err != nil {
		t.Fatalf("NewBraveEngine: %v", err)
	}

	agg := coresearch.NewAggregatedSearchEngine(tavily, brave)
	tool := coresearch.NewSearchTool(agg)

	out, err := tool.Invoke(context.Background(), &interfaces.ToolInput{
		Args: map[string]interface{}{
			"query":       "goagent",
			"max_results": float64(5),
		},
	})
	if err != nil {
		t.Fatalf("tool.Invoke: %v", err)
	}
	if !out.Success {
		t.Fatalf("expected success output, got %+v", out)
	}
	results, ok := out.Result.([]coresearch.SearchResult)
	if !ok || len(results) != 2 {
		t.Fatalf("expected 2 deduplicated results, got %+v", out.Result)
	}
}

func TestSearXNGEngine_SearchSuccessAndConfig(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Errorf("expected GET, got %s", r.Method)
		}
		if r.URL.Path != "/searx/search" {
			t.Errorf("expected path /searx/search, got %s", r.URL.Path)
		}
		if got := r.Header.Get("X-Proxy-Token"); got != "proxy-secret" {
			t.Errorf("unexpected custom header: %q", got)
		}
		q := r.URL.Query()
		if q.Get("q") != "goagent" || q.Get("format") != "json" ||
			q.Get("categories") != "general,it" || q.Get("engines") != "google,duckduckgo" ||
			q.Get("language") != "zh-CN" || q.Get("time_range") != "month" || q.Get("safesearch") != "1" {
			t.Fatalf("unexpected query params: %v", q)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"results": [
				{
					"title": "GoAgent Docs",
					"url": "https://github.com/kart-io/goagent",
					"content": "GoAgent kernel documentation",
					"engine": "google",
					"score": 1.75,
					"publishedDate": "2026-10-15T09:00:00Z"
				},
				{
					"title": "Fallback Source & Score",
					"url": "https://example.org/post",
					"content": "Second item",
					"pubdate": "2026-10-01"
				},
				{
					"title": "Trimmed",
					"url": "https://example.net/3",
					"content": "Should be trimmed"
				}
			]
		}`))
	}))
	defer srv.Close()

	safe := 1
	engine, err := NewSearXNGEngine(SearXNGConfig{
		BaseURL:    srv.URL + "/searx",
		Categories: []string{"general", " it "},
		Engines:    []string{"google", "duckduckgo"},
		Language:   "zh-CN",
		TimeRange:  "month",
		SafeSearch: &safe,
		Headers:    map[string]string{"X-Proxy-Token": "proxy-secret"},
		HTTPClient: srv.Client(),
	})
	if err != nil {
		t.Fatalf("NewSearXNGEngine: %v", err)
	}

	results, err := engine.Search(context.Background(), "goagent", 2)
	if err != nil {
		t.Fatalf("Search: %v", err)
	}
	if len(results) != 2 {
		t.Fatalf("expected 2 results, got %d", len(results))
	}
	if results[0].Source != "google" || results[0].Score != 1.75 || results[0].PublishDate.Year() != 2026 {
		t.Fatalf("unexpected first result: %+v", results[0])
	}
	if results[1].Source != "example.org" || results[1].Score <= 0 || results[1].PublishDate.Day() != 1 {
		t.Fatalf("unexpected second result: %+v", results[1])
	}

	// Config validation: missing BaseURL and invalid SafeSearch.
	if _, err := NewSearXNGEngine(SearXNGConfig{}); !agentErrors.IsKind(err, agentErrors.KindInvalidConfig) {
		t.Fatalf("expected KindInvalidConfig for empty BaseURL, got %v", err)
	}
	badSafe := 3
	if _, err := NewSearXNGEngine(SearXNGConfig{BaseURL: srv.URL, SafeSearch: &badSafe}); !agentErrors.IsKind(err, agentErrors.KindInvalidConfig) {
		t.Fatalf("expected KindInvalidConfig for invalid SafeSearch, got %v", err)
	}
	// Endpoint already ending with /search should not double-append.
	e2, err := NewSearXNGEngine(SearXNGConfig{BaseURL: srv.URL + "/searx/search"})
	if err != nil {
		t.Fatalf("NewSearXNGEngine with /search suffix: %v", err)
	}
	if !strings.HasSuffix(e2.endpoint, "/searx/search") || strings.Contains(e2.endpoint, "/search/search") {
		t.Fatalf("unexpected normalized endpoint: %s", e2.endpoint)
	}
}

func TestSearXNGEngine_InfoboxFallback(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"results": [],
			"infoboxes": [
				{
					"infobox": "Go (programming language)",
					"id": "https://en.wikipedia.org/wiki/Go_(programming_language)",
					"content": "Go is a statically typed, compiled language.",
					"engine": "wikipedia"
				}
			]
		}`))
	}))
	defer srv.Close()

	engine, err := NewSearXNGEngine(SearXNGConfig{
		BaseURL:    srv.URL,
		HTTPClient: srv.Client(),
	})
	if err != nil {
		t.Fatalf("NewSearXNGEngine: %v", err)
	}
	results, err := engine.Search(context.Background(), "golang", 5)
	if err != nil {
		t.Fatalf("Search: %v", err)
	}
	if len(results) != 1 || results[0].Title != "Go (programming language)" || results[0].Source != "wikipedia" {
		t.Fatalf("unexpected infobox fallback result: %+v", results)
	}
}
