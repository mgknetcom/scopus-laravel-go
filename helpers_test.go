package scopus_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	scopus "github.com/mgknetcom/scopus-laravel-go"
)

// testKey is a placeholder, not a real Elsevier key.
const testKey = "test-key-not-real"

const authorID = "57212345678"

// fakeScopus is an httptest server standing in for api.elsevier.com. Each
// handler answers one endpoint; requests are recorded.
type fakeScopus struct {
	*httptest.Server
	t testing.TB

	mu       sync.Mutex
	requests []*http.Request
	author   http.HandlerFunc
	search   http.HandlerFunc
	abstract http.HandlerFunc
}

func newFakeScopus(t testing.TB) *fakeScopus {
	t.Helper()
	f := &fakeScopus{t: t}
	f.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		f.requests = append(f.requests, r.Clone(r.Context()))
		var handler http.HandlerFunc
		switch {
		case strings.HasPrefix(r.URL.Path, "/content/author/author_id/"):
			handler = f.author
		case r.URL.Path == "/content/search/scopus":
			handler = f.search
		case strings.HasPrefix(r.URL.Path, "/content/abstract/eid/"):
			handler = f.abstract
		}
		f.mu.Unlock()
		if handler == nil {
			http.NotFound(w, r)
			return
		}
		handler(w, r)
	}))
	t.Cleanup(f.Close)
	return f
}

func (f *fakeScopus) requestsTo(prefix string) []*http.Request {
	f.mu.Lock()
	defer f.mu.Unlock()
	var matched []*http.Request
	for _, r := range f.requests {
		if strings.HasPrefix(r.URL.Path, prefix) {
			matched = append(matched, r)
		}
	}
	return matched
}

func (f *fakeScopus) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.requests)
}

func (f *fakeScopus) config(change ...func(*scopus.ClientConfig)) scopus.ClientConfig {
	cfg := scopus.ClientConfig{
		APIKey:      testKey,
		AuthorURL:   f.URL + "/content/author/author_id",
		SearchURL:   f.URL + "/content/search/scopus",
		AbstractURL: f.URL + "/content/abstract/eid",
		HTTPClient:  f.Client(),
	}
	for _, c := range change {
		c(&cfg)
	}
	return cfg
}

func (f *fakeScopus) client(change ...func(*scopus.ClientConfig)) *scopus.Client {
	f.t.Helper()
	c, err := scopus.NewClient(f.config(change...))
	if err != nil {
		f.t.Fatal(err)
	}
	return c
}

func fixture(t testing.TB, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// serve answers with a fixture file.
func serve(t testing.TB, name string) http.HandlerFunc {
	body := fixture(t, name)
	return func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(body)
	}
}

// serveJSON answers with value encoded as JSON.
func serveJSON(value any) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(value)
	}
}

// status answers with an empty JSON body, a status and headers.
func status(code int, headers map[string]string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		for k, v := range headers {
			w.Header().Set(k, v)
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(code)
		_, _ = w.Write([]byte("{}"))
	}
}

// sequence answers with each handler in turn and repeats the last one.
func sequence(handlers ...http.HandlerFunc) http.HandlerFunc {
	var mu sync.Mutex
	i := 0
	return func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		h := handlers[min(i, len(handlers)-1)]
		i++
		mu.Unlock()
		h(w, r)
	}
}

// page builds a search response.
func page(total string, entries ...map[string]any) map[string]any {
	list := make([]any, len(entries))
	for i, e := range entries {
		list[i] = e
	}
	return map[string]any{"search-results": map[string]any{"opensearch:totalResults": total, "entry": list}}
}

func entry(eid, title string) map[string]any {
	return map[string]any{"eid": eid, "dc:title": title}
}

func must(t testing.TB, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}
