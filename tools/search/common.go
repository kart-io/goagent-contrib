// Package search provides production Web SearchEngine implementations
// (Tavily, Brave Search, SerpAPI) for github.com/kart-io/goagent/tools/search.
package search

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	agentErrors "github.com/kart-io/goagent/errors"
	coresearch "github.com/kart-io/goagent/tools/search"
)

const (
	defaultHTTPTimeout = 15 * time.Second
	maxResponseBytes   = 4 << 20 // 4 MiB
	maxErrorBodyBytes  = 512
)

func resolveHTTPClient(client *http.Client) *http.Client {
	if client != nil {
		return client
	}
	return &http.Client{Timeout: defaultHTTPTimeout}
}

func validateSearchArgs(ctx context.Context, query string, maxResults int) (string, bool, error) {
	if err := ctx.Err(); err != nil {
		return "", false, err
	}
	trimmed := strings.TrimSpace(query)
	if trimmed == "" {
		return "", false, agentErrors.New(agentErrors.KindInvalidInput, "query must not be empty")
	}
	if maxResults <= 0 {
		return trimmed, true, nil
	}
	return trimmed, false, nil
}

func doRequest(client *http.Client, req *http.Request, provider string) ([]byte, error) {
	resp, err := client.Do(req)
	if err != nil {
		safeErr := agentErrors.RedactURLError(err)
		return nil, agentErrors.Wrapf(safeErr, agentErrors.KindUnavailable, "%s search request failed", provider)
	}
	defer func() { _ = resp.Body.Close() }()

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes+1))
	if err != nil {
		return nil, agentErrors.Wrapf(err, agentErrors.KindUnavailable, "%s read response failed", provider)
	}
	if len(body) > maxResponseBytes {
		return nil, agentErrors.Newf(agentErrors.KindInternal, "%s response exceeded %d bytes limit", provider, maxResponseBytes)
	}

	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		snippet := strings.TrimSpace(string(body))
		if len(snippet) > maxErrorBodyBytes {
			snippet = snippet[:maxErrorBodyBytes] + "..."
		}
		return nil, mapStatusError(provider, resp.StatusCode, snippet)
	}
	return body, nil
}

func mapStatusError(provider string, status int, snippet string) error {
	var kind agentErrors.Kind
	switch {
	case status == http.StatusBadRequest || status == http.StatusUnprocessableEntity:
		kind = agentErrors.KindInvalidInput
	case status == http.StatusUnauthorized || status == http.StatusForbidden:
		kind = agentErrors.KindPermissionDenied
	case status == http.StatusTooManyRequests:
		kind = agentErrors.KindRateLimited
	case status == http.StatusRequestTimeout || status == http.StatusGatewayTimeout:
		kind = agentErrors.KindTimeout
	case status >= http.StatusInternalServerError:
		kind = agentErrors.KindUnavailable
	default:
		kind = agentErrors.KindInternal
	}
	if snippet == "" {
		return agentErrors.Newf(kind, "%s search API returned HTTP %d", provider, status)
	}
	return agentErrors.Newf(kind, "%s search API returned HTTP %d: %s", provider, status, snippet)
}

func hostFromURL(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	return u.Hostname()
}

func parseDateBestEffort(raw string) time.Time {
	s := strings.TrimSpace(raw)
	if s == "" {
		return time.Time{}
	}
	layouts := []string{
		time.RFC3339Nano,
		time.RFC3339,
		time.RFC1123Z,
		time.RFC1123,
		"2006-01-02T15:04:05",
		"2006-01-02",
		"Jan 2, 2006",
		"January 2, 2006",
	}
	for _, layout := range layouts {
		if t, err := time.Parse(layout, s); err == nil {
			return t
		}
	}
	return time.Time{}
}

// rankScore assigns a deterministic descending score in (0, 1] by 0-based rank
// so engines that do not return a relevance score still merge predictably in
// coresearch.AggregatedSearchEngine.
func rankScore(index, total int) float64 {
	if total <= 0 || index < 0 {
		return 0
	}
	return 1.0 - (float64(index) / float64(total+1))
}

func trimResults(results []coresearch.SearchResult, maxResults int) []coresearch.SearchResult {
	if len(results) > maxResults {
		return results[:maxResults]
	}
	return results
}

func validateBaseURL(raw, fallback string) (string, error) {
	u := strings.TrimSpace(raw)
	if u == "" {
		return fallback, nil
	}
	parsed, err := url.Parse(u)
	if err != nil || parsed.Scheme == "" || parsed.Host == "" {
		return "", agentErrors.New(agentErrors.KindInvalidConfig, fmt.Sprintf("invalid base URL: %s", agentErrors.RedactURL(u)))
	}
	return u, nil
}
