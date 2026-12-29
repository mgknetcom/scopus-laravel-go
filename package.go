package scopus

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	laravel "go.laravel.com"
	"go.laravel.com/cache"

	"github.com/mgknetcom/scopus-laravel-go/migrations"
)

// Config holds the package settings. Register fills it from the same
// environment variables as the Laravel package, then applies the
// callbacks given to New.
type Config struct {
	// APIKey (SCOPUS_API_KEY) and InstitutionToken
	// (SCOPUS_INSTITUTION_TOKEN) are sent as headers. Without an API key
	// the application still starts, and every Scopus call fails with
	// ErrMissingAPIKey.
	APIKey           string
	InstitutionToken string

	// Endpoints: SCOPUS_AUTHOR_URL, SCOPUS_SEARCH_URL, SCOPUS_ABSTRACT_URL.
	AuthorURL   string
	SearchURL   string
	AbstractURL string

	// HTTP settings: SCOPUS_CONNECT_TIMEOUT and SCOPUS_TIMEOUT in seconds
	// (5 and 20), SCOPUS_USER_AGENT. HTTPClient replaces the default client.
	ConnectTimeout time.Duration
	Timeout        time.Duration
	UserAgent      string
	HTTPClient     *http.Client

	// Discovery: SCOPUS_PAGE_SIZE (200), SCOPUS_MAX_RESULTS (5000),
	// SCOPUS_STORE_RAW_PAYLOADS (false) and SCOPUS_AUTO_IMPORT (false).
	// Enable AutoImport only after setting Importer.
	PageSize         int
	MaxResults       int
	StoreRawPayloads bool
	AutoImport       bool

	// Queue: SCOPUS_QUEUE_CONNECTION (default connection), SCOPUS_QUEUE
	// ("default"), SCOPUS_REQUESTS_PER_MINUTE (20, shared by all workers),
	// SCOPUS_MAX_RETRY_AFTER in seconds (3600) and SCOPUS_RETRY_FOR_MINUTES
	// (360).
	QueueConnection   string
	Queue             string
	RequestsPerMinute int
	MaxRetryAfter     time.Duration
	RetryFor          time.Duration

	// Retention in days for scopus:prune: SCOPUS_SYNC_RUNS_RETENTION_DAYS
	// (90), SCOPUS_RESOLVED_RETENTION_DAYS (365) and
	// SCOPUS_RAW_PAYLOAD_RETENTION_DAYS (30).
	SyncRunsRetentionDays            int
	ResolvedSuggestionsRetentionDays int
	RawPayloadsRetentionDays         int

	// Caching of author metrics and abstracts, which the Laravel package
	// does not have: SCOPUS_CACHE_LIFETIME_IN_MINUTES (0, off) and
	// SCOPUS_CACHE_STORE (the default store). Cache replaces the
	// application cache.
	CacheLifetime time.Duration
	CacheStore    string
	Cache         CacheFunc

	// API replaces the Scopus client, for example with a *FakeAPI in tests.
	API API
	// Matcher finds works that already exist in the application. Nil
	// matches nothing.
	Matcher Matcher
	// Importer turns a suggestion into an application record. Nil makes
	// every import fail with ErrImporterNotConfigured.
	Importer Importer

	// Migrations registers the package migrations (true). Set it to false
	// to copy and own the tables in the application instead.
	Migrations bool
}

// Matcher recognises a work that the application already stores. Match by
// DOI first, then by the normalized exact title. Return nil when there is no
// match.
type Matcher interface {
	Match(ctx context.Context, profile Profile, work Work) (*Reference, error)
}

// MatcherFunc adapts a function to Matcher.
type MatcherFunc func(ctx context.Context, profile Profile, work Work) (*Reference, error)

// Match calls f.
func (f MatcherFunc) Match(ctx context.Context, profile Profile, work Work) (*Reference, error) {
	return f(ctx, profile, work)
}

// Importer creates the application record for a suggestion, for example a
// publication linked to the profile owner as a pending authorship. It runs
// inside the database transaction of the import, so use ctx for writes.
type Importer interface {
	Import(ctx context.Context, suggestion Suggestion) (Reference, error)
}

// ImporterFunc adapts a function to Importer.
type ImporterFunc func(ctx context.Context, suggestion Suggestion) (Reference, error)

// Import calls f.
func (f ImporterFunc) Import(ctx context.Context, suggestion Suggestion) (Reference, error) {
	return f(ctx, suggestion)
}

// Package installs the Scopus integration in a Laravel Go application.
type Package struct{ configure []func(*Config) }

// New returns the package. Each configure function changes the settings
// after they are read from the environment.
func New(configure ...func(*Config)) *Package { return &Package{configure: configure} }

// Register reads the settings and installs the service, jobs, commands and
// migrations. It is repeatable and never contacts Scopus.
func (p *Package) Register(app *laravel.Registrar) error {
	env := app.Env()
	cfg := Config{
		APIKey:                           env.String("SCOPUS_API_KEY", ""),
		InstitutionToken:                 env.String("SCOPUS_INSTITUTION_TOKEN", ""),
		AuthorURL:                        env.String("SCOPUS_AUTHOR_URL", DefaultAuthorURL),
		SearchURL:                        env.String("SCOPUS_SEARCH_URL", DefaultSearchURL),
		AbstractURL:                      env.String("SCOPUS_ABSTRACT_URL", DefaultAbstractURL),
		ConnectTimeout:                   time.Duration(env.Int("SCOPUS_CONNECT_TIMEOUT", 5)) * time.Second,
		Timeout:                          time.Duration(env.Int("SCOPUS_TIMEOUT", 20)) * time.Second,
		UserAgent:                        env.String("SCOPUS_USER_AGENT", DefaultUserAgent),
		PageSize:                         env.Int("SCOPUS_PAGE_SIZE", DefaultPageSize),
		MaxResults:                       env.Int("SCOPUS_MAX_RESULTS", DefaultMaxResults),
		StoreRawPayloads:                 env.Bool("SCOPUS_STORE_RAW_PAYLOADS", false),
		AutoImport:                       env.Bool("SCOPUS_AUTO_IMPORT", false),
		QueueConnection:                  env.String("SCOPUS_QUEUE_CONNECTION", ""),
		Queue:                            env.String("SCOPUS_QUEUE", "default"),
		RequestsPerMinute:                env.Int("SCOPUS_REQUESTS_PER_MINUTE", 20),
		MaxRetryAfter:                    time.Duration(env.Int("SCOPUS_MAX_RETRY_AFTER", 3600)) * time.Second,
		RetryFor:                         time.Duration(env.Int("SCOPUS_RETRY_FOR_MINUTES", 360)) * time.Minute,
		SyncRunsRetentionDays:            env.Int("SCOPUS_SYNC_RUNS_RETENTION_DAYS", 90),
		ResolvedSuggestionsRetentionDays: env.Int("SCOPUS_RESOLVED_RETENTION_DAYS", 365),
		RawPayloadsRetentionDays:         env.Int("SCOPUS_RAW_PAYLOAD_RETENTION_DAYS", 30),
		CacheLifetime:                    time.Duration(env.Int("SCOPUS_CACHE_LIFETIME_IN_MINUTES", 0)) * time.Minute,
		CacheStore:                       env.String("SCOPUS_CACHE_STORE", ""),
		Migrations:                       true,
	}
	for _, change := range p.configure {
		change(&cfg)
	}
	if cfg.SyncRunsRetentionDays < 0 || cfg.ResolvedSuggestionsRetentionDays < 0 || cfg.RawPayloadsRetentionDays < 0 {
		return errors.New("scopus: retention days must not be negative")
	}
	if cfg.CacheLifetime < 0 || cfg.MaxRetryAfter < 0 || cfg.RetryFor < 0 || cfg.ConnectTimeout < 0 || cfg.Timeout < 0 {
		return errors.New("scopus: durations must not be negative")
	}
	cfg.MaxRetryAfter = max(cfg.MaxRetryAfter, time.Second)
	cfg.RetryFor = max(cfg.RetryFor, time.Minute)
	cfg.RequestsPerMinute = max(cfg.RequestsPerMinute, 1)
	if cfg.CacheLifetime > 0 && cfg.Cache == nil {
		cfg.Cache = LaravelCache(cfg.CacheStore)
	}

	service := &Scopus{cfg: cfg, api: cfg.API}
	if service.api == nil && cfg.APIKey != "" {
		client, err := NewClient(ClientConfig{
			APIKey:           cfg.APIKey,
			InstitutionToken: cfg.InstitutionToken,
			AuthorURL:        cfg.AuthorURL,
			SearchURL:        cfg.SearchURL,
			AbstractURL:      cfg.AbstractURL,
			HTTPClient:       cfg.HTTPClient,
			ConnectTimeout:   cfg.ConnectTimeout,
			Timeout:          cfg.Timeout,
			UserAgent:        cfg.UserAgent,
			PageSize:         cfg.PageSize,
			MaxResults:       cfg.MaxResults,
			MaxRetryAfter:    cfg.MaxRetryAfter,
			StoreRawPayloads: cfg.StoreRawPayloads,
			Cache:            cfg.Cache,
			CacheLifetime:    cfg.CacheLifetime,
		})
		if err != nil {
			return fmt.Errorf("scopus: %w", err)
		}
		service.api = client
	}

	app.Services(service)
	app.Jobs(SyncProfileJob{}, DiscoverWorksJob{})
	app.Commands(&syncProfilesCommand{}, &discoverWorksCommand{}, &pruneCommand{})
	if cfg.Migrations {
		app.Migrations(migrations.All...)
	}
	return nil
}

// From returns the Scopus service installed in ctx's application. Pass a
// request, job or command context.
func From(ctx context.Context) *Scopus { return laravel.ServicesOf[*Scopus](ctx) }

// LaravelCache remembers responses in the application cache: the default
// store when store is empty, or the named store. It must be called with a
// Laravel application context.
func LaravelCache(store string) CacheFunc {
	return func(ctx context.Context, key string, ttl time.Duration, load func(context.Context) ([]byte, error)) ([]byte, error) {
		if store == "" {
			return cache.Remember(ctx, key, ttl, load)
		}
		return cache.Use(store).Remember[[]byte](ctx, key, ttl, load)
	}
}

var _ laravel.Package = (*Package)(nil)
