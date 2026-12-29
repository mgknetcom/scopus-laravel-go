package scopus_test

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	scopus "github.com/mgknetcom/scopus-laravel-go"
	laravel "go.laravel.com"
	"go.laravel.com/config"
	"go.laravel.com/db"
	"go.laravel.com/db/sqlite"
	"go.laravel.com/eventtest"
	"go.laravel.com/laraveltest"
	"go.laravel.com/routing"
	"go.laravel.com/web"
)

// newApp builds an application with the package, an in-memory SQLite
// database and the package migrations.
func newApp(t testing.TB, pkg laravel.Package, with ...laraveltest.Option) *laraveltest.Client {
	t.Helper()
	with = append([]laraveltest.Option{
		laraveltest.Env(map[string]string{"DATABASE_URL": "sqlite::memory:"}),
		laraveltest.RefreshDatabase,
	}, with...)
	return laraveltest.New(t, laravel.Options{
		Drivers:  []db.Driver{sqlite.Driver},
		Packages: []laravel.Package{pkg},
		Routes: laravel.Routes{Bare: func(r *routing.Router, _ *config.Config) {
			r.Get("/scopus/config", func(r *web.Request) *web.Response {
				cfg := scopus.From(r).Config()
				return web.Text(cfg.Queue + "|" + cfg.AuthorURL)
			})
		}},
	}, with...)
}

// scopusApp installs the package against a fake Scopus server.
func scopusApp(t testing.TB, f *fakeScopus, change ...func(*scopus.Config)) *laraveltest.Client {
	t.Helper()
	return newApp(t, scopus.New(append([]func(*scopus.Config){func(cfg *scopus.Config) {
		cfg.APIKey = testKey
		cfg.AuthorURL = f.URL + "/content/author/author_id"
		cfg.SearchURL = f.URL + "/content/search/scopus"
		cfg.AbstractURL = f.URL + "/content/abstract/eid"
		cfg.HTTPClient = f.Client()
	}}, change...)...))
}

func createProfile(t testing.TB, app *laraveltest.Client) scopus.Profile {
	t.Helper()
	profile, err := scopus.From(app.Context()).CreateProfile(app.Context(), authorID, "", 0)
	must(t, err)
	return profile
}

func TestEnvironmentDefaultsAndApplicationOverrides(t *testing.T) {
	pkg := scopus.New()
	first := newApp(t, pkg)
	first.Get("/scopus/config").AssertOK().AssertSee("default|" + scopus.DefaultAuthorURL)

	second := newApp(t, pkg, laraveltest.Env(map[string]string{"SCOPUS_QUEUE": "scopus", "SCOPUS_AUTHOR_URL": "https://example.test/author"}))
	second.Get("/scopus/config").AssertOK().AssertSee("scopus|https://example.test/author")

	override := newApp(t, scopus.New(func(cfg *scopus.Config) { cfg.Queue = "code" }), laraveltest.Env(map[string]string{"SCOPUS_QUEUE": "env"}))
	override.Get("/scopus/config").AssertOK().AssertSee("code|")

	cfg := scopus.From(first.Context()).Config()
	if cfg.PageSize != 200 || cfg.MaxResults != 5000 || cfg.RequestsPerMinute != 20 || cfg.MaxRetryAfter != time.Hour ||
		cfg.RetryFor != 6*time.Hour || cfg.SyncRunsRetentionDays != 90 || cfg.ResolvedSuggestionsRetentionDays != 365 ||
		cfg.RawPayloadsRetentionDays != 30 || cfg.CacheLifetime != 0 || cfg.AutoImport || !cfg.Migrations {
		t.Fatalf("defaults = %+v", cfg)
	}
}

func TestInvalidSettingsStopTheApplication(t *testing.T) {
	for name, change := range map[string]func(*scopus.Config){
		"endpoint":  func(cfg *scopus.Config) { cfg.APIKey, cfg.SearchURL = testKey, "not a url" },
		"retention": func(cfg *scopus.Config) { cfg.RawPayloadsRetentionDays = -1 },
		"duration":  func(cfg *scopus.Config) { cfg.CacheLifetime = -time.Minute },
	} {
		_, err := laravel.New(laravel.Options{Config: laraveltest.Config(), Env: config.NewEnv(nil), Packages: []laravel.Package{scopus.New(change)}})
		if err == nil {
			t.Fatalf("%s: the application started", name)
		}
	}
}

func TestMissingAPIKeyFailsTheSyncInsteadOfTheApplication(t *testing.T) {
	app := newApp(t, scopus.New())
	events := eventtest.New(app)
	service := scopus.From(app.Context())
	if service.API() != nil {
		t.Fatal("a client exists without an API key")
	}
	profile := createProfile(t, app)

	_, err := service.SyncProfile(app.Context(), profile.ID)
	if !errors.Is(err, scopus.ErrMissingAPIKey) {
		t.Fatalf("err = %v", err)
	}
	stored, err := service.Profile(app.Context(), profile.ID)
	must(t, err)
	if stored.SyncStatus != scopus.SyncStatusFailed || stored.SyncError == nil || !strings.Contains(*stored.SyncError, "API key") {
		t.Fatalf("profile = %+v", stored)
	}
	events.AssertDispatchedTimes[scopus.SyncFailed](1)
}

func TestProfilesValidateTheAuthorAndTheOwner(t *testing.T) {
	app := newApp(t, scopus.New())
	service := scopus.From(app.Context())
	if _, err := service.CreateProfile(app.Context(), "12", "", 0); !errors.Is(err, scopus.ErrInvalidAuthorID) {
		t.Fatalf("err = %v", err)
	}
	if _, err := service.CreateProfile(app.Context(), authorID, "users", 0); !errors.Is(err, scopus.ErrInvalidOwner) {
		t.Fatalf("err = %v", err)
	}
	profile, err := service.CreateProfile(app.Context(), " "+authorID+" ", "users", 7)
	must(t, err)
	if profile.AuthorID != authorID || *profile.OwnerType != "users" || *profile.OwnerID != 7 || profile.SyncStatus != scopus.SyncStatusIdle {
		t.Fatalf("profile = %+v", profile)
	}
	if _, err := service.Profile(app.Context(), 999); !errors.Is(err, scopus.ErrProfileNotFound) {
		t.Fatalf("err = %v", err)
	}
}

func TestSyncProfileStoresAuthorMetrics(t *testing.T) {
	f := newFakeScopus(t)
	f.author = serve(t, "author_sync.json")
	app := scopusApp(t, f)
	events := eventtest.New(app)
	profile := createProfile(t, app)

	metrics, err := scopus.From(app.Context()).SyncProfile(app.Context(), profile.ID)
	must(t, err)
	if metrics.CitationCount != 321 {
		t.Fatalf("metrics = %+v", metrics)
	}
	stored, err := scopus.From(app.Context()).Profile(app.Context(), profile.ID)
	must(t, err)
	if stored.CitationCount != 321 || stored.DocumentCount != 25 || *stored.HIndex != 11 || *stored.CitedByCount != 88 ||
		*stored.CoauthorCount != 17 || *stored.IndexedName != "Ivanov I." || stored.GivenName != nil ||
		stored.SyncStatus != scopus.SyncStatusSuccess || stored.LastSyncedAt == nil || stored.LastAttemptAt == nil {
		t.Fatalf("profile = %+v", stored)
	}
	app.AssertDatabaseHas(scopus.SyncRunsTable, db.Values{"operation": "profile", "status": "success"})
	events.AssertDispatched(func(e scopus.ProfileSynced) bool {
		return e.Profile.ID == profile.ID && e.Metrics.CitationCount == 321 && e.Run.Status == scopus.SyncStatusSuccess && e.Run.FinishedAt != nil
	})
}

func TestDiscoveryCreatesDetailedPendingSuggestionsIdempotently(t *testing.T) {
	f := newFakeScopus(t)
	updated := strings.Replace(string(fixture(t, "search_article.json")), `"citedby-count": "7"`, `"citedby-count": "8"`, 1)
	f.search = sequence(serve(t, "search_article.json"), func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(updated)) })
	f.abstract = serve(t, "abstract_article.json")
	app := scopusApp(t, f)
	events := eventtest.New(app)
	service := scopus.From(app.Context())
	profile := createProfile(t, app)

	first, err := service.Discover(app.Context(), profile.ID)
	must(t, err)
	second, err := service.Discover(app.Context(), profile.ID)
	must(t, err)

	if first != (scopus.DiscoveryResult{Found: 1, Created: 1}) || second != (scopus.DiscoveryResult{Found: 1, Updated: 1}) {
		t.Fatalf("results = %+v %+v", first, second)
	}
	app.AssertDatabaseCount(scopus.SuggestionsTable, 1)
	suggestions, err := service.Suggestions(app.Context(), profile.ID)
	must(t, err)
	s := suggestions[0]
	if s.Status != scopus.SuggestionStatusPending || *s.Authors != "Ivanov, I." || s.CitationCount != 8 || *s.DOI != "10.1000/example" ||
		s.MappedType != scopus.DocumentArticle || *s.Year != 2024 || *s.Conference != "Journal of Tests" || !s.Pending() {
		t.Fatalf("suggestion = %+v", s)
	}
	if f.count() != 3 {
		t.Fatalf("requests = %d, want two searches and one abstract", f.count())
	}
	events.AssertDispatchedTimes[scopus.WorkDiscovered](2)
	events.AssertDispatched(func(e scopus.WorkDiscovered) bool { return e.Created })
	events.AssertDispatched(func(e scopus.WorkDiscovered) bool { return !e.Created })
	app.AssertDatabaseHas(scopus.SyncRunsTable, db.Values{"operation": "discovery", "status": "success", "found_count": 1, "created_count": 1})
}

func TestImportingAPendingSuggestionCallsTheImporterOnce(t *testing.T) {
	f := newFakeScopus(t)
	f.search = serve(t, "search_article.json")
	f.abstract = serve(t, "abstract_article.json")
	calls := 0
	app := scopusApp(t, f, func(cfg *scopus.Config) {
		cfg.Importer = scopus.ImporterFunc(func(_ context.Context, s scopus.Suggestion) (scopus.Reference, error) {
			calls++
			return scopus.Reference{ModelType: "publications", ModelID: 99, Reason: "Pending authorship created"}, nil
		})
	})
	events := eventtest.New(app)
	service := scopus.From(app.Context())
	profile := createProfile(t, app)
	_, err := service.Discover(app.Context(), profile.ID)
	must(t, err)
	suggestions, err := service.Suggestions(app.Context(), profile.ID)
	must(t, err)

	first, err := service.ImportSuggestion(app.Context(), suggestions[0].ID)
	must(t, err)
	again, err := service.ImportSuggestion(app.Context(), suggestions[0].ID)
	must(t, err)
	if calls != 1 || first.ModelID != 99 || again.Reason != "Already imported" || again.ModelID != 99 {
		t.Fatalf("calls = %d, first = %+v, again = %+v", calls, first, again)
	}
	app.AssertDatabaseHas(scopus.SuggestionsTable, db.Values{"status": "imported", "imported_model_type": "publications", "imported_model_id": 99, "match_reason": "Pending authorship created"})
	events.AssertDispatchedTimes[scopus.SuggestionImported](1)

	if _, err := service.ImportSuggestion(app.Context(), 12345); !errors.Is(err, scopus.ErrSuggestionNotFound) {
		t.Fatalf("err = %v", err)
	}
}

func TestImportWithoutAnImporterIsAConfigurationError(t *testing.T) {
	api := scopus.NewFakeAPI(0).SetWorks(authorID, scopus.Work{EID: "2-s2.0-1", Title: "T", MappedType: scopus.DocumentOther})
	app := newApp(t, scopus.New(func(cfg *scopus.Config) { cfg.API = api }))
	service := scopus.From(app.Context())
	profile := createProfile(t, app)
	_, err := service.Discover(app.Context(), profile.ID)
	must(t, err)
	suggestions, err := service.Suggestions(app.Context(), profile.ID)
	must(t, err)
	if _, err := service.ImportSuggestion(app.Context(), suggestions[0].ID); !errors.Is(err, scopus.ErrImporterNotConfigured) || !errors.Is(err, scopus.ErrConfiguration) {
		t.Fatalf("err = %v", err)
	}
}

func TestImporterFailureRollsBack(t *testing.T) {
	api := scopus.NewFakeAPI(0).SetWorks(authorID, scopus.Work{EID: "2-s2.0-1", Title: "T", MappedType: scopus.DocumentOther})
	boom := errors.New("host failure")
	app := newApp(t, scopus.New(func(cfg *scopus.Config) {
		cfg.API = api
		cfg.Importer = scopus.ImporterFunc(func(ctx context.Context, s scopus.Suggestion) (scopus.Reference, error) {
			if _, err := db.Table(scopus.SuggestionsTable).WhereEq("id", s.ID).Update(ctx, db.Values{"title": "changed in the transaction"}); err != nil {
				return scopus.Reference{}, err
			}
			return scopus.Reference{}, boom
		})
	}))
	events := eventtest.New(app)
	service := scopus.From(app.Context())
	profile := createProfile(t, app)
	_, err := service.Discover(app.Context(), profile.ID)
	must(t, err)
	suggestions, err := service.Suggestions(app.Context(), profile.ID)
	must(t, err)
	if _, err := service.ImportSuggestion(app.Context(), suggestions[0].ID); !errors.Is(err, boom) {
		t.Fatalf("err = %v", err)
	}
	app.AssertDatabaseHas(scopus.SuggestionsTable, db.Values{"status": "pending", "title": "T", "imported_model_id": nil})
	events.AssertNotDispatched[scopus.SuggestionImported]()
}

func TestMatchedWorksSkipTheAbstractRequest(t *testing.T) {
	f := newFakeScopus(t)
	f.search = serveJSON(page("1", map[string]any{"eid": "2-s2.0-321", "dc:title": "Already stored paper", "prism:doi": "10.1000/stored"}))
	var seen scopus.Work
	app := scopusApp(t, f, func(cfg *scopus.Config) {
		cfg.Matcher = scopus.MatcherFunc(func(_ context.Context, p scopus.Profile, w scopus.Work) (*scopus.Reference, error) {
			seen = w
			return &scopus.Reference{ModelType: "publications", ModelID: 42, Reason: "Matched by DOI"}, nil
		})
	})
	service := scopus.From(app.Context())
	profile := createProfile(t, app)

	result, err := service.Discover(app.Context(), profile.ID)
	must(t, err)
	if result.Matched != 1 || result.Created != 0 || f.count() != 1 || seen.DOI != "10.1000/stored" {
		t.Fatalf("result = %+v, requests = %d", result, f.count())
	}
	suggestions, err := service.Suggestions(app.Context(), profile.ID)
	must(t, err)
	s := suggestions[0]
	if s.Status != scopus.SuggestionStatusMatched || *s.ImportedModelType != "publications" || *s.ImportedModelID != 42 ||
		*s.MatchReason != "Matched by DOI" || s.ResolvedAt == nil {
		t.Fatalf("suggestion = %+v", s)
	}
}

func TestPendingSuggestionBecomesAMatchOnceTheMatcherFindsIt(t *testing.T) {
	api := scopus.NewFakeAPI(0).SetWorks(authorID, scopus.Work{EID: "2-s2.0-1", Title: "T", MappedType: scopus.DocumentOther})
	match := false
	app := newApp(t, scopus.New(func(cfg *scopus.Config) {
		cfg.API = api
		cfg.Matcher = scopus.MatcherFunc(func(context.Context, scopus.Profile, scopus.Work) (*scopus.Reference, error) {
			if !match {
				return nil, nil
			}
			return &scopus.Reference{ModelType: "publications", ModelID: 5}, nil
		})
	}))
	service := scopus.From(app.Context())
	profile := createProfile(t, app)
	_, err := service.Discover(app.Context(), profile.ID)
	must(t, err)
	match = true
	result, err := service.Discover(app.Context(), profile.ID)
	must(t, err)
	if result.Matched != 1 {
		t.Fatalf("result = %+v", result)
	}
	app.AssertDatabaseCount(scopus.SuggestionsTable, 1)
	app.AssertDatabaseHas(scopus.SuggestionsTable, db.Values{"status": "matched", "imported_model_id": 5, "match_reason": "Matched by host application"})
}

func TestDecisionsSurviveALaterMatch(t *testing.T) {
	for _, decision := range []scopus.SuggestionStatus{scopus.SuggestionStatusIgnored, scopus.SuggestionStatusImported} {
		t.Run(string(decision), func(t *testing.T) {
			api := scopus.NewFakeAPI(0).SetWorks(authorID, scopus.Work{EID: "2-s2.0-1", Title: "Old title", MappedType: scopus.DocumentOther})
			match := false
			app := newApp(t, scopus.New(func(cfg *scopus.Config) {
				cfg.API = api
				cfg.Matcher = scopus.MatcherFunc(func(context.Context, scopus.Profile, scopus.Work) (*scopus.Reference, error) {
					if !match {
						return nil, nil
					}
					return &scopus.Reference{ModelType: "publications", ModelID: 5}, nil
				})
			}))
			service := scopus.From(app.Context())
			profile := createProfile(t, app)
			_, err := service.Discover(app.Context(), profile.ID)
			must(t, err)
			suggestions, err := service.Suggestions(app.Context(), profile.ID)
			must(t, err)
			_, err = db.Table(scopus.SuggestionsTable).WhereEq("id", suggestions[0].ID).Update(app.Context(), db.Values{
				"status": string(decision), "imported_model_type": "publications", "imported_model_id": 1, "resolved_at": time.Now(),
			})
			must(t, err)

			match = true
			api.SetWorks(authorID, scopus.Work{EID: "2-s2.0-1", Title: "New title", MappedType: scopus.DocumentOther, CitationCount: 4})
			result, err := service.Discover(app.Context(), profile.ID)
			must(t, err)
			if result.Matched != 1 {
				t.Fatalf("result = %+v", result)
			}
			app.AssertDatabaseHas(scopus.SuggestionsTable, db.Values{"status": string(decision), "imported_model_id": 1, "title": "New title", "citation_count": 4})
		})
	}
}

func TestPermanentlyUnavailableAbstractIsStoredAsFailed(t *testing.T) {
	f := newFakeScopus(t)
	f.search = serveJSON(page("1", entry("2-s2.0-missing", "Unavailable abstract")))
	f.abstract = status(404, nil)
	app := scopusApp(t, f)
	service := scopus.From(app.Context())
	profile := createProfile(t, app)

	result, err := service.Discover(app.Context(), profile.ID)
	must(t, err)
	suggestions, err := service.Suggestions(app.Context(), profile.ID)
	must(t, err)
	if result.Created != 1 || suggestions[0].Status != scopus.SuggestionStatusFailed || !strings.Contains(*suggestions[0].MatchReason, "not found") {
		t.Fatalf("result = %+v, suggestion = %+v", result, suggestions[0])
	}
	stored, err := service.Profile(app.Context(), profile.ID)
	must(t, err)
	if stored.SyncStatus != scopus.SyncStatusSuccess {
		t.Fatalf("profile = %+v", stored)
	}
}

func TestRetryableErrorsFailTheWholeDiscovery(t *testing.T) {
	f := newFakeScopus(t)
	f.search = serveJSON(page("1", entry("2-s2.0-rate-limited", "Retry later")))
	f.abstract = status(429, nil)
	app := scopusApp(t, f)
	events := eventtest.New(app)
	service := scopus.From(app.Context())
	profile := createProfile(t, app)

	_, err := service.Discover(app.Context(), profile.ID)
	if !errors.Is(err, scopus.ErrRateLimited) {
		t.Fatalf("err = %v", err)
	}
	stored, err := service.Profile(app.Context(), profile.ID)
	must(t, err)
	if stored.SyncStatus != scopus.SyncStatusFailed || !strings.Contains(*stored.SyncError, "rate limit") {
		t.Fatalf("profile = %+v", stored)
	}
	app.AssertDatabaseCount(scopus.SuggestionsTable, 0)
	app.AssertDatabaseHas(scopus.SyncRunsTable, db.Values{"operation": "discovery", "status": "failed"})
	events.AssertDispatched(func(e scopus.SyncFailed) bool {
		return errors.Is(e.Err, scopus.ErrRateLimited) && e.Run.FinishedAt != nil && strings.Contains(*e.Run.Error, "rate limit")
	})
}

func TestDiscoveryResumesFromTheLastCompletedPage(t *testing.T) {
	f := newFakeScopus(t)
	f.search = sequence(
		serveJSON(page("2", entry("2-s2.0-page-1", "First page"))),
		status(429, map[string]string{"Retry-After": "5"}),
		serveJSON(page("2", entry("2-s2.0-page-2", "Second page"))),
	)
	f.abstract = serve(t, "abstract_article.json")
	app := scopusApp(t, f, func(cfg *scopus.Config) { cfg.PageSize = 1 })
	service := scopus.From(app.Context())
	profile := createProfile(t, app)

	if _, err := service.Discover(app.Context(), profile.ID); !scopus.IsRetryable(err) {
		t.Fatalf("err = %v", err)
	}
	stored, err := service.Profile(app.Context(), profile.ID)
	must(t, err)
	if *stored.DiscoveryCursor != 1 || *stored.DiscoveryTotal != 2 {
		t.Fatalf("profile = %+v", stored)
	}
	app.AssertDatabaseCount(scopus.SuggestionsTable, 1)

	result, err := service.Discover(app.Context(), profile.ID)
	must(t, err)
	stored, err = service.Profile(app.Context(), profile.ID)
	must(t, err)
	var starts []int
	for _, r := range f.requestsTo("/content/search") {
		starts = append(starts, searchStart(r))
	}
	if result.Found != 1 || stored.DiscoveryCursor != nil || stored.DiscoveryTotal != nil || !slices.Equal(starts, []int{0, 1, 1}) {
		t.Fatalf("result = %+v, profile = %+v, starts = %v", result, stored, starts)
	}
	app.AssertDatabaseCount(scopus.SuggestionsTable, 2)
}

func TestAutomaticImport(t *testing.T) {
	works := []scopus.Work{{EID: "2-s2.0-1", Title: "One", MappedType: scopus.DocumentOther}, {EID: "2-s2.0-2", Title: "Two", MappedType: scopus.DocumentOther}}
	api := scopus.NewFakeAPI(0).SetWorks(authorID, works...)
	app := newApp(t, scopus.New(func(cfg *scopus.Config) {
		cfg.API = api
		cfg.AutoImport = true
		cfg.Importer = scopus.ImporterFunc(func(_ context.Context, s scopus.Suggestion) (scopus.Reference, error) {
			if s.EID == "2-s2.0-2" {
				return scopus.Reference{}, errors.New("cannot import this one")
			}
			return scopus.Reference{ModelType: "publications", ModelID: 1}, nil
		})
	}))
	events := eventtest.New(app)
	service := scopus.From(app.Context())
	profile := createProfile(t, app)

	result, err := service.Discover(app.Context(), profile.ID)
	must(t, err)
	if result.Created != 2 {
		t.Fatalf("result = %+v", result)
	}
	app.AssertDatabaseHas(scopus.SuggestionsTable, db.Values{"eid": "2-s2.0-1", "status": "imported"})
	app.AssertDatabaseHas(scopus.SuggestionsTable, db.Values{"eid": "2-s2.0-2", "status": "failed", "match_reason": "cannot import this one"})
	events.AssertDispatched(func(e scopus.WorkDiscovered) bool {
		return e.Suggestion.EID == "2-s2.0-1" && e.Suggestion.Status == scopus.SuggestionStatusImported
	})
}

func TestIgnoreAndReopen(t *testing.T) {
	api := scopus.NewFakeAPI(0).SetWorks(authorID, scopus.Work{EID: "2-s2.0-1", Title: "T", MappedType: scopus.DocumentOther})
	api.Fail("abstract:2-s2.0-1", nil)
	app := newApp(t, scopus.New(func(cfg *scopus.Config) { cfg.API = api }))
	service := scopus.From(app.Context())
	profile := createProfile(t, app)
	_, err := service.Discover(app.Context(), profile.ID)
	must(t, err)
	suggestions, err := service.Suggestions(app.Context(), profile.ID, scopus.SuggestionStatusPending)
	must(t, err)
	id := suggestions[0].ID

	must(t, service.IgnoreSuggestion(app.Context(), id))
	if err := service.IgnoreSuggestion(app.Context(), id); !errors.Is(err, scopus.ErrInvalidTransition) {
		t.Fatalf("err = %v", err)
	}
	app.AssertDatabaseHas(scopus.SuggestionsTable, db.Values{"id": id, "status": "ignored"})
	must(t, service.ReopenSuggestion(app.Context(), id))
	if err := service.ReopenSuggestion(app.Context(), id); !errors.Is(err, scopus.ErrInvalidTransition) {
		t.Fatalf("err = %v", err)
	}
	app.AssertDatabaseHas(scopus.SuggestionsTable, db.Values{"id": id, "status": "pending", "resolved_at": nil, "match_reason": nil})
	if err := service.IgnoreSuggestion(app.Context(), 999); !errors.Is(err, scopus.ErrSuggestionNotFound) {
		t.Fatalf("err = %v", err)
	}
}

func TestLongMetadataIsCutToTheColumnWidths(t *testing.T) {
	long := scopus.Work{
		EID: "2-s2.0-long", Title: strings.Repeat("Ж", 300), SourceTitle: strings.Repeat("s", 254) + "  tail",
		Conference: strings.Repeat("c", 400), Publisher: strings.Repeat("p", 400), DocumentType: strings.Repeat("d", 100),
		ScopusID: strings.Repeat("9", 50), Authors: strings.Repeat("a", 1000), MappedType: scopus.DocumentOther,
	}
	api := scopus.NewFakeAPI(0).SetWorks(authorID, long)
	app := newApp(t, scopus.New(func(cfg *scopus.Config) { cfg.API = api }))
	service := scopus.From(app.Context())
	profile := createProfile(t, app)
	_, err := service.Discover(app.Context(), profile.ID)
	must(t, err)
	suggestions, err := service.Suggestions(app.Context(), profile.ID)
	must(t, err)
	s := suggestions[0]
	if n := len([]rune(s.Title)); n != 255 || *s.SourceTitle != strings.Repeat("s", 254) || len(*s.Conference) != 255 ||
		len(*s.Publisher) != 255 || len(*s.DocumentType) != 80 || len(*s.ScopusID) != 40 || len(*s.Authors) != 1000 {
		t.Fatalf("suggestion = %+v", s)
	}
}

func TestAnAuthorWithoutPublicationsIsASuccessfulEmptyRun(t *testing.T) {
	f := newFakeScopus(t)
	f.search = serve(t, "search_empty.json")
	app := scopusApp(t, f)
	profile := createProfile(t, app)
	result, err := scopus.From(app.Context()).Discover(app.Context(), profile.ID)
	must(t, err)
	if result != (scopus.DiscoveryResult{}) {
		t.Fatalf("result = %+v", result)
	}
	app.AssertDatabaseHas(scopus.SyncRunsTable, db.Values{"operation": "discovery", "status": "success", "found_count": 0})
}

func TestRawPayloadsAreStoredWhenEnabled(t *testing.T) {
	f := newFakeScopus(t)
	f.search = serve(t, "search_article.json")
	f.abstract = serve(t, "abstract_article.json")
	app := scopusApp(t, f, func(cfg *scopus.Config) { cfg.StoreRawPayloads = true })
	profile := createProfile(t, app)
	_, err := scopus.From(app.Context()).Discover(app.Context(), profile.ID)
	must(t, err)
	suggestions, err := scopus.From(app.Context()).Suggestions(app.Context(), profile.ID)
	must(t, err)
	if suggestions[0].RawPayload == nil || !strings.Contains(string(suggestions[0].RawPayload.V), "abstracts-retrieval-response") {
		t.Fatalf("raw payload = %v", suggestions[0].RawPayload)
	}
}

func TestLaravelCacheRemembersMetrics(t *testing.T) {
	f := newFakeScopus(t)
	f.author = serve(t, "author_sync.json")
	app := scopusApp(t, f, func(cfg *scopus.Config) { cfg.CacheLifetime = time.Hour })
	api := scopus.From(app.Context()).API()
	for range 2 {
		_, err := api.AuthorMetrics(app.Context(), authorID)
		must(t, err)
	}
	if f.count() != 1 {
		t.Fatalf("requests = %d, want 1", f.count())
	}
	app.Travel(2 * time.Hour)
	_, err := api.AuthorMetrics(app.Context(), authorID)
	must(t, err)
	if f.count() != 2 {
		t.Fatalf("requests after expiry = %d, want 2", f.count())
	}
}

func TestFakeAPIServesPagesAndRecordsCalls(t *testing.T) {
	api := scopus.NewFakeAPI(2).
		SetMetrics(authorID, scopus.AuthorMetrics{CitationCount: 3}).
		SetWorks(authorID, scopus.Work{EID: "a", Title: "A"}, scopus.Work{EID: "b", Title: "B"}, scopus.Work{EID: "c", Title: "C"}).
		SetAbstract(scopus.Work{EID: "a", Title: "A detailed"})
	ctx := t.Context()
	works, err := scopus.Works(ctx, api, authorID)
	must(t, err)
	m, err := api.AuthorMetrics(ctx, authorID)
	must(t, err)
	w, err := api.Abstract(ctx, works[0])
	must(t, err)
	if len(works) != 3 || m.CitationCount != 3 || w.Title != "A detailed" {
		t.Fatalf("works = %v, metrics = %+v, abstract = %+v", works, m, w)
	}
	if _, err := api.AuthorMetrics(ctx, "1234567890"); !errors.Is(err, scopus.ErrNotFound) {
		t.Fatalf("err = %v", err)
	}
	want := []string{"search:" + authorID + ":0", "search:" + authorID + ":2", "metrics:" + authorID, "abstract:a", "metrics:1234567890"}
	if !slices.Equal(api.Calls(), want) {
		t.Fatalf("calls = %v", api.Calls())
	}
}
