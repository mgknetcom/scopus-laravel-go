package scopus_test

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	scopus "github.com/mgknetcom/scopus-laravel-go"
)

func searchStart(r *http.Request) int {
	n, _ := strconv.Atoi(r.URL.Query().Get("start"))
	return n
}

func TestWorksPaginatesAndRemovesDuplicateEIDs(t *testing.T) {
	f := newFakeScopus(t)
	f.search = func(w http.ResponseWriter, r *http.Request) {
		if searchStart(r) == 0 {
			serveJSON(page("4", entry("2-s2.0-1", "First"), entry("2-s2.0-2", "Second")))(w, r)
			return
		}
		serveJSON(page("4", entry("2-s2.0-2", "Second, updated"), entry("2-s2.0-3", "Third")))(w, r)
	}
	c := f.client(func(cfg *scopus.ClientConfig) { cfg.PageSize, cfg.MaxResults = 2, 4 })

	works, err := c.Works(t.Context(), authorID)
	must(t, err)

	var starts []int
	for _, r := range f.requestsTo("/content/search") {
		starts = append(starts, searchStart(r))
	}
	if !slices.Equal(starts, []int{0, 2}) {
		t.Fatalf("starts = %v", starts)
	}
	var eids []string
	for _, w := range works {
		eids = append(eids, w.EID)
	}
	if !slices.Equal(eids, []string{"2-s2.0-1", "2-s2.0-2", "2-s2.0-3"}) || works[1].Title != "Second, updated" {
		t.Fatalf("works = %+v", works)
	}
}

func TestWorksStopsAtTheMaximumResultCount(t *testing.T) {
	f := newFakeScopus(t)
	f.search = func(w http.ResponseWriter, r *http.Request) {
		if searchStart(r) == 0 {
			serveJSON(page("100", entry("2-s2.0-1", "First"), entry("2-s2.0-2", "Second")))(w, r)
			return
		}
		serveJSON(page("100", entry("2-s2.0-3", "Third")))(w, r)
	}
	c := f.client(func(cfg *scopus.ClientConfig) { cfg.PageSize, cfg.MaxResults = 2, 3 })

	works, err := c.Works(t.Context(), authorID)
	must(t, err)

	var counts []string
	for _, r := range f.requestsTo("/content/search") {
		counts = append(counts, r.URL.Query().Get("count"))
	}
	if !slices.Equal(counts, []string{"2", "1"}) || len(works) != 3 || f.count() != 2 {
		t.Fatalf("counts = %v, works = %d, requests = %d", counts, len(works), f.count())
	}
}

func TestWorkPagesReportsProgressAndCanResume(t *testing.T) {
	f := newFakeScopus(t)
	f.search = func(w http.ResponseWriter, r *http.Request) {
		start := searchStart(r)
		serveJSON(page("3", entry("2-s2.0-"+strconv.Itoa(start), "Work")))(w, r)
	}
	c := f.client(func(cfg *scopus.ClientConfig) { cfg.PageSize = 1 })

	var pages []scopus.WorksPage
	for p, err := range c.WorkPages(t.Context(), authorID, 1) {
		must(t, err)
		pages = append(pages, p)
	}
	if len(pages) != 2 || pages[0].Start != 1 || pages[0].NextStart != 2 || pages[0].Total != 3 || pages[0].Complete || !pages[1].Complete {
		t.Fatalf("pages = %+v", pages)
	}

	// Stopping the loop early stops the requests.
	for range c.WorkPages(t.Context(), authorID, 0) {
		break
	}
	if n := len(f.requestsTo("/content/search")); n != 3 {
		t.Fatalf("requests = %d, want 3", n)
	}
}

func TestEmptyResultSetEndsDiscovery(t *testing.T) {
	f := newFakeScopus(t)
	f.search = serve(t, "search_empty.json")
	works, err := f.client().Works(t.Context(), authorID)
	if err != nil || len(works) != 0 || f.count() != 1 {
		t.Fatalf("works = %v, err = %v, requests = %d", works, err, f.count())
	}
}

func TestRequestsSendCredentialsAndDocumentedParameters(t *testing.T) {
	f := newFakeScopus(t)
	f.author = serve(t, "author_sync.json")
	f.search = serve(t, "search_article.json")
	f.abstract = serve(t, "abstract_article.json")
	c := f.client(func(cfg *scopus.ClientConfig) {
		cfg.InstitutionToken = "institution-token"
		cfg.UserAgent = "tests/1.0"
	})

	_, err := c.AuthorMetrics(t.Context(), " "+authorID+" ")
	must(t, err)
	works, err := c.Works(t.Context(), authorID)
	must(t, err)
	_, err = c.Abstract(t.Context(), works[0])
	must(t, err)

	ids := map[string]bool{}
	for _, r := range f.requests {
		if r.Header.Get("X-ELS-APIKey") != testKey || r.Header.Get("X-ELS-Insttoken") != "institution-token" ||
			r.Header.Get("User-Agent") != "tests/1.0" || r.Header.Get("Accept") != "application/json" {
			t.Fatalf("headers = %v", r.Header)
		}
		ids[r.Header.Get("X-ELS-ReqId")] = true
		if strings.Contains(r.URL.String(), testKey) {
			t.Fatal("the API key is in the URL")
		}
	}
	if len(ids) != 3 || ids[""] {
		t.Fatalf("request IDs = %v", ids)
	}
	if got := f.requestsTo("/content/author")[0].URL.Path; got != "/content/author/author_id/"+authorID {
		t.Fatalf("author path = %s", got)
	}
	q := f.requestsTo("/content/search")[0].URL.Query()
	if q.Get("query") != "AU-ID("+authorID+")" || q.Get("view") != "STANDARD" || q.Get("sort") != "-coverDate" ||
		q.Get("suppressNavLinks") != "true" || q.Get("start") != "0" || q.Get("count") != "200" {
		t.Fatalf("search query = %v", q)
	}
	abstract := f.requestsTo("/content/abstract")[0]
	if abstract.URL.Path != "/content/abstract/eid/2-s2.0-123" || abstract.URL.Query().Get("view") != "META" {
		t.Fatalf("abstract request = %s", abstract.URL)
	}
}

func TestInstitutionTokenIsSentOnlyWhenConfigured(t *testing.T) {
	f := newFakeScopus(t)
	f.abstract = serveJSON(map[string]any{"abstracts-retrieval-response": map[string]any{"coredata": map[string]any{}}})
	_, err := f.client().Abstract(t.Context(), scopus.Work{EID: "2-s2.0-85000000001", Title: "T"})
	must(t, err)
	if _, ok := f.requests[0].Header["X-Els-Insttoken"]; ok {
		t.Fatal("institution token header sent without a token")
	}
}

func TestInvalidInputIsRejectedBeforeAnyRequest(t *testing.T) {
	f := newFakeScopus(t)
	c := f.client()
	for _, id := range []string{"", "123", "5721234567x", "5721-234-5678"} {
		if _, err := c.AuthorMetrics(t.Context(), id); !errors.Is(err, scopus.ErrInvalidAuthorID) || !errors.Is(err, scopus.ErrConfiguration) {
			t.Fatalf("%q: err = %v", id, err)
		}
		for _, err := range c.WorkPages(t.Context(), id, 0) {
			if !errors.Is(err, scopus.ErrInvalidAuthorID) {
				t.Fatalf("%q: err = %v", id, err)
			}
		}
	}
	if _, err := c.Abstract(t.Context(), scopus.Work{EID: "  "}); !errors.Is(err, scopus.ErrInvalidEID) {
		t.Fatalf("err = %v", err)
	}
	if f.count() != 0 {
		t.Fatalf("requests = %d", f.count())
	}
}

func TestNewClientValidatesConfiguration(t *testing.T) {
	if _, err := scopus.NewClient(scopus.ClientConfig{APIKey: "  "}); !errors.Is(err, scopus.ErrMissingAPIKey) {
		t.Fatalf("err = %v", err)
	}
	for _, endpoint := range []string{"ftp://example.com", "/relative", "http://"} {
		if _, err := scopus.NewClient(scopus.ClientConfig{APIKey: testKey, SearchURL: endpoint}); !errors.Is(err, scopus.ErrInvalidEndpoint) {
			t.Fatalf("%s: err = %v", endpoint, err)
		}
	}
	if _, err := scopus.NewClient(scopus.ClientConfig{APIKey: testKey}); err != nil {
		t.Fatal(err)
	}
}

func apiError(t *testing.T, err error) *scopus.APIError {
	t.Helper()
	var apiErr *scopus.APIError
	if !errors.As(err, &apiErr) {
		t.Fatalf("err = %v, want *APIError", err)
	}
	if strings.Contains(err.Error(), testKey) {
		t.Fatal("the API key leaked into the error")
	}
	return apiErr
}

func TestRateLimitIsRetryableAndHonorsRetryAfter(t *testing.T) {
	f := newFakeScopus(t)
	f.author = status(429, map[string]string{"Retry-After": "120", "X-RateLimit-Limit": "20000", "X-RateLimit-Remaining": "0", "X-RateLimit-Reset": "1900000000"})
	c := f.client()
	_, err := c.AuthorMetrics(t.Context(), authorID)
	e := apiError(t, err)
	if !e.Retryable || e.StatusCode != 429 || !e.HasRetryAfter || e.RetryAfter != 120*time.Second ||
		!errors.Is(err, scopus.ErrRateLimited) || errors.Is(err, scopus.ErrQuotaExceeded) || !strings.Contains(err.Error(), "rate limit") {
		t.Fatalf("err = %#v", e)
	}
	if !scopus.IsRetryable(err) {
		t.Fatal("IsRetryable = false")
	}
	if d, ok := scopus.RetryAfter(err); !ok || d != 120*time.Second {
		t.Fatalf("RetryAfter = %v %v", d, ok)
	}
	want := scopus.Quota{Limit: 20000, Remaining: 0, Reset: time.Unix(1900000000, 0)}
	if e.Quota != want || c.Quota() != want {
		t.Fatalf("quota = %+v / %+v", e.Quota, c.Quota())
	}
}

func TestWeeklyQuotaExhaustionIsAQuotaError(t *testing.T) {
	f := newFakeScopus(t)
	f.author = status(429, map[string]string{"X-ELS-Status": "QUOTA_EXCEEDED - Quota Exceeded"})
	_, err := f.client().AuthorMetrics(t.Context(), authorID)
	if !errors.Is(err, scopus.ErrQuotaExceeded) || !errors.Is(err, scopus.ErrRateLimited) {
		t.Fatalf("err = %v", err)
	}
}

func TestHTTPStatusesAreClassified(t *testing.T) {
	for _, test := range []struct {
		status    int
		retryable bool
		sentinel  error
		text      string
	}{
		{401, false, scopus.ErrUnauthorized, "credentials"},
		{403, false, scopus.ErrUnauthorized, "credentials"},
		{404, false, scopus.ErrNotFound, "not found"},
		{408, true, nil, "HTTP 408"},
		{418, false, nil, "HTTP 418"},
		{500, true, scopus.ErrServer, "HTTP 500"},
		{503, true, scopus.ErrServer, "HTTP 503"},
	} {
		f := newFakeScopus(t)
		f.author = status(test.status, nil)
		_, err := f.client().AuthorMetrics(t.Context(), authorID)
		e := apiError(t, err)
		if e.StatusCode != test.status || e.Retryable != test.retryable || !strings.Contains(err.Error(), test.text) {
			t.Fatalf("%d: %#v %v", test.status, e, err)
		}
		if test.sentinel != nil && !errors.Is(err, test.sentinel) {
			t.Fatalf("%d: not %v", test.status, test.sentinel)
		}
		if errors.Is(err, scopus.ErrRateLimited) {
			t.Fatalf("%d: classified as a rate limit", test.status)
		}
	}
}

func TestRetryAfterFormatsAndCaps(t *testing.T) {
	now := time.Date(2026, 12, 29, 12, 0, 0, 0, time.UTC)
	for _, test := range []struct {
		name    string
		headers map[string]string
		status  int
		want    time.Duration
		has     bool
	}{
		{"HTTP date, capped", map[string]string{"Retry-After": now.Add(2 * time.Minute).Format(http.TimeFormat)}, 429, 30 * time.Second, true},
		{"HTTP date within the cap", map[string]string{"Retry-After": now.Add(20 * time.Second).Format(http.TimeFormat)}, 429, 20 * time.Second, true},
		{"malformed", map[string]string{"Retry-After": "not-a-date"}, 429, 0, false},
		{"quota reset fallback", map[string]string{"X-RateLimit-Reset": strconv.FormatInt(now.Unix()+25, 10)}, 429, 25 * time.Second, true},
		{"Retry-After wins over the reset", map[string]string{"Retry-After": "10", "X-RateLimit-Reset": strconv.FormatInt(now.Unix()+25, 10)}, 429, 10 * time.Second, true},
		{"reset far ahead, capped", map[string]string{"X-RateLimit-Reset": strconv.FormatInt(now.Unix()+7*86400, 10)}, 429, 30 * time.Second, true},
		{"reset in the past", map[string]string{"X-RateLimit-Reset": strconv.FormatInt(now.Unix()-10, 10)}, 429, 0, true},
		{"reset not a number", map[string]string{"X-RateLimit-Reset": "soon"}, 429, 0, false},
		{"ignored on other statuses", map[string]string{"Retry-After": "30"}, 503, 0, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			f := newFakeScopus(t)
			f.author = status(test.status, test.headers)
			c := f.client(func(cfg *scopus.ClientConfig) {
				cfg.MaxRetryAfter = 30 * time.Second
				cfg.Now = func() time.Time { return now }
			})
			_, err := c.AuthorMetrics(t.Context(), authorID)
			e := apiError(t, err)
			if e.HasRetryAfter != test.has || e.RetryAfter != test.want || !e.Retryable {
				t.Fatalf("got %v %v %v", e.RetryAfter, e.HasRetryAfter, e.Retryable)
			}
		})
	}
}

func TestInvalidJSONIsRejected(t *testing.T) {
	for name, body := range map[string]string{"not JSON": "not-json", "list": "[1,2]", "trailing data": "{} {}"} {
		f := newFakeScopus(t)
		f.author = func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(body)) }
		_, err := f.client().AuthorMetrics(t.Context(), authorID)
		if !errors.Is(err, scopus.ErrInvalidResponse) || !strings.Contains(err.Error(), "invalid JSON response") || scopus.IsRetryable(err) {
			t.Fatalf("%s: err = %v", name, err)
		}
	}
}

func TestInvalidPublicationListIsRejected(t *testing.T) {
	f := newFakeScopus(t)
	f.search = serveJSON(map[string]any{"search-results": map[string]any{"opensearch:totalResults": "1", "entry": "invalid"}})
	_, err := f.client().Works(t.Context(), authorID)
	if !errors.Is(err, scopus.ErrInvalidResponse) || !strings.Contains(err.Error(), "invalid publication list") {
		t.Fatalf("err = %v", err)
	}
}

func TestConnectionFailuresAreRetryableWithoutDetails(t *testing.T) {
	f := newFakeScopus(t)
	cfg := f.config()
	f.Close()
	c, err := scopus.NewClient(cfg)
	must(t, err)

	_, err = c.AuthorMetrics(t.Context(), authorID)
	e := apiError(t, err)
	if !e.Retryable || e.StatusCode != 0 || !errors.Is(err, scopus.ErrConnection) || err.Error() != "scopus: unable to connect to Scopus" {
		t.Fatalf("err = %v", err)
	}
	if errors.Unwrap(err) == nil {
		t.Fatal("the cause is not reachable")
	}
}

func TestCanceledContextIsNotRetryable(t *testing.T) {
	f := newFakeScopus(t)
	release := make(chan struct{})
	f.author = func(w http.ResponseWriter, r *http.Request) { <-release }
	t.Cleanup(func() { close(release) })

	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	_, err := f.client().AuthorMetrics(ctx, authorID)
	if !errors.Is(err, context.DeadlineExceeded) || scopus.IsRetryable(err) || errors.Is(err, scopus.ErrConnection) {
		t.Fatalf("err = %v", err)
	}
}

// mapCache is a CacheFunc backed by a map.
type mapCache struct {
	mu    sync.Mutex
	items map[string][]byte
	keys  []string
}

func (m *mapCache) remember(ctx context.Context, key string, _ time.Duration, load func(context.Context) ([]byte, error)) ([]byte, error) {
	m.mu.Lock()
	if v, ok := m.items[key]; ok {
		m.mu.Unlock()
		return v, nil
	}
	m.mu.Unlock()
	v, err := load(ctx)
	if err != nil {
		return nil, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.items == nil {
		m.items = map[string][]byte{}
	}
	m.items[key] = v
	m.keys = append(m.keys, key)
	return v, nil
}

func TestCacheRemembersMetricsAndAbstractsButNotSearchesOrErrors(t *testing.T) {
	f := newFakeScopus(t)
	f.author = sequence(status(503, nil), serve(t, "author_sync.json"))
	f.search = serve(t, "search_article.json")
	f.abstract = serve(t, "abstract_article.json")
	cache := &mapCache{}
	c := f.client(func(cfg *scopus.ClientConfig) {
		cfg.Cache, cfg.CacheLifetime = cache.remember, time.Hour
		cfg.InstitutionToken = "institution-token"
	})

	if _, err := c.AuthorMetrics(t.Context(), authorID); !errors.Is(err, scopus.ErrServer) {
		t.Fatalf("err = %v", err)
	}
	for range 2 {
		m, err := c.AuthorMetrics(t.Context(), authorID)
		must(t, err)
		if m.CitationCount != 321 {
			t.Fatalf("metrics = %+v", m)
		}
		works, err := c.Works(t.Context(), authorID)
		must(t, err)
		_, err = c.Abstract(t.Context(), works[0])
		must(t, err)
	}
	if a, s, ab := len(f.requestsTo("/content/author")), len(f.requestsTo("/content/search")), len(f.requestsTo("/content/abstract")); a != 2 || s != 2 || ab != 1 {
		t.Fatalf("requests author=%d search=%d abstract=%d", a, s, ab)
	}
	for _, key := range cache.keys {
		if strings.Contains(key, testKey) || strings.Contains(key, "institution-token") {
			t.Fatalf("secret in cache key %q", key)
		}
	}
}

func TestConcurrentUseIsSafe(t *testing.T) {
	f := newFakeScopus(t)
	f.author = status(429, map[string]string{"X-RateLimit-Remaining": "5", "X-RateLimit-Limit": "10"})
	c := f.client()
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			_, _ = c.AuthorMetrics(t.Context(), authorID)
			_ = c.Quota()
		})
	}
	wg.Wait()
	if c.Quota().Remaining != 5 {
		t.Fatalf("quota = %+v", c.Quota())
	}
}
