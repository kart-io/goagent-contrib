package search

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/kart-io/goagent/interfaces"
	coresearch "github.com/kart-io/goagent/tools/search"
)

// TestSearXNGEngine_Live runs against a real SearXNG instance when
// GOAGENT_SEARXNG_URL is set (e.g. http://127.0.0.1:18080).
// Optional GOAGENT_SEARXNG_ENGINES overrides the upstream engines (default:
// "stackoverflow,wikipedia").
func TestSearXNGEngine_Live(t *testing.T) {
	baseURL := strings.TrimSpace(os.Getenv("GOAGENT_SEARXNG_URL"))
	if baseURL == "" {
		t.Skip("set GOAGENT_SEARXNG_URL to run live SearXNG integration test")
	}

	engines := []string{"stackoverflow", "wikipedia"}
	if raw := strings.TrimSpace(os.Getenv("GOAGENT_SEARXNG_ENGINES")); raw != "" {
		engines = strings.Split(raw, ",")
	}

	engine, err := NewSearXNGEngine(SearXNGConfig{
		BaseURL: baseURL,
		Engines: engines,
	})
	if err != nil {
		t.Fatalf("NewSearXNGEngine: %v", err)
	}

	tool := coresearch.NewSearchTool(engine)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	out, err := tool.Invoke(ctx, &interfaces.ToolInput{
		Args: map[string]interface{}{
			"query":       "golang",
			"max_results": float64(5),
		},
	})
	if err != nil {
		t.Fatalf("tool.Invoke failed: %v", err)
	}
	if !out.Success {
		t.Fatalf("expected successful tool output, got %+v", out)
	}
	results, ok := out.Result.([]coresearch.SearchResult)
	if !ok {
		t.Fatalf("expected []coresearch.SearchResult, got %T", out.Result)
	}
	if len(results) == 0 {
		t.Fatal("expected at least 1 search result from live SearXNG instance")
	}
	for i, r := range results {
		if r.Title == "" || r.URL == "" {
			t.Errorf("result[%d] missing title or url: %+v", i, r)
		}
		t.Logf("[%d] (%s, score=%.2f) %s -> %s", i+1, r.Source, r.Score, r.Title, r.URL)
	}
}
