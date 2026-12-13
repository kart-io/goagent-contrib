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

// SearXNGConfig configures a self-hosted SearXNG JSON API engine.
//
// Note: the target SearXNG instance must enable "json" under search.formats in
// its settings.yml.
type SearXNGConfig struct {
	// BaseURL is the SearXNG instance URL (required), e.g.
	// "https://searx.example.com" or "https://searx.example.com/search".
	BaseURL string
	// Categories restricts search categories (e.g. "general", "it", "news").
	Categories []string
	// Engines restricts upstream engines (e.g. "google", "bing", "duckduckgo").
	Engines []string
	// Language sets the query language (e.g. "en", "zh-CN").
	Language string
	// TimeRange restricts recency: "day", "month", or "year".
	TimeRange string
	// SafeSearch sets safe-search level (0=off, 1=moderate, 2=strict).
	SafeSearch *int
	// Headers specifies optional extra HTTP headers (e.g. reverse-proxy auth).
	Headers map[string]string
	// HTTPClient overrides the default HTTP client (15s timeout).
	HTTPClient *http.Client
}

// SearXNGEngine implements coresearch.SearchEngine using a SearXNG instance.
type SearXNGEngine struct {
	endpoint   string
	categories string
	engines    string
	language   string
	timeRange  string
	safeSearch *int
	headers    map[string]string
	client     *http.Client
}

var _ coresearch.SearchEngine = (*SearXNGEngine)(nil)

// NewSearXNGEngine creates a SearXNG-backed SearchEngine.
func NewSearXNGEngine(cfg SearXNGConfig) (*SearXNGEngine, error) {
	rawBase := strings.TrimSpace(cfg.BaseURL)
	if rawBase == "" {
		return nil, agentErrors.New(agentErrors.KindInvalidConfig, "searxng base URL is required")
	}
	base, err := validateBaseURL(rawBase, "")
	if err != nil {
		return nil, err
	}
	endpoint, err := normalizeSearXNGEndpoint(base)
	if err != nil {
		return nil, err
	}

	var safeSearch *int
	if cfg.SafeSearch != nil {
		v := *cfg.SafeSearch
		if v < 0 || v > 2 {
			return nil, agentErrors.New(agentErrors.KindInvalidConfig, "searxng safe_search must be 0, 1, or 2")
		}
		safeSearch = &v
	}

	var headers map[string]string
	if len(cfg.Headers) > 0 {
		headers = make(map[string]string, len(cfg.Headers))
		for k, v := range cfg.Headers {
			headers[k] = v
		}
	}

	return &SearXNGEngine{
		endpoint:   endpoint,
		categories: joinTrimmed(cfg.Categories),
		engines:    joinTrimmed(cfg.Engines),
		language:   strings.TrimSpace(cfg.Language),
		timeRange:  strings.TrimSpace(cfg.TimeRange),
		safeSearch: safeSearch,
		headers:    headers,
		client:     resolveHTTPClient(cfg.HTTPClient),
	}, nil
}

func normalizeSearXNGEndpoint(raw string) (string, error) {
	u, err := url.Parse(raw)
	if err != nil {
		return "", agentErrors.New(agentErrors.KindInvalidConfig, "invalid searxng base URL")
	}
	trimmedPath := strings.TrimRight(u.Path, "/")
	if !strings.HasSuffix(trimmedPath, "/search") {
		u.Path = trimmedPath + "/search"
	} else {
		u.Path = trimmedPath
	}
	return u.String(), nil
}

func joinTrimmed(items []string) string {
	cleaned := make([]string, 0, len(items))
	for _, s := range items {
		if t := strings.TrimSpace(s); t != "" {
			cleaned = append(cleaned, t)
		}
	}
	return strings.Join(cleaned, ",")
}

type searXNGResponse struct {
	Results []struct {
		Title         string  `json:"title"`
		URL           string  `json:"url"`
		Content       string  `json:"content"`
		Engine        string  `json:"engine"`
		Score         float64 `json:"score"`
		PublishedDate string  `json:"publishedDate"`
		PubDate       string  `json:"pubdate"`
	} `json:"results"`
	Infoboxes []struct {
		Infobox string `json:"infobox"`
		ID      string `json:"id"`
		Content string `json:"content"`
		Engine  string `json:"engine"`
		URLs    []struct {
			Title string `json:"title"`
			URL   string `json:"url"`
		} `json:"urls"`
	} `json:"infoboxes"`
}

// Search queries SearXNG JSON API and maps results into coresearch.SearchResult.
func (e *SearXNGEngine) Search(ctx context.Context, query string, maxResults int) ([]coresearch.SearchResult, error) {
	q, empty, err := validateSearchArgs(ctx, query, maxResults)
	if err != nil {
		return nil, err
	}
	if empty {
		return []coresearch.SearchResult{}, nil
	}

	u, err := url.Parse(e.endpoint)
	if err != nil {
		return nil, agentErrors.Wrap(err, agentErrors.KindInvalidConfig, "parse searxng endpoint failed")
	}
	params := u.Query()
	params.Set("q", q)
	params.Set("format", "json")
	if e.categories != "" {
		params.Set("categories", e.categories)
	}
	if e.engines != "" {
		params.Set("engines", e.engines)
	}
	if e.language != "" {
		params.Set("language", e.language)
	}
	if e.timeRange != "" {
		params.Set("time_range", e.timeRange)
	}
	if e.safeSearch != nil {
		params.Set("safesearch", strconv.Itoa(*e.safeSearch))
	}
	u.RawQuery = params.Encode()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, agentErrors.Wrap(agentErrors.RedactURLError(err), agentErrors.KindInvalidConfig, "create searxng request failed")
	}
	req.Header.Set("Accept", "application/json")
	for k, v := range e.headers {
		req.Header.Set(k, v)
	}

	respBody, err := doRequest(e.client, req, "searxng")
	if err != nil {
		return nil, err
	}

	var parsed searXNGResponse
	if err := json.Unmarshal(respBody, &parsed); err != nil {
		return nil, agentErrors.Wrap(err, agentErrors.KindInternal, "decode searxng response failed")
	}

	items := parsed.Results
	out := make([]coresearch.SearchResult, 0, len(items))
	for i, item := range items {
		source := strings.TrimSpace(item.Engine)
		if source == "" {
			source = hostFromURL(item.URL)
		}
		score := item.Score
		if score == 0 {
			score = rankScore(i, len(items))
		}
		dateRaw := item.PublishedDate
		if dateRaw == "" {
			dateRaw = item.PubDate
		}
		out = append(out, coresearch.SearchResult{
			Title:       item.Title,
			URL:         item.URL,
			Snippet:     item.Content,
			Source:      source,
			PublishDate: parseDateBestEffort(dateRaw),
			Score:       score,
		})
	}
	if len(out) == 0 && len(parsed.Infoboxes) > 0 {
		for i, box := range parsed.Infoboxes {
			link := strings.TrimSpace(box.ID)
			if link == "" && len(box.URLs) > 0 {
				link = strings.TrimSpace(box.URLs[0].URL)
			}
			source := strings.TrimSpace(box.Engine)
			if source == "" {
				source = hostFromURL(link)
			}
			out = append(out, coresearch.SearchResult{
				Title:   strings.TrimSpace(box.Infobox),
				URL:     link,
				Snippet: strings.TrimSpace(box.Content),
				Source:  source,
				Score:   rankScore(i, len(parsed.Infoboxes)),
			})
		}
	}
	return trimResults(out, maxResults), nil
}
