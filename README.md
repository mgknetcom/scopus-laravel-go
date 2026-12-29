# Scopus for Laravel Go

[Български](README.bg.md)

A [Laravel Go](https://github.com/laravel/go-framework) package for Scopus (Elsevier) author profiles, metrics, publication discovery and authorship suggestions. It is the Laravel Go version of the PHP package [mgknetcom/scopus-laravel](https://github.com/mgknetcom/scopus-laravel) and follows the structure of Spatie's Laravel Go packages.

The package provides:

- author metrics (citations, documents, h-index, cited-by and coauthor counts, preferred name, ORCID) through the Author Retrieval API;
- complete publication discovery through paginated `AU-ID(...)` searches;
- detailed metadata by EID (Abstract Retrieval API) only for new works;
- normalized document types and a pending-authorship review workflow;
- idempotency by profile + EID, host matching through a `Matcher`, and safe repeated syncs;
- queued jobs with a shared rate limit, uniqueness and overlap protection;
- sync history, retention pruning and events;
- a Scopus client that does not depend on Laravel, and a fake for tests.

Credentials are read only from the environment. No credential is bundled.

## Installation

```sh
go get github.com/mgknetcom/scopus-laravel-go
```

List the package in `bootstrap/app.go`:

```go
import scopus "github.com/mgknetcom/scopus-laravel-go"

Packages: []laravel.Package{
	scopus.New(),
},
```

Run `laravel migrate` to create `scopus_profiles`, `scopus_suggestions` and `scopus_sync_runs`. To own the tables in the application instead, set `cfg.Migrations = false` and copy `migrations/migrations.go`.

Configure the application's `.env` (the same variables as the PHP package):

```dotenv
SCOPUS_API_KEY=
SCOPUS_INSTITUTION_TOKEN=
SCOPUS_REQUESTS_PER_MINUTE=20
SCOPUS_QUEUE=default
SCOPUS_AUTO_IMPORT=false
SCOPUS_MAX_RETRY_AFTER=3600
SCOPUS_RETRY_FOR_MINUTES=360
SCOPUS_SYNC_RUNS_RETENTION_DAYS=90
SCOPUS_RESOLVED_RETENTION_DAYS=365
SCOPUS_RAW_PAYLOAD_RETENTION_DAYS=30
```

| Variable | Default | Meaning |
|---|---|---|
| `SCOPUS_API_KEY` | empty | Sent as `X-ELS-APIKey`. Without it the application starts, and every Scopus call fails with `ErrMissingAPIKey`. |
| `SCOPUS_INSTITUTION_TOKEN` | empty | Sent as `X-ELS-Insttoken` when set. |
| `SCOPUS_AUTHOR_URL`, `SCOPUS_SEARCH_URL`, `SCOPUS_ABSTRACT_URL` | Elsevier endpoints | Must be absolute http(s) URLs, or the application does not start. |
| `SCOPUS_CONNECT_TIMEOUT`, `SCOPUS_TIMEOUT` | 5, 20 | Seconds. |
| `SCOPUS_USER_AGENT` | `mgknetcom-scopus-laravel-go/0.1` | |
| `SCOPUS_PAGE_SIZE`, `SCOPUS_MAX_RESULTS` | 200, 5000 | Search page size (STANDARD view maximum 200) and the cap per author. |
| `SCOPUS_STORE_RAW_PAYLOADS` | false | Keep the original JSON in `raw_payload`. |
| `SCOPUS_AUTO_IMPORT` | false | Import every new unmatched work at once. Enable only after setting an `Importer`. |
| `SCOPUS_QUEUE_CONNECTION`, `SCOPUS_QUEUE` | default, `default` | Where the jobs go. |
| `SCOPUS_REQUESTS_PER_MINUTE` | 20 | Shared by all workers through the application's rate limiter. |
| `SCOPUS_MAX_RETRY_AFTER` | 3600 | Seconds, cap for a `429` delay. |
| `SCOPUS_RETRY_FOR_MINUTES` | 360 | How long a job keeps retrying. |
| `SCOPUS_*_RETENTION_DAYS` | 90, 365, 30 | Defaults of `scopus:prune`. |
| `SCOPUS_CACHE_LIFETIME_IN_MINUTES` | 0 (off) | New in Go: remember author metrics and abstracts in the application cache. |
| `SCOPUS_CACHE_STORE` | default store | Cache store for the above. |

Change any setting in code after the environment is read:

```go
scopus.New(func(cfg *scopus.Config) {
	cfg.Matcher = publications.ScopusMatcher{}
	cfg.Importer = publications.ScopusImporter{}
})
```

## Host integration

The package owns the Scopus data but does not assume the names or schema of the application's user and publication models. The application supplies two adapters.

### Match existing publications

The matcher should check the DOI first, then the normalized exact title. Returning a reference marks the work as already present and avoids an abstract request and an import.

```go
cfg.Matcher = scopus.MatcherFunc(func(ctx context.Context, p scopus.Profile, w scopus.Work) (*scopus.Reference, error) {
	query := model.Query[models.Publication]()
	if w.DOI != "" {
		query = query.WhereEq("doi", w.DOI)
	} else {
		query = query.WhereRaw("lower(title) = ?", strings.ToLower(w.Title))
	}
	publication, err := query.First(ctx)
	if db.IsNotFound(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &scopus.Reference{ModelType: "publications", ModelID: publication.ID, Reason: "DOI or exact title"}, nil
})
```

### Import as a pending authorship suggestion

The importer creates the application's publication and links it to the profile owner with a pending status, so the owner reviews the authorship before it becomes visible. It runs inside the import transaction: use its `ctx` for writes.

```go
cfg.Importer = scopus.ImporterFunc(func(ctx context.Context, s scopus.Suggestion) (scopus.Reference, error) {
	publication := models.Publication{Title: s.Title, Type: hostType(s.MappedType), Source: "scopus"}
	if err := model.Create(ctx, &publication); err != nil {
		return scopus.Reference{}, err
	}
	// Attach the profile owner as a pending author...
	return scopus.Reference{ModelType: "publications", ModelID: publication.ID, Reason: "Imported from Scopus"}, nil
})
```

The imported publication must stay out of public listings until the owner accepts the authorship; that belongs to the application.

## Usage

```go
s := scopus.From(r) // a request, job or command context

profile, err := s.CreateProfile(r, "57212345678", "users", user.ID)
metrics, err := s.SyncProfile(r, profile.ID)   // stores metrics, records a run
result, err := s.Discover(r, profile.ID)       // Found, Created, Updated, Matched
pending, err := s.Suggestions(r, profile.ID, scopus.SuggestionStatusPending)
ref, err := s.ImportSuggestion(r, pending[0].ID)
err = s.IgnoreSuggestion(r, id)                 // pending -> ignored
err = s.ReopenSuggestion(r, id)                 // ignored or failed -> pending
_, err = s.QueueProfileSync(r, profile.ID)      // queue instead of running now
_, err = s.QueueDiscovery(r, profile.ID)
```

Discovery rules (the same as the PHP package):

- a work the matcher recognises is stored as `matched` without an abstract request; an `imported` or `ignored` decision is kept and only its metadata is refreshed;
- a new work gets its abstract and becomes `pending` (or is imported at once with `SCOPUS_AUTO_IMPORT`);
- a new work whose abstract can never be fetched (for example HTTP 404) is stored as `failed`;
- a known work is refreshed from the search summary without blanking values that only the abstract provided, and keeps its status;
- the search offset is saved after every page, so a retryable failure resumes at the last completed page;
- long text is cut to the column width, so an unusual title cannot abort a run.

## Commands and scheduling

```sh
laravel scopus:profiles:sync --stale=7 --limit=100
laravel scopus:profiles:sync 15
laravel scopus:works:discover --limit=100
laravel scopus:works:discover 15
laravel scopus:prune
laravel scopus:prune --runs=90 --resolved=365 --raw=30 --dry-run
```

Flags go before the profile ID. The sync and discover commands queue one unique job per profile. Schedule them in the application:

```go
Schedule: func(ctx context.Context, s *schedule.Schedule) {
	s.Command("scopus:profiles:sync --stale=7 --limit=100").Daily()
	s.Command("scopus:works:discover --limit=100").Weekly()
	s.Command("scopus:prune").DailyAt("02:30")
},
```

Run a queue worker. Jobs share one rate limit (`SCOPUS_REQUESTS_PER_MINUTE`), are unique per profile for an hour, and do not overlap for the same profile. A `429` releases the job for the delay from `Retry-After` (or Elsevier's `X-RateLimit-Reset`), capped by `SCOPUS_MAX_RETRY_AFTER`. Jobs retry for `SCOPUS_RETRY_FOR_MINUTES` instead of a fixed number of tries and fail after three errors. Errors a retry cannot fix (rejected credentials, a missing record, a missing API key) fail the job at once.

`scopus:prune` deletes finished runs and `matched` or `failed` suggestions beyond their retention and clears old raw payloads. `imported` and `ignored` suggestions are never deleted: they record a decision, and deleting one would make the next discovery offer the work again.

## Events

Listen with `laravel.Listen`:

- `ProfileSynced` after author metrics are stored;
- `WorkDiscovered` after a suggestion is created, matched, failed or refreshed (`Created` tells which);
- `SuggestionImported` after the importer's transaction commits;
- `SyncFailed` after a sync or a discovery fails (the error is stored on the profile and the run).

## The Scopus client

`Client` has no Laravel dependency and works in any Go program:

```go
c, err := scopus.NewClient(scopus.ClientConfig{APIKey: os.Getenv("SCOPUS_API_KEY")})
metrics, err := c.AuthorMetrics(ctx, "57212345678")
for page, err := range c.WorkPages(ctx, "57212345678", 0) { /* page.Works, page.NextStart */ }
work, err := c.Abstract(ctx, page.Works[0])
```

Every call takes a `context.Context`, the `*http.Client` is injectable, and errors work with `errors.Is` and `errors.As`:

| Error | When |
|---|---|
| `ErrConfiguration` (`ErrMissingAPIKey`, `ErrInvalidAuthorID`, `ErrInvalidEID`, `ErrInvalidEndpoint`, `ErrInvalidOwner`, `ErrImporterNotConfigured`) | Before any request. |
| `*APIError` with `ErrUnauthorized` (401, 403), `ErrNotFound` (404), `ErrRateLimited` (429), `ErrQuotaExceeded` (429 with `X-ELS-Status: QUOTA_EXCEEDED`), `ErrServer` (5xx), `ErrInvalidResponse`, `ErrConnection` | Scopus did not give a usable answer. `Retryable`, `RetryAfter`, `HasRetryAfter` and `Quota` (from the `X-RateLimit-*` headers) are on the error. |

`IsRetryable(err)` and `RetryAfter(err)` are shortcuts. Error messages never contain the API key, the institution token or network details.

## Testing an application

Replace Scopus with the in-memory fake:

```go
api := scopus.NewFakeAPI(0).
	SetMetrics("57212345678", scopus.AuthorMetrics{CitationCount: 120}).
	SetWorks("57212345678", scopus.Work{EID: "2-s2.0-1", Title: "A paper"}).
	Fail("abstract:2-s2.0-1", scopus.NewStatusError(429, time.Minute))

client := laraveltest.New(t, laravel.Options{
	Packages: []laravel.Package{scopus.New(func(cfg *scopus.Config) { cfg.API = api })},
})
```

`api.Calls()` lists the calls made. Jobs can be tested with `client.Attempt(scopus.SyncProfileJob{ProfileID: id})`, and dispatches with `queuetest.New`.

## Mapping from the PHP package

| Laravel (PHP) | Laravel Go |
|---|---|
| `ScopusServiceProvider`, `config/scopus-laravel.php` | `scopus.New(...)`, `Config` filled from the same `SCOPUS_*` variables |
| Container bindings for `PublicationMatcher`, `SuggestionImporter` | `Config.Matcher`, `Config.Importer` (`MatcherFunc`, `ImporterFunc`) |
| `ScopusApiClient`, `ScopusResponseMapper` | `Client` (no Laravel dependency) |
| `ScopusIntegration` | `Scopus` service (`scopus.From(ctx)`) |
| `ImportSuggestion` action | `Scopus.ImportSuggestion` |
| Eloquent models | `Profile`, `Suggestion`, `SyncRun` structs with `TableName` |
| Published migration stub | `migrations.All`, registered automatically |
| `SyncScopusProfile`, `DiscoverScopusWorks` jobs | `SyncProfileJob`, `DiscoverWorksJob` |
| `RateLimited`, `WithoutOverlapping`, `ShouldBeUnique`, `retryUntil`, `maxExceptions` | `rate.Attempt`, a cache lock, `UniqueFor`, `RetryFor`, `MaxErrors` |
| Artisan commands | The same command names on `laravel` |
| Laravel events | The same event names, dispatched with `event.Dispatch` |
| `ScopusApiException`, `ScopusConfigurationException` | `*APIError` and `ErrConfiguration` sentinels |
| `Http::fake()` in tests | `FakeAPI`, or `httptest` with `Config.HTTPClient` |

## Not ported

- **Filament administration** (profile and suggestion resources, Bulgarian action labels). Laravel Go has no Filament. Every action it offered (sync, discover, import, ignore, reopen) is a method of the service, so an application can build its own screens.
- **Owner validation through the Eloquent morph map.** Go has no morph map: `CreateProfile` checks that the owner type and ID are given together, and the application checks that the owner exists. `ownerLabel()` is left to the application.
- **`vendor:publish` of config and migrations.** Settings live in `Config`; to own the tables, set `Migrations = false` and copy the migrations.

Added in Go: optional caching of author metrics and abstracts, the `Quota` from the `X-RateLimit-*` headers, `ErrQuotaExceeded`, and `FakeAPI`.

## API use

The package follows Elsevier's documented Scopus Search, Abstract Retrieval and Author Retrieval APIs. Search uses the STANDARD view (up to 200 records per page) and sends `X-ELS-APIKey`, optional `X-ELS-Insttoken` and a unique `X-ELS-ReqId` as headers.

- [Scopus Search API](https://dev.elsevier.com/documentation/SCOPUSSearchAPI.wadl)
- [Abstract Retrieval API](https://dev.elsevier.com/documentation/AbstractRetrievalAPI.wadl)
- [Scopus API limits](https://dev.elsevier.com/api_key_settings.html)

When showing Scopus citation counts publicly, the application is responsible for any required Scopus attribution and links under Elsevier's API terms.

## Development

Requires Go 1.27 and `go.laravel.com` v0.7.0. All checks run in Docker, so Go does not have to be installed:

```sh
git config core.hooksPath .githooks   # once per clone: run the checks before every push
make check                            # gofmt, go mod tidy, vet, staticcheck, tests with -race, govulncheck, no long dashes
make test
make fmt
```

Tests use `httptest` servers, the fixtures in `testdata/` (from the PHP package's tests) and an in-memory SQLite database. They never call the live Elsevier API. GitHub Actions runs the same checks only for pull requests and version tags, and a `v*.*.*` tag creates a GitHub release from its CHANGELOG section.

## Security

See [SECURITY.md](SECURITY.md). Report vulnerabilities privately through GitHub.

## License

MIT. See [LICENSE.md](LICENSE.md).
