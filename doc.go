// Package scopus integrates Scopus (Elsevier) author profiles, metrics,
// publication discovery and authorship suggestions with Laravel Go.
//
// It is the Laravel Go version of the PHP package mgknetcom/scopus-laravel.
// Install it with laravel.Options.Packages:
//
//	Packages: []laravel.Package{scopus.New()},
//
// The package adds a service (From), two queued jobs, the console commands
// scopus:profiles:sync, scopus:works:discover and scopus:prune, the
// scopus_profiles, scopus_suggestions and scopus_sync_runs tables, and the
// events ProfileSynced, WorkDiscovered, SuggestionImported and SyncFailed.
//
// Underneath is a Client that does not depend on Laravel. It calls three
// Elsevier endpoints (all GET, JSON):
//
//   - Author Retrieval: https://api.elsevier.com/content/author/author_id/{id}
//   - Scopus Search: https://api.elsevier.com/content/search/scopus
//     with query=AU-ID(id), view=STANDARD and sort=-coverDate
//   - Abstract Retrieval: https://api.elsevier.com/content/abstract/eid/{eid}
//     with view=META
//
// Every request sends the X-ELS-APIKey header, the optional X-ELS-Insttoken
// header and a unique X-ELS-ReqId. The API key is never part of a URL, an
// error message or a cache key.
package scopus
