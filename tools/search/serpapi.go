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

const (
	defaultSerpAPIEndpoint = "https://serpapi.com/search.json"
	defaultSerpAPIEngine   = "google"
)

// SerpAPIConfig configures a SerpAPI search engine.
type SerpAPIConfig struct {
	// APIKey is the SerpAPI key (required).
	APIKey string
	// BaseURL overrides the default endpoint (https://serpapi.com/search.json).
	BaseURL string
	// Engine selects the upstream search engine (default: "google", e.g. "bing", "duckduckgo").
	Engine string
	// HL sets the interface language (e.g. "en", "zh-cn").
	HL string
	// GL sets the country code (e.g. "us").
	GL string
	// HTTPClient overrides the default HTTP client (15s timeout).
	HTTPClient *http.Client
}

// SerpAPIEngine implements coresearch.SearchEngine using SerpAPI.
type SerpAPIEngine struct {
	apiKey   string
	endpoint string
	engine   string
	hl       string
	gl       string
	client   *http.Client
}

var _ coresearch.SearchEngine = (*SerpAPIEngine)(nil)

// NewSerpAPIEngine creates a SerpAPI-backed SearchEngine.
func NewSerpAPIEngine(cfg SerpAPIConfig) (*SerpAPIEngine, error) {
	apiKey := strings.TrimSpace(cfg.APIKey)
	if apiKey == "" {
		return nil, agentErrors.New(agentErrors.KindInvalidConfig, "serpapi API key is required")
	}
	endpoint, err := validateBaseURL(cfg.BaseURL, defaultSerpAPIEndpoint)
	if err != nil {
		return nil, err
	}
	engine := strings.TrimSpace(cfg.Engine)
	if engine == "" {
		engine = defaultSerpAPIEngine
	}
	return &SerpAPIEngine{
		apiKey:   apiKey,
		endpoint: endpoint,
		engine:   engine,
		hl:       strings.TrimSpace(cfg.HL),
		gl:       strings.TrimSpace(cfg.GL),
		client:   resolveHTTPClient(cfg.HTTPClient),
	}, nil
}

type serpAPIResponse struct {
	Error          string `json:"error"`
	OrganicResults []struct {
		Title   string `json:"title"`
		Link    string `json:"link"`
		Snippet string `json:"snippet"`
		Source  string `json:"source"`
		Date    string `json:"date"`
	} `json:"organic_results"`
}

// Search queries SerpAPI and maps organic_results into coresearch.SearchResult.
func (e *SerpAPIEngine) Search(ctx context.Context, query string, maxResults int) ([]coresearch.SearchResult, error) {
	q, empty, err := validateSearchArgs(ctx, query, maxResults)
	if err != nil {
		return nil, err
	}
	if empty {
		return []coresearch.SearchResult{}, nil
	}

	u, err := url.Parse(e.endpoint)
	if err != nil {
		return nil, agentErrors.Wrap(err, agentErrors.KindInvalidConfig, "parse serpapi endpoint failed")
	}
	params := u.Query()
	params.Set("engine", e.engine)
	params.Set("q", q)
	params.Set("num", strconv.Itoa(maxResults))
	params.Set("api_key", e.apiKey)
	if e.hl != "" {
		params.Set("hl", e.hl)
	}
	if e.gl != "" {
		params.Set("gl", e.gl)
	}
	u.RawQuery = params.Encode()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, agentErrors.Wrap(agentErrors.RedactURLError(err), agentErrors.KindInvalidConfig, "create serpapi request failed")
	}
	req.Header.Set("Accept", "application/json")

	respBody, err := doRequest(e.client, req, "serpapi")
	if err != nil {
		return nil, err
	}

	var parsed serpAPIResponse
	if err := json.Unmarshal(respBody, &parsed); err != nil {
		return nil, agentErrors.Wrap(err, agentErrors.KindInternal, "decode serpapi response failed")
	}
	if msg := strings.TrimSpace(parsed.Error); msg != "" {
		return nil, agentErrors.Newf(agentErrors.KindInternal, "serpapi error: %s", msg)
	}

	items := parsed.OrganicResults
	out := make([]coresearch.SearchResult, 0, len(items))
	for i, item := range items {
		source := strings.TrimSpace(item.Source)
		if source == "" {
			source = hostFromURL(item.Link)
		}
		out = append(out, coresearch.SearchResult{
			Title:       item.Title,
			URL:         item.Link,
			Snippet:     item.Snippet,
			Source:      source,
			PublishDate: parseDateBestEffort(item.Date),
			Score:       rankScore(i, len(items)),
		})
	}
	return trimResults(out, maxResults), nil
}
