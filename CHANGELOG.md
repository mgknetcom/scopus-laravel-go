# Changelog

All notable changes to this package are documented here. The format follows
[Keep a Changelog](https://keepachangelog.com/en/1.1.0/) and the package uses
[Semantic Versioning](https://semver.org/).

## [Unreleased]

## [0.1.0] - 2026-12-29

### Added

- First Laravel Go version of `mgknetcom/scopus-laravel` 2.0.0: a
  `laravel.Package` with settings from the same `SCOPUS_*` environment
  variables, the `Scopus` service (`scopus.From`), the `scopus_profiles`,
  `scopus_suggestions` and `scopus_sync_runs` migrations, `SyncProfileJob`
  and `DiscoverWorksJob`, the `scopus:profiles:sync`, `scopus:works:discover`
  and `scopus:prune` commands, and the `ProfileSynced`, `WorkDiscovered`,
  `SuggestionImported` and `SyncFailed` events.
- Author metrics, paginated and resumable publication discovery, abstract
  retrieval for new works, host matching and importing through `Matcher` and
  `Importer`, automatic import, ignore and reopen, and retention pruning that
  keeps imported and ignored decisions, all with the behavior of the PHP
  package.
- Jobs share one rate limit, are unique per profile, do not overlap, are
  released for the `Retry-After` or `X-RateLimit-Reset` delay on `429`, retry
  for a time window, and fail at once on errors a retry cannot fix.
- `Client`, a Scopus client without a Laravel dependency: `context.Context`
  on every call, injectable `*http.Client`, typed results and errors that
  work with `errors.Is` and `errors.As`, including rate limits with the
  delay and the quota from the `X-RateLimit-*` headers.
- Optional caching of author metrics and abstracts in the application cache.
- `FakeAPI` and `NewStatusError` for tests of applications.

### Not ported

- The Filament administration. Its actions are methods of the service.

[Unreleased]: https://github.com/mgknetcom/scopus-laravel-go/compare/v0.1.0...HEAD
[0.1.0]: https://github.com/mgknetcom/scopus-laravel-go/releases/tag/v0.1.0
