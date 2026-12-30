package practical

import (
	"context"
	"crypto/sha256"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"sync"
	"time"

	"github.com/go-resty/resty/v2"

	"github.com/kart-io/goagent/codec/json"
	shared "github.com/kart-io/goagent/constants"
	agentcore "github.com/kart-io/goagent/core"
	agentErrors "github.com/kart-io/goagent/errors"
	"github.com/kart-io/goagent/interfaces"
	"github.com/kart-io/goagent/llm"
	"github.com/kart-io/goagent/utils/httpclient"
)

// APICallerTool makes HTTP API calls with authentication and retry logic
type APICallerTool struct {
	client         *httpclient.Client
	defaultHeaders map[string]string
	maxRetries     int // 含首次在内的默认总尝试次数
	rateLimiter    *RateLimiter
	responseCache  *ResponseCache
}

// NewAPICallerTool creates a new API caller tool
func NewAPICallerTool() *APICallerTool {
	const maxAttempts = 3
	client := httpclient.NewClient(&httpclient.Config{
		Timeout:          30 * time.Second,
		RetryCount:       maxAttempts - 1, // resty 只计重试，不含首次
		RetryWaitTime:    1 * time.Second,
		RetryMaxWaitTime: 3 * time.Second,
		Headers: map[string]string{
			"User-Agent": "AgentFramework/1.0",
		},
	})

	// 工具实例由多个会话与主体共用，保存 Cookie 会把一方的登录态带进另一方的请求。
	client.Resty().SetCookieJar(nil)

	// Add retry condition for 5xx errors
	client.Resty().AddRetryCondition(func(r *resty.Response, err error) bool {
		// Retry on network errors or 5xx status codes
		if err != nil {
			return true
		}
		return r.StatusCode() >= 500
	})

	return &APICallerTool{
		client: client,
		defaultHeaders: map[string]string{
			"User-Agent": "AgentFramework/1.0",
		},
		maxRetries:    maxAttempts,
		rateLimiter:   NewRateLimiter(100, time.Minute),
		responseCache: NewResponseCache(100, 5*time.Minute),
	}
}

// Name returns the tool name
func (t *APICallerTool) Name() string {
	return "api_caller"
}

// Description returns the tool description
func (t *APICallerTool) Description() string {
	return "Makes HTTP API calls with support for various authentication methods, retries, and rate limiting"
}

// ArgsSchema returns the arguments schema as a JSON string
func (t *APICallerTool) ArgsSchema() string {
	schema := map[string]interface{}{
		"type": "object",
		"properties": map[string]interface{}{
			"url": map[string]interface{}{
				"type":        "string",
				"description": "The API endpoint URL",
			},
			"method": map[string]interface{}{
				"type":        "string",
				"enum":        []string{shared.MethodGet, shared.MethodPost, shared.MethodPut, shared.MethodDelete, shared.MethodPatch},
				"default":     shared.MethodGet,
				"description": "HTTP method",
			},
			"headers": map[string]interface{}{
				"type":        "object",
				"description": "Additional HTTP headers",
			},
			"params": map[string]interface{}{
				"type":        "object",
				"description": "URL query parameters",
			},
			"body": map[string]interface{}{
				"type":        []interface{}{"object", "string", "null"},
				"description": "Request body (will be JSON encoded if object)",
			},
			"auth": map[string]interface{}{
				"type": "object",
				"properties": map[string]interface{}{
					"type": map[string]interface{}{
						"type":        "string",
						"enum":        []string{"basic", "bearer", "api_key", "oauth2"},
						"description": "Authentication type",
					},
					"credentials": map[string]interface{}{
						"type":        "object",
						"description": "Authentication credentials",
					},
				},
			},
			"timeout": map[string]interface{}{
				"type":        "integer",
				"description": "Timeout of each attempt in seconds",
				"default":     30,
			},
			"retry": map[string]interface{}{
				"type": "object",
				"properties": map[string]interface{}{
					"max_attempts": map[string]interface{}{
						"type":    "integer",
						"default": 3,
					},
					"backoff": map[string]interface{}{
						"type":        "string",
						"enum":        []string{"constant", "linear", "exponential"},
						"default":     "exponential",
						"description": "Retry backoff strategy",
					},
				},
			},
			"cache": map[string]interface{}{
				"type":        "boolean",
				"description": "Whether to cache GET responses",
				"default":     false,
			},
			"follow_redirects": map[string]interface{}{
				"type":        "boolean",
				"description": "Whether to follow HTTP redirects",
				"default":     true,
			},
		},
		"required": []string{"url"},
	}

	schemaJSON, _ := json.Marshal(schema)
	return string(schemaJSON)
}

// OutputSchema returns the output schema

// Execute makes the API call. Cached responses share their headers and body
// across calls, so treat both as read-only and copy before modifying.
func (t *APICallerTool) Execute(ctx context.Context, input *interfaces.ToolInput) (*interfaces.ToolOutput, error) {
	params, err := t.parseAPIInput(input.Args)
	if err != nil {
		return nil, agentErrors.Newf(agentErrors.KindInvalidInput, "invalid input: %v", err)
	}
	return t.execute(ctx, params)
}

// execute 按已解析的参数执行调用。
func (t *APICallerTool) execute(ctx context.Context, params *apiParams) (*interfaces.ToolOutput, error) {
	// Reject bad URLs up front: the retry condition retries every transport error, including ones that never leave the process
	parsedURL, err := url.Parse(params.URL)
	if err != nil {
		return nil, agentErrors.Newf(agentErrors.KindInvalidInput, "invalid URL: %v", agentErrors.RedactURLError(err))
	}
	if parsedURL.Scheme != "http" && parsedURL.Scheme != "https" {
		return nil, agentErrors.New(agentErrors.KindInvalidInput, "only HTTP(S) URLs are supported")
	}
	if parsedURL.Hostname() == "" {
		return nil, agentErrors.New(agentErrors.KindInvalidInput, "URL has no host")
	}

	// Check rate limit
	if !t.rateLimiter.Allow() {
		return nil, agentErrors.New(agentErrors.KindRateLimited, "rate limit exceeded")
	}

	// Check cache for GET requests
	var cacheKey string
	if params.Method == shared.MethodGet && params.Cache {
		if cacheKey, err = t.getCacheKey(params); err != nil {
			return nil, err
		}
		if cached := t.responseCache.Get(cacheKey); cached != nil {
			// 缓存里的 map 由所有命中共用，改之前先复制
			result := maps.Clone(cached.(map[string]interface{}))
			result["cached"] = true
			return &interfaces.ToolOutput{
				Result:  result,
				Success: true,
			}, nil
		}
	}

	// Execute request (retries are handled by resty)
	response, err := t.executeRequest(ctx, params)
	if err != nil {
		attempts := 1
		if response != nil {
			if a, ok := response["attempts"].(int); ok {
				attempts = a
			}
		}
		return &interfaces.ToolOutput{
			Result: map[string]interface{}{
				"error":    err.Error(),
				"attempts": attempts,
			},
			Error: err.Error(),
		}, err
	}

	response["cached"] = false

	// Cache successful GET responses
	if cacheKey != "" {
		t.responseCache.Set(cacheKey, maps.Clone(response))
	}

	return &interfaces.ToolOutput{
		Result:  response,
		Success: true,
	}, nil
}

// Implement Runnable interface
func (t *APICallerTool) Invoke(ctx context.Context, input *interfaces.ToolInput) (*interfaces.ToolOutput, error) {
	return t.Execute(ctx, input)
}

func (t *APICallerTool) Stream(ctx context.Context, input *interfaces.ToolInput) (<-chan agentcore.StreamChunk[*interfaces.ToolOutput], error) {
	ch := make(chan agentcore.StreamChunk[*interfaces.ToolOutput])
	go func() {
		defer close(ch)
		output, err := t.Execute(ctx, input)
		if err != nil {
			ch <- agentcore.StreamChunk[*interfaces.ToolOutput]{Error: err}
		} else {
			ch <- agentcore.StreamChunk[*interfaces.ToolOutput]{Data: output}
		}
	}()
	return ch, nil
}

// executeRequest executes a single HTTP request
func (t *APICallerTool) executeRequest(ctx context.Context, params *apiParams) (map[string]interface{}, error) {
	startTime := time.Now()

	// Build URL with query parameters
	fullURL := params.URL
	queryParams := make(map[string]string)
	for k, v := range params.Params {
		queryParams[k] = fmt.Sprint(v)
	}

	// Execute request
	var resp *resty.Response
	var err error

	// Handle redirect policy and retry configuration
	client := t.client
	timeout := time.Duration(params.Timeout) * time.Second
	if !params.FollowRedirects || params.Retry.MaxAttempts != t.maxRetries || timeout != t.client.Config().Timeout {
		// 复用共享客户端的连接池，否则每次调用都会留下一组空闲连接
		httpClient := &http.Client{Transport: t.client.Resty().GetClient().Transport}
		if !params.FollowRedirects {
			// 原样返回重定向响应；resty.NoRedirectPolicy 会报错，进而触发重试
			httpClient.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
		}

		// Create a new client with custom settings
		config := &httpclient.Config{
			HTTPClient:       httpClient,
			Timeout:          timeout,                      // 每次尝试各自计时
			RetryCount:       params.Retry.MaxAttempts - 1, // -1 because resty counts retries, not total attempts
			RetryWaitTime:    1 * time.Second,
			RetryMaxWaitTime: 1 * time.Second,
		}

		// Set backoff strategy
		switch params.Retry.Backoff {
		case "linear":
			config.RetryMaxWaitTime = time.Duration(params.Retry.MaxAttempts) * time.Second
		case "exponential":
			config.RetryMaxWaitTime = 8 * time.Second
		}

		client = httpclient.NewClient(config)
		client.Resty().SetCookieJar(nil) // 理由同 NewAPICallerTool

		client.Resty().AddRetryCondition(func(r *resty.Response, e error) bool {
			if e != nil {
				return true
			}
			return r.StatusCode() >= 500
		})
	}

	// Create request
	req := client.R().
		SetContext(ctx).
		SetQueryParams(queryParams).
		SetHeaders(params.Headers)

	// Set default headers
	for k, v := range t.defaultHeaders {
		if _, exists := params.Headers[k]; !exists {
			req.SetHeader(k, v)
		}
	}

	// Set authentication
	if err := t.setAuthenticationResty(req, params.Auth); err != nil {
		return nil, err
	}

	// Set body if provided
	if params.Body != nil {
		req.SetBody(params.Body)
		if req.Header.Get(shared.HeaderContentType) == "" {
			req.SetHeader(shared.HeaderContentType, shared.ContentTypeJSON)
		}
	}

	switch params.Method {
	case shared.MethodGet:
		resp, err = req.Get(fullURL)
	case shared.MethodPost:
		resp, err = req.Post(fullURL)
	case shared.MethodPut:
		resp, err = req.Put(fullURL)
	case shared.MethodDelete:
		resp, err = req.Delete(fullURL)
	case shared.MethodPatch:
		resp, err = req.Patch(fullURL)
	default:
		return nil, agentErrors.Newf(agentErrors.KindInvalidInput, "unsupported HTTP method %q", params.Method)
	}

	// resty counts attempts per request; a hook on the shared client would be hit by every concurrent call
	attemptCount := max(req.Attempt, 1)

	if err != nil {
		// Return result with attempt count even on error；传输错误文本含带 query 凭据的完整 URL，先脱敏
		return map[string]interface{}{
			"attempts": attemptCount,
		}, agentErrors.RedactURLError(err)
	}

	// Parse response
	result := map[string]interface{}{
		"status_code": resp.StatusCode(),
		"headers":     t.headersToMapResty(resp.Header()),
		"latency_ms":  int(time.Since(startTime).Milliseconds()),
		"attempts":    attemptCount,
	}

	// Try to parse as JSON
	var jsonBody interface{}
	if err := json.Unmarshal(resp.Body(), &jsonBody); err == nil {
		result["body"] = jsonBody
	} else {
		// Return as string if not JSON
		result["body"] = resp.String()
	}

	// Check for HTTP errors
	if resp.StatusCode() >= 400 {
		// 状态码到 Kind 的映射只在 llm.ProviderError 维护一份，这里借用而不另抄。
		kind := (&llm.ProviderError{StatusCode: resp.StatusCode()}).ErrorKind()
		return result, agentErrors.Newf(kind, "HTTP request failed: %s %s returned %s", params.Method, agentErrors.RedactURL(params.URL), resp.Status())
	}

	return result, nil
}

// setAuthenticationResty sets authentication for resty requests
func (t *APICallerTool) setAuthenticationResty(req *resty.Request, auth *authConfig) error {
	if auth == nil {
		return nil
	}

	switch auth.Type {
	case "bearer":
		token, ok := auth.Credentials["token"].(string)
		if !ok {
			return agentErrors.New(agentErrors.KindInvalidInput, "bearer auth requires 'token' credential")
		}
		req.SetAuthToken(token)

	case "basic":
		username, _ := auth.Credentials["username"].(string)
		password, _ := auth.Credentials["password"].(string)
		req.SetBasicAuth(username, password)

	case "api_key":
		key, ok := auth.Credentials["key"].(string)
		if !ok {
			return agentErrors.New(agentErrors.KindInvalidInput, "api_key auth requires 'key' credential")
		}
		location, _ := auth.Credentials["location"].(string)
		name, _ := auth.Credentials["name"].(string)

		if location == "query" {
			// Add to URL query parameters
			if name == "" {
				name = "api_key"
			}
			req.SetQueryParam(name, key)
		} else {
			// Default to header
			if name == "" {
				name = "X-API-Key"
			}
			req.SetHeader(name, key)
		}

	case "oauth2":
		token, ok := auth.Credentials["access_token"].(string)
		if !ok {
			return agentErrors.New(agentErrors.KindInvalidInput, "oauth2 auth requires 'access_token' credential")
		}
		req.SetAuthToken(token)

	default:
		return agentErrors.Newf(agentErrors.KindInvalidInput, "unsupported auth type %q", auth.Type)
	}

	return nil
}

// headersToMapResty converts http.Header to map for resty
func (t *APICallerTool) headersToMapResty(headers map[string][]string) map[string]string {
	result := make(map[string]string)
	for k, v := range headers {
		if len(v) > 0 {
			result[k] = v[0]
		}
	}
	return result
}

// getCacheKey generates a cache key for the request.
// 请求头与认证决定响应属于谁，是否跟随重定向决定响应内容，都必须计入；取摘要避免把凭据留在缓存键里。
func (t *APICallerTool) getCacheKey(params *apiParams) (string, error) {
	data, err := json.Marshal(struct {
		URL             string
		Params          map[string]interface{}
		Headers         map[string]string
		Auth            *authConfig
		FollowRedirects bool
	}{params.URL, params.Params, params.Headers, params.Auth, params.FollowRedirects})
	if err != nil {
		return "", agentErrors.Newf(agentErrors.KindInvalidInput, "encode cache key: %v", err)
	}
	return fmt.Sprintf("%x", sha256.Sum256(data)), nil
}

// parseAPIInput parses the tool input
func (t *APICallerTool) parseAPIInput(input interface{}) (*apiParams, error) {
	params := apiParams{FollowRedirects: true}

	switch v := input.(type) {
	case string:
		// Simple GET request
		params.URL = v
		params.Method = shared.MethodGet
	case map[string]interface{}:
		data, err := json.Marshal(v)
		if err != nil {
			return nil, err
		}
		if err := json.Unmarshal(data, &params); err != nil {
			return nil, err
		}
	default:
		return nil, agentErrors.New(agentErrors.KindInvalidInput, "unsupported input type")
	}

	// Set defaults
	if params.Method == "" {
		params.Method = shared.MethodGet
	}
	if params.Timeout == 0 {
		params.Timeout = 30
	}
	if params.Timeout < 0 {
		return nil, agentErrors.New(agentErrors.KindInvalidInput, "timeout must not be negative")
	}
	if params.Retry.MaxAttempts == 0 {
		params.Retry.MaxAttempts = t.maxRetries
	}
	if params.Retry.Backoff == "" {
		params.Retry.Backoff = "exponential"
	}
	if params.Headers == nil {
		params.Headers = make(map[string]string)
	}
	if params.Params == nil {
		params.Params = make(map[string]interface{})
	}

	return &params, nil
}

type apiParams struct {
	URL             string                 `json:"url"`
	Method          string                 `json:"method"`
	Headers         map[string]string      `json:"headers"`
	Params          map[string]interface{} `json:"params"`
	Body            interface{}            `json:"body"`
	Auth            *authConfig            `json:"auth"`
	Timeout         int                    `json:"timeout"`
	Retry           retryConfig            `json:"retry"`
	Cache           bool                   `json:"cache"`
	FollowRedirects bool                   `json:"follow_redirects"`
}

type authConfig struct {
	Type        string                 `json:"type"`
	Credentials map[string]interface{} `json:"credentials"`
}

type retryConfig struct {
	MaxAttempts int    `json:"max_attempts"`
	Backoff     string `json:"backoff"`
}

// RateLimiter implements token bucket rate limiting
type RateLimiter struct {
	mu       sync.Mutex
	tokens   int
	max      int
	interval time.Duration
	lastFill time.Time
}

// NewRateLimiter creates a new rate limiter
func NewRateLimiter(max int, interval time.Duration) *RateLimiter {
	return &RateLimiter{
		tokens:   max,
		max:      max,
		interval: interval,
		lastFill: time.Now(),
	}
}

// Allow checks if a request is allowed
func (r *RateLimiter) Allow() bool {
	r.mu.Lock()
	defer r.mu.Unlock()

	// Refill tokens
	now := time.Now()
	elapsed := now.Sub(r.lastFill)
	tokensToAdd := int(elapsed / r.interval * time.Duration(r.max))

	if tokensToAdd > 0 {
		r.tokens = min(r.max, r.tokens+tokensToAdd)
		r.lastFill = now
	}

	if r.tokens > 0 {
		r.tokens--
		return true
	}

	return false
}

// ResponseCache is a bounded FIFO cache with a TTL; reads do not refresh an entry's position
type ResponseCache struct {
	mu       sync.Mutex
	entries  map[string]*cacheEntry
	maxSize  int
	ttl      time.Duration
	eviction []string
}

type cacheEntry struct {
	value     interface{}
	timestamp time.Time
}

// NewResponseCache creates a new response cache
func NewResponseCache(maxSize int, ttl time.Duration) *ResponseCache {
	return &ResponseCache{
		entries:  make(map[string]*cacheEntry),
		maxSize:  maxSize,
		ttl:      ttl,
		eviction: make([]string, 0, maxSize),
	}
}

// Get retrieves a cached value
func (c *ResponseCache) Get(key string) interface{} {
	c.mu.Lock()
	defer c.mu.Unlock()

	entry, exists := c.entries[key]
	if !exists {
		return nil
	}

	// Check if expired
	if time.Since(entry.timestamp) > c.ttl {
		c.remove(key)
		return nil
	}

	return entry.value
}

// Set stores a value in cache
func (c *ResponseCache) Set(key string, value interface{}) {
	c.mu.Lock()
	defer c.mu.Unlock()

	// Drop the key's old slot first so a rewrite moves it to the back of the queue
	c.remove(key)
	if len(c.entries) >= c.maxSize && len(c.eviction) > 0 {
		c.remove(c.eviction[0])
	}

	c.entries[key] = &cacheEntry{
		value:     value,
		timestamp: time.Now(),
	}
	c.eviction = append(c.eviction, key)
}

func (c *ResponseCache) remove(key string) {
	if _, exists := c.entries[key]; !exists {
		return
	}
	delete(c.entries, key)
	c.eviction = slices.DeleteFunc(c.eviction, func(k string) bool { return k == key })
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}
