package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"os"
	"strings"
	"time"

	contribsearch "github.com/kart-io/goagent-contrib/tools/search"
	"github.com/kart-io/goagent/interfaces"
	coresearch "github.com/kart-io/goagent/tools/search"
)

func main() {
	defaultURL := os.Getenv("GOAGENT_SEARXNG_URL")
	if defaultURL == "" {
		defaultURL = "http://127.0.0.1:18080"
	}

	baseURL := flag.String("url", defaultURL, "SearXNG instance base URL")
	query := flag.String("q", "golang context cancel", "Search query")
	enginesRaw := flag.String("engines", "stackoverflow,wikipedia", "Comma-separated SearXNG engines (empty for instance default)")
	maxResults := flag.Int("n", 5, "Maximum number of results")
	timeout := flag.Duration("timeout", 20*time.Second, "Search timeout")
	flag.Parse()

	var engines []string
	if strings.TrimSpace(*enginesRaw) != "" {
		engines = strings.Split(*enginesRaw, ",")
	}

	engine, err := contribsearch.NewSearXNGEngine(contribsearch.SearXNGConfig{
		BaseURL: *baseURL,
		Engines: engines,
	})
	if err != nil {
		log.Fatalf("create SearXNG engine: %v", err)
	}

	tool := coresearch.NewSearchTool(engine)
	meta := interfaces.DescribeTool(tool)
	fmt.Printf("Tool: %s (read_only=%v, untrusted_output=%v)\n", tool.Name(), meta.ReadOnly, meta.UntrustedOutput)
	fmt.Printf("SearXNG: %s | Query: %q | MaxResults: %d\n\n", *baseURL, *query, *maxResults)

	ctx, cancel := context.WithTimeout(context.Background(), *timeout)
	defer cancel()

	out, err := tool.Invoke(ctx, &interfaces.ToolInput{
		Args: map[string]interface{}{
			"query":       *query,
			"max_results": float64(*maxResults),
		},
	})
	if err != nil {
		log.Fatalf("search invoke failed: %v", err)
	}
	if !out.Success {
		log.Fatalf("search failed: %s", out.Error)
	}

	results, ok := out.Result.([]coresearch.SearchResult)
	if !ok {
		log.Fatalf("unexpected result type: %T", out.Result)
	}
	if len(results) == 0 {
		fmt.Println("No results returned.")
		return
	}

	for i, r := range results {
		fmt.Printf("%d. %s\n", i+1, r.Title)
		fmt.Printf("   URL:    %s\n", r.URL)
		fmt.Printf("   Source: %s | Score: %.2f\n", r.Source, r.Score)
		if snippet := strings.TrimSpace(r.Snippet); snippet != "" {
			if runes := []rune(snippet); len(runes) > 160 {
				snippet = string(runes[:160]) + "..."
			}
			fmt.Printf("   Snippet: %s\n", snippet)
		}
		fmt.Println()
	}
}
