package search

import (
	"bytes"
	"context"
	"net/http"
	"strings"

	"github.com/kart-io/goagent/codec/json"
	agentErrors "github.com/kart-io/goagent/errors"
	coresearch "github.com/kart-io/goagent/tools/search"
)

const defaultTavilyEndpoint = "https://api.tavily.com/search"

// TavilyConfig configures a Tavily Search API engine.
type TavilyConfig struct {
	// APIKey is the Tavily API key (required).
	APIKey string
	// BaseURL overrides the default endpoint (https://api.tavily.com/search).
	BaseURL string
	// SearchDepth controls depth: "basic" (default) or "advanced".
	SearchDepth string
	// Topic controls category: "general" (default) or "news".
	Topic string
	// IncludeDomains restricts results to the listed domains.
	IncludeDomains []string
	// ExcludeDomains excludes results from the listed domains.
	ExcludeDomains []string
	// HTTPClient overrides the default HTTP client (15s timeout).
	HTTPClient *http.Client
}

// TavilyEngine implements coresearch.SearchEngine using the Tavily Search API.
type TavilyEngine struct {
	apiKey         string
	endpoint       string
	searchDepth    string
	topic          string
	includeDomains []string
	excludeDomains []string
	client         *http.Client
}

var _ coresearch.SearchEngine = (*TavilyEngine)(nil)

// NewTavilyEngine creates a Tavily-backed SearchEngine.
func NewTavilyEngine(cfg TavilyConfig) (*TavilyEngine, error) {
	apiKey := strings.TrimSpace(cfg.APIKey)
	if apiKey == "" {
		return nil, agentErrors.New(agentErrors.KindInvalidConfig, "tavily API key is required")
	}
	endpoint, err := validateBaseURL(cfg.BaseURL, defaultTavilyEndpoint)
	if err != nil {
		return nil, err
	}
	return &TavilyEngine{
		apiKey:         apiKey,
		endpoint:       endpoint,
		searchDepth:    strings.TrimSpace(cfg.SearchDepth),
		topic:          strings.TrimSpace(cfg.Topic),
		includeDomains: append([]string(nil), cfg.IncludeDomains...),
		excludeDomains: append([]string(nil), cfg.ExcludeDomains...),
		client:         resolveHTTPClient(cfg.HTTPClient),
	}, nil
}

type tavilyRequest struct {
	Query          string   `json:"query"`
	MaxResults     int      `json:"max_results"`
	SearchDepth    string   `json:"search_depth,omitempty"`
	Topic          string   `json:"topic,omitempty"`
	IncludeDomains []string `json:"include_domains,omitempty"`
	ExcludeDomains []string `json:"exclude_domains,omitempty"`
}

type tavilyResponse struct {
	Results []struct {
		Title         string  `json:"title"`
		URL           string  `json:"url"`
		Content       string  `json:"content"`
		Score         float64 `json:"score"`
		PublishedDate string  `json:"published_date"`
	} `json:"results"`
}

// Search queries Tavily and maps results into coresearch.SearchResult.
func (e *TavilyEngine) Search(ctx context.Context, query string, maxResults int) ([]coresearch.SearchResult, error) {
	q, empty, err := validateSearchArgs(ctx, query, maxResults)
	if err != nil {
		return nil, err
	}
	if empty {
		return []coresearch.SearchResult{}, nil
	}

	payload := tavilyRequest{
		Query:          q,
		MaxResults:     maxResults,
		SearchDepth:    e.searchDepth,
		Topic:          e.topic,
		IncludeDomains: e.includeDomains,
		ExcludeDomains: e.excludeDomains,
	}
	rawBody, err := json.Marshal(payload)
	if err != nil {
		return nil, agentErrors.Wrap(err, agentErrors.KindInternal, "marshal tavily request failed")
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, e.endpoint, bytes.NewReader(rawBody))
	if err != nil {
		return nil, agentErrors.Wrap(err, agentErrors.KindInvalidConfig, "create tavily request failed")
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Authorization", "Bearer "+e.apiKey)

	respBody, err := doRequest(e.client, req, "tavily")
	if err != nil {
		return nil, err
	}

	var parsed tavilyResponse
	if err := json.Unmarshal(respBody, &parsed); err != nil {
		return nil, agentErrors.Wrap(err, agentErrors.KindInternal, "decode tavily response failed")
	}

	out := make([]coresearch.SearchResult, 0, len(parsed.Results))
	for i, item := range parsed.Results {
		score := item.Score
		if score == 0 {
			score = rankScore(i, len(parsed.Results))
		}
		out = append(out, coresearch.SearchResult{
			Title:       item.Title,
			URL:         item.URL,
			Snippet:     item.Content,
			Source:      hostFromURL(item.URL),
			PublishDate: parseDateBestEffort(item.PublishedDate),
			Score:       score,
		})
	}
	return trimResults(out, maxResults), nil
}
