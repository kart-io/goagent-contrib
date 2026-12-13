package search

import (
	"context"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/kart-io/goagent/codec/json"
	agentErrors "github.com/kart-io/goagent/errors"
	coresearch "github.com/kart-io/goagent/tools/search"
)

const defaultBraveEndpoint = "https://api.search.brave.com/res/v1/web/search"

// BraveConfig configures a Brave Search API engine.
type BraveConfig struct {
	// APIKey is the Brave Search subscription token (required).
	APIKey string
	// BaseURL overrides the default endpoint (https://api.search.brave.com/res/v1/web/search).
	BaseURL string
	// Country restricts results to a 2-letter country code (e.g. "US").
	Country string
	// SearchLang sets the search language code (e.g. "en").
	SearchLang string
	// Freshness filters by recency (e.g. "pd", "pw", "pm", "py").
	Freshness string
	// HTTPClient overrides the default HTTP client (15s timeout).
	HTTPClient *http.Client
}

// BraveEngine implements coresearch.SearchEngine using the Brave Web Search API.
type BraveEngine struct {
	apiKey     string
	endpoint   string
	country    string
	searchLang string
	freshness  string
	client     *http.Client
}

var _ coresearch.SearchEngine = (*BraveEngine)(nil)

// NewBraveEngine creates a Brave Search API SearchEngine.
func NewBraveEngine(cfg BraveConfig) (*BraveEngine, error) {
	apiKey := strings.TrimSpace(cfg.APIKey)
	if apiKey == "" {
		return nil, agentErrors.New(agentErrors.KindInvalidConfig, "brave API key is required")
	}
	endpoint, err := validateBaseURL(cfg.BaseURL, defaultBraveEndpoint)
	if err != nil {
		return nil, err
	}
	return &BraveEngine{
		apiKey:     apiKey,
		endpoint:   endpoint,
		country:    strings.TrimSpace(cfg.Country),
		searchLang: strings.TrimSpace(cfg.SearchLang),
		freshness:  strings.TrimSpace(cfg.Freshness),
		client:     resolveHTTPClient(cfg.HTTPClient),
	}, nil
}

type braveResponse struct {
	Web struct {
		Results []struct {
			Title       string `json:"title"`
			URL         string `json:"url"`
			Description string `json:"description"`
			PageAge     string `json:"page_age"`
			Profile     struct {
				Name string `json:"name"`
			} `json:"profile"`
		} `json:"results"`
	} `json:"web"`
}

// Search queries Brave Search and maps results into coresearch.SearchResult.
func (e *BraveEngine) Search(ctx context.Context, query string, maxResults int) ([]coresearch.SearchResult, error) {
	q, empty, err := validateSearchArgs(ctx, query, maxResults)
	if err != nil {
		return nil, err
	}
	if empty {
		return []coresearch.SearchResult{}, nil
	}

	u, err := url.Parse(e.endpoint)
	if err != nil {
		return nil, agentErrors.Wrap(err, agentErrors.KindInvalidConfig, "parse brave endpoint failed")
	}
	params := u.Query()
	params.Set("q", q)
	// Brave API accepts count in [1, 20].
	count := maxResults
	if count > 20 {
		count = 20
	}
	params.Set("count", strconv.Itoa(count))
	if e.country != "" {
		params.Set("country", e.country)
	}
	if e.searchLang != "" {
		params.Set("search_lang", e.searchLang)
	}
	if e.freshness != "" {
		params.Set("freshness", e.freshness)
	}
	u.RawQuery = params.Encode()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, agentErrors.Wrap(err, agentErrors.KindInvalidConfig, "create brave request failed")
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("X-Subscription-Token", e.apiKey)

	respBody, err := doRequest(e.client, req, "brave")
	if err != nil {
		return nil, err
	}

	var parsed braveResponse
	if err := json.Unmarshal(respBody, &parsed); err != nil {
		return nil, agentErrors.Wrap(err, agentErrors.KindInternal, "decode brave response failed")
	}

	items := parsed.Web.Results
	out := make([]coresearch.SearchResult, 0, len(items))
	for i, item := range items {
		source := strings.TrimSpace(item.Profile.Name)
		if source == "" {
			source = hostFromURL(item.URL)
		}
		out = append(out, coresearch.SearchResult{
			Title:       item.Title,
			URL:         item.URL,
			Snippet:     item.Description,
			Source:      source,
			PublishDate: parseDateBestEffort(item.PageAge),
			Score:       rankScore(i, len(items)),
		})
	}
	return trimResults(out, maxResults), nil
}
