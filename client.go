package scopus

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"iter"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Default endpoints and limits. They match the Laravel package.
const (
	DefaultAuthorURL      = "https://api.elsevier.com/content/author/author_id"
	DefaultSearchURL      = "https://api.elsevier.com/content/search/scopus"
	DefaultAbstractURL    = "https://api.elsevier.com/content/abstract/eid"
	DefaultUserAgent      = "mgknetcom-scopus-laravel-go/0.1"
	DefaultPageSize       = 200
	DefaultMaxResults     = 5000
	DefaultMaxRetryAfter  = time.Hour
	DefaultConnectTimeout = 5 * time.Second
	DefaultTimeout        = 20 * time.Second

	maxPageSize   = 200
	maxMaxResults = 5000
	maxBodyBytes  = 32 << 20
)

// API is what the Laravel integration needs from Scopus. *Client implements
// it against the Elsevier APIs and *FakeAPI in memory. Replace it through
// Config.API, for example in tests.
type API interface {
	AuthorMetrics(ctx context.Context, authorID string) (AuthorMetrics, error)
	WorkPages(ctx context.Context, authorID string, start int) iter.Seq2[WorksPage, error]
	Abstract(ctx context.Context, summary Work) (Work, error)
}

// CacheFunc remembers serialized responses. It must call load on a miss,
// store only successful results and never cache an error. LaravelCache
// returns one backed by the application cache.
type CacheFunc func(ctx context.Context, key string, ttl time.Duration, load func(context.Context) ([]byte, error)) ([]byte, error)

// ClientConfig configures a Client. Only APIKey is required.
type ClientConfig struct {
	// APIKey is sent as X-ELS-APIKey. Required.
	APIKey string
	// InstitutionToken is sent as X-ELS-Insttoken when set.
	InstitutionToken string

	// Endpoints. Empty values use the Default*URL constants.
	AuthorURL   string
	SearchURL   string
	AbstractURL string

	// HTTPClient sends the requests. When nil, a client with
	// ConnectTimeout and Timeout is used.
	HTTPClient *http.Client
	// ConnectTimeout and Timeout apply only when HTTPClient is nil.
	// Zero values use DefaultConnectTimeout and DefaultTimeout.
	ConnectTimeout time.Duration
	Timeout        time.Duration
	// UserAgent defaults to DefaultUserAgent.
	UserAgent string

	// PageSize is the number of search results per request, 1 to 200
	// (the STANDARD view maximum). 0 means DefaultPageSize.
	PageSize int
	// MaxResults caps how many works are read for one author, 1 to 5000.
	// 0 means DefaultMaxResults.
	MaxResults int
	// MaxRetryAfter caps APIError.RetryAfter. 0 means DefaultMaxRetryAfter.
	MaxRetryAfter time.Duration

	// StoreRawPayloads keeps the original JSON in Work.Raw.
	StoreRawPayloads bool

	// Cache, with a positive CacheLifetime, remembers author metrics and
	// abstracts (not search pages, so discovery always sees new works).
	// Keys hash the request URL and the institution token, never the API
	// key.
	Cache         CacheFunc
	CacheLifetime time.Duration

	// Now and NewRequestID may be replaced in tests. Nil uses time.Now and
	// a random UUID.
	Now          func() time.Time
	NewRequestID func() string
}

// Client calls the Scopus APIs. It does not depend on Laravel and is safe
// for concurrent use.
type Client struct {
	cfg  ClientConfig
	http *http.Client

	mu    sync.Mutex
	quota Quota
}

var _ API = (*Client)(nil)

// NewClient returns a Client for cfg. It fails with a configuration error
// when the API key is missing or an endpoint is not an absolute http(s) URL.
// It does not contact Scopus.
func NewClient(cfg ClientConfig) (*Client, error) {
	if strings.TrimSpace(cfg.APIKey) == "" {
		return nil, ErrMissingAPIKey
	}
	cfg.AuthorURL = orText(strings.TrimSpace(cfg.AuthorURL), DefaultAuthorURL)
	cfg.SearchURL = orText(strings.TrimSpace(cfg.SearchURL), DefaultSearchURL)
	cfg.AbstractURL = orText(strings.TrimSpace(cfg.AbstractURL), DefaultAbstractURL)
	for _, endpoint := range []string{cfg.AuthorURL, cfg.SearchURL, cfg.AbstractURL} {
		u, err := url.Parse(endpoint)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			return nil, ErrInvalidEndpoint
		}
	}
	cfg.InstitutionToken = strings.TrimSpace(cfg.InstitutionToken)
	cfg.UserAgent = orText(strings.TrimSpace(cfg.UserAgent), DefaultUserAgent)
	cfg.PageSize = clampOrDefault(cfg.PageSize, DefaultPageSize, maxPageSize)
	cfg.MaxResults = clampOrDefault(cfg.MaxResults, DefaultMaxResults, maxMaxResults)
	if cfg.MaxRetryAfter <= 0 {
		cfg.MaxRetryAfter = DefaultMaxRetryAfter
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.NewRequestID == nil {
		cfg.NewRequestID = newUUID
	}

	httpClient := cfg.HTTPClient
	if httpClient == nil {
		connect := cfg.ConnectTimeout
		if connect <= 0 {
			connect = DefaultConnectTimeout
		}
		timeout := cfg.Timeout
		if timeout <= 0 {
			timeout = DefaultTimeout
		}
		transport := http.DefaultTransport.(*http.Transport).Clone()
		transport.DialContext = (&net.Dialer{Timeout: connect, KeepAlive: 30 * time.Second}).DialContext
		httpClient = &http.Client{Transport: transport, Timeout: timeout}
	}

	return &Client{cfg: cfg, http: httpClient}, nil
}

func clampOrDefault(value, def, upper int) int {
	if value <= 0 {
		return def
	}
	return min(value, upper)
}

// Quota returns the quota reported with the most recent response that
// carried X-RateLimit-* headers.
func (c *Client) Quota() Quota {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.quota
}

var authorIDForm = regexp.MustCompile(`^\d{10,20}$`)

// NormalizeAuthorID trims a Scopus author ID and checks that it has 10 to 20
// digits.
func NormalizeAuthorID(authorID string) (string, error) {
	authorID = strings.TrimSpace(authorID)
	if !authorIDForm.MatchString(authorID) {
		return "", ErrInvalidAuthorID
	}
	return authorID, nil
}

// AuthorMetrics returns the citation count, document count, h-index and
// name of an author (Author Retrieval API).
func (c *Client) AuthorMetrics(ctx context.Context, authorID string) (AuthorMetrics, error) {
	id, err := NormalizeAuthorID(authorID)
	if err != nil {
		return AuthorMetrics{}, err
	}
	payload, err := c.get(ctx, strings.TrimRight(c.cfg.AuthorURL, "/")+"/"+url.PathEscape(id), nil, true)
	if err != nil {
		return AuthorMetrics{}, err
	}
	return mapAuthorMetrics(payload), nil
}

// WorkPages iterates over an author's works page by page, newest first,
// starting at offset start (pass WorksPage.NextStart of a stored page to
// resume). Iteration stops after the first error.
func (c *Client) WorkPages(ctx context.Context, authorID string, start int) iter.Seq2[WorksPage, error] {
	return func(yield func(WorksPage, error) bool) {
		id, err := NormalizeAuthorID(authorID)
		if err != nil {
			yield(WorksPage{}, err)
			return
		}
		for start = max(0, start); start < c.cfg.MaxResults; {
			page, err := c.worksPage(ctx, id, start)
			if err != nil {
				yield(WorksPage{}, err)
				return
			}
			if !yield(page, nil) || page.Complete {
				return
			}
			start = page.NextStart
		}
	}
}

func (c *Client) worksPage(ctx context.Context, authorID string, start int) (WorksPage, error) {
	query := url.Values{
		"query":            {"AU-ID(" + authorID + ")"},
		"view":             {"STANDARD"},
		"start":            {strconv.Itoa(start)},
		"count":            {strconv.Itoa(min(c.cfg.PageSize, c.cfg.MaxResults-start))},
		"sort":             {"-coverDate"},
		"suppressNavLinks": {"true"},
	}
	payload, err := c.get(ctx, c.cfg.SearchURL, query, false)
	if err != nil {
		return WorksPage{}, err
	}

	var entries []any
	switch v := path(payload, "search-results", "entry").(type) {
	case nil:
	case []any:
		entries = v
	default:
		return WorksPage{}, invalidResponse("invalid publication list", http.StatusOK)
	}

	works := make([]Work, 0, len(entries))
	positions := make(map[string]int, len(entries))
	for _, entry := range entries {
		m, ok := entry.(map[string]any)
		if !ok {
			continue
		}
		work, ok := mapSearchEntry(m, c.cfg.StoreRawPayloads)
		if !ok {
			continue
		}
		works, positions = addWork(works, positions, work)
	}

	total := min(c.cfg.MaxResults, nonNegativeInt(path(payload, "search-results", "opensearch:totalResults")))
	next := start + len(entries)
	return WorksPage{
		Works:     works,
		Start:     start,
		NextStart: next,
		Total:     total,
		Complete:  len(entries) == 0 || next >= total || next >= c.cfg.MaxResults,
	}, nil
}

// addWork appends work, or replaces an earlier work with the same EID in
// place: the first position and the latest data win.
func addWork(works []Work, positions map[string]int, work Work) ([]Work, map[string]int) {
	if i, seen := positions[work.EID]; seen {
		works[i] = work
		return works, positions
	}
	positions[work.EID] = len(works)
	return append(works, work), positions
}

// Works returns every work of an author across all pages of api, up to its
// result limit, without duplicate EIDs.
func Works(ctx context.Context, api API, authorID string) ([]Work, error) {
	var works []Work
	positions := map[string]int{}
	for page, err := range api.WorkPages(ctx, authorID, 0) {
		if err != nil {
			return nil, err
		}
		for _, work := range page.Works {
			works, positions = addWork(works, positions, work)
		}
	}
	return works, nil
}

// Works returns every work of an author. See the package-level Works.
func (c *Client) Works(ctx context.Context, authorID string) ([]Work, error) {
	return Works(ctx, c, authorID)
}

// Abstract fetches the detailed metadata of a work (Abstract Retrieval API,
// META view) and merges it into summary, usually a work from WorkPages.
// Only summary.EID is required.
func (c *Client) Abstract(ctx context.Context, summary Work) (Work, error) {
	eid := strings.TrimSpace(summary.EID)
	if eid == "" {
		return Work{}, ErrInvalidEID
	}
	summary.EID = eid
	endpoint := strings.TrimRight(c.cfg.AbstractURL, "/") + "/" + url.PathEscape(eid)
	payload, err := c.get(ctx, endpoint, url.Values{"view": {"META"}}, true)
	if err != nil {
		return Work{}, err
	}
	return mapAbstract(payload, summary, c.cfg.StoreRawPayloads), nil
}

// get performs a GET request and decodes a JSON object.
func (c *Client) get(ctx context.Context, endpoint string, query url.Values, cacheable bool) (map[string]any, error) {
	if len(query) > 0 {
		endpoint += "?" + query.Encode()
	}
	if !cacheable || c.cfg.Cache == nil || c.cfg.CacheLifetime <= 0 {
		body, err := c.do(ctx, endpoint)
		if err != nil {
			return nil, err
		}
		return decodeObject(body)
	}

	body, err := c.cfg.Cache(ctx, c.cacheKey(endpoint), c.cfg.CacheLifetime, func(ctx context.Context) ([]byte, error) {
		body, err := c.do(ctx, endpoint)
		if err != nil {
			return nil, err
		}
		// Never cache a body that cannot be used.
		if _, err := decodeObject(body); err != nil {
			return nil, err
		}
		return body, nil
	})
	if err != nil {
		return nil, err
	}
	return decodeObject(body)
}

func (c *Client) cacheKey(endpoint string) string {
	sum := sha256.Sum256([]byte(endpoint + "\x00" + c.cfg.InstitutionToken))
	return "scopus:v1:" + hex.EncodeToString(sum[:16])
}

func (c *Client) do(ctx context.Context, endpoint string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, ErrInvalidEndpoint
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", c.cfg.UserAgent)
	req.Header.Set("X-ELS-APIKey", c.cfg.APIKey)
	req.Header.Set("X-ELS-ReqId", c.cfg.NewRequestID())
	if c.cfg.InstitutionToken != "" {
		req.Header.Set("X-ELS-Insttoken", c.cfg.InstitutionToken)
	}

	resp, err := c.http.Do(req)
	if err != nil {
		return nil, connectionError(ctx, err)
	}
	defer resp.Body.Close()

	quota := c.readQuota(resp.Header)
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<20))
		return nil, c.statusError(resp, quota)
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBodyBytes+1))
	if err != nil {
		return nil, connectionError(ctx, err)
	}
	if len(body) > maxBodyBytes {
		return nil, invalidResponse("response is too large", resp.StatusCode)
	}
	return body, nil
}

func decodeObject(body []byte) (map[string]any, error) {
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.UseNumber()
	var payload any
	if err := decoder.Decode(&payload); err != nil || decoder.More() {
		return nil, invalidResponse("invalid JSON response", http.StatusOK)
	}
	m, ok := payload.(map[string]any)
	if !ok {
		return nil, invalidResponse("invalid JSON response", http.StatusOK)
	}
	return m, nil
}

// connectionError hides network details (they may name internal hosts) but
// keeps them reachable through errors.Unwrap.
func connectionError(ctx context.Context, err error) error {
	if ctxErr := ctx.Err(); ctxErr != nil {
		return &APIError{message: "scopus: request canceled: " + ctxErr.Error(), err: ctxErr}
	}
	return &APIError{Retryable: true, message: "scopus: unable to connect to Scopus", kind: ErrConnection, err: err}
}

func (c *Client) statusError(resp *http.Response, quota Quota) *APIError {
	e := classify(resp.StatusCode)
	e.Quota = quota
	if resp.StatusCode == http.StatusTooManyRequests {
		if strings.Contains(strings.ToUpper(resp.Header.Get("X-ELS-Status")), "QUOTA_EXCEEDED") {
			e.kind = ErrQuotaExceeded
		}
		e.RetryAfter, e.HasRetryAfter = c.retryAfter(resp.Header)
	}
	return e
}

// classify builds the error for an unsuccessful HTTP status.
func classify(status int) *APIError {
	e := &APIError{
		StatusCode: status,
		Retryable:  status == http.StatusRequestTimeout || status == http.StatusTooManyRequests || status >= 500,
		message:    fmt.Sprintf("scopus: Scopus returned HTTP %d", status),
	}
	switch {
	case status == http.StatusUnauthorized || status == http.StatusForbidden:
		e.kind = ErrUnauthorized
		e.message = fmt.Sprintf("scopus: Scopus rejected the configured credentials or entitlement (HTTP %d)", status)
	case status == http.StatusNotFound:
		e.kind = ErrNotFound
		e.message = "scopus: the requested Scopus record was not found (HTTP 404)"
	case status == http.StatusTooManyRequests:
		e.kind = ErrRateLimited
		e.message = "scopus: Scopus request quota or rate limit was reached (HTTP 429)"
	case status >= 500:
		e.kind = ErrServer
	}
	return e
}

// NewStatusError returns the error a Client returns for an unsuccessful HTTP
// status. It is meant for fakes: FakeAPI.Fail(key, NewStatusError(429,
// time.Minute)) behaves like a rate-limited Scopus. retryAfter is used only
// for status 429 and only when positive.
func NewStatusError(status int, retryAfter time.Duration) *APIError {
	e := classify(status)
	if status == http.StatusTooManyRequests && retryAfter > 0 {
		e.RetryAfter, e.HasRetryAfter = retryAfter, true
	}
	return e
}

// retryAfter reads Retry-After (seconds or an HTTP date) and falls back to
// Elsevier's X-RateLimit-Reset (a Unix timestamp).
func (c *Client) retryAfter(header http.Header) (time.Duration, bool) {
	now := c.cfg.Now()
	var delay time.Duration
	found := false

	if value := strings.TrimSpace(header.Get("Retry-After")); value != "" {
		if seconds, ok := digits(value); ok {
			delay, found = time.Duration(seconds)*time.Second, true
		} else if at, err := http.ParseTime(value); err == nil {
			delay, found = max(0, at.Sub(now).Truncate(time.Second)), true
		}
	}
	if !found {
		if reset, ok := digits(strings.TrimSpace(header.Get("X-RateLimit-Reset"))); ok {
			delay, found = max(0, time.Unix(reset, 0).Sub(now).Truncate(time.Second)), true
		}
	}
	if !found {
		return 0, false
	}
	return min(delay, c.cfg.MaxRetryAfter), true
}

func (c *Client) readQuota(header http.Header) Quota {
	var q Quota
	if v, ok := digits(strings.TrimSpace(header.Get("X-RateLimit-Limit"))); ok {
		q.Limit = int(min(v, 1<<31-1))
	}
	if v, ok := digits(strings.TrimSpace(header.Get("X-RateLimit-Remaining"))); ok {
		q.Remaining = int(min(v, 1<<31-1))
	}
	if v, ok := digits(strings.TrimSpace(header.Get("X-RateLimit-Reset"))); ok {
		q.Reset = time.Unix(v, 0)
	}
	if q != (Quota{}) {
		c.mu.Lock()
		c.quota = q
		c.mu.Unlock()
	}
	return q
}

// digits parses a non-empty string of ASCII digits.
func digits(s string) (int64, bool) {
	if s == "" || len(s) > 18 {
		return 0, false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return 0, false
		}
	}
	n, err := strconv.ParseInt(s, 10, 64)
	return n, err == nil
}

func newUUID() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:])
}
