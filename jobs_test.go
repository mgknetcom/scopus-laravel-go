package scopus_test

import (
	"errors"
	"testing"
	"time"

	scopus "github.com/mgknetcom/scopus-laravel-go"
	"go.laravel.com/db"
	"go.laravel.com/laraveltest"
	"go.laravel.com/queuetest"
)

func fakeApp(t testing.TB, api *scopus.FakeAPI, change ...func(*scopus.Config)) *laraveltest.Client {
	t.Helper()
	return newApp(t, scopus.New(append([]func(*scopus.Config){func(cfg *scopus.Config) { cfg.API = api }}, change...)...))
}

func TestSyncJobSucceeds(t *testing.T) {
	api := scopus.NewFakeAPI(0).SetMetrics(authorID, scopus.AuthorMetrics{CitationCount: 5})
	app := fakeApp(t, api)
	profile := createProfile(t, app)
	app.Attempt(scopus.SyncProfileJob{ProfileID: profile.ID}).AssertSucceeded()
	app.AssertDatabaseHas(scopus.ProfilesTable, db.Values{"id": profile.ID, "citation_count": 5, "sync_status": "success"})
}

func TestJobsEndQuietlyForDeletedProfiles(t *testing.T) {
	app := fakeApp(t, scopus.NewFakeAPI(0))
	app.Attempt(scopus.SyncProfileJob{ProfileID: 404}).AssertSucceeded()
	app.Attempt(scopus.DiscoverWorksJob{ProfileID: 404}).AssertSucceeded()
}

func TestRateLimitedJobsAreReleasedForTheSuggestedDelay(t *testing.T) {
	api := scopus.NewFakeAPI(0).Fail("metrics:"+authorID, scopus.NewStatusError(429, 5*time.Second))
	app := fakeApp(t, api)
	profile := createProfile(t, app)
	app.Attempt(scopus.SyncProfileJob{ProfileID: profile.ID}).AssertReleasedAfter(5 * time.Second)

	api.Fail("search:"+authorID+":0", scopus.NewStatusError(429, time.Minute))
	app.Attempt(scopus.DiscoverWorksJob{ProfileID: profile.ID}).AssertReleasedAfter(time.Minute)
}

func TestErrorsARetryCannotFixFailTheJobAtOnce(t *testing.T) {
	api := scopus.NewFakeAPI(0).Fail("metrics:"+authorID, scopus.NewStatusError(403, 0))
	app := fakeApp(t, api)
	profile := createProfile(t, app)
	app.Attempt(scopus.SyncProfileJob{ProfileID: profile.ID}).AssertFailedWith(scopus.ErrUnauthorized)

	missingKey := newApp(t, scopus.New())
	other := createProfile(t, missingKey)
	missingKey.Attempt(scopus.SyncProfileJob{ProfileID: other.ID}).AssertFailedWith(scopus.ErrMissingAPIKey)
}

func TestRetryableErrorsWithoutADelayFailTheAttempt(t *testing.T) {
	api := scopus.NewFakeAPI(0).Fail("metrics:"+authorID, scopus.NewStatusError(503, 0))
	app := fakeApp(t, api)
	profile := createProfile(t, app)
	app.Attempt(scopus.SyncProfileJob{ProfileID: profile.ID}).AssertFailedWith(scopus.ErrServer)
}

func TestJobsShareTheScopusRateLimit(t *testing.T) {
	api := scopus.NewFakeAPI(0).SetMetrics(authorID, scopus.AuthorMetrics{})
	app := fakeApp(t, api, func(cfg *scopus.Config) { cfg.RequestsPerMinute = 1 })
	profile := createProfile(t, app)
	app.Attempt(scopus.SyncProfileJob{ProfileID: profile.ID}).AssertSucceeded()
	app.Attempt(scopus.DiscoverWorksJob{ProfileID: profile.ID}).AssertReleased()
	if n := len(api.Calls()); n != 1 {
		t.Fatalf("calls = %d, want 1", n)
	}
	app.Travel(time.Minute + time.Second)
	app.Attempt(scopus.DiscoverWorksJob{ProfileID: profile.ID}).AssertSucceeded()
}

func TestJobOptions(t *testing.T) {
	sync := scopus.SyncProfileJob{ProfileID: 7, RetryForMinutes: 60}.JobOptions()
	discover := scopus.DiscoverWorksJob{ProfileID: 7}.JobOptions()
	if sync.RetryFor != time.Hour || discover.RetryFor != 6*time.Hour || sync.MaxErrors != 3 || sync.UniqueFor != time.Hour ||
		sync.Timeout != time.Minute || discover.Timeout != 15*time.Minute || len(sync.Backoff) != 3 || sync.Tries != 0 {
		t.Fatalf("options = %+v / %+v", sync, discover)
	}
	if (scopus.SyncProfileJob{ProfileID: 7}).UniqueID() != "7" || (scopus.DiscoverWorksJob{ProfileID: 7}).UniqueID() != "7" {
		t.Fatal("unique ID is not the profile ID")
	}
}

func TestQueueHelpersUseTheConfiguredQueue(t *testing.T) {
	app := fakeApp(t, scopus.NewFakeAPI(0), func(cfg *scopus.Config) { cfg.Queue, cfg.RetryFor = "scopus", 2*time.Hour })
	queued := queuetest.New(app)
	profile := createProfile(t, app)
	service := scopus.From(app.Context())

	_, err := service.QueueProfileSync(app.Context(), profile.ID)
	must(t, err)
	_, err = service.QueueDiscovery(app.Context(), profile.ID)
	must(t, err)
	// A second dispatch for the same profile is ignored while the first waits.
	_, err = service.QueueProfileSync(app.Context(), profile.ID)
	must(t, err)

	queued.AssertPushedTimes[scopus.SyncProfileJob](1)
	queued.AssertPushed(func(job queuetest.Job[scopus.SyncProfileJob]) bool {
		return job.Queue == "scopus" && job.Job.ProfileID == profile.ID && job.Job.RetryForMinutes == 120
	})
	queued.AssertPushed(func(job queuetest.Job[scopus.DiscoverWorksJob]) bool { return job.Queue == "scopus" })
}

func TestStatusErrorsMatchTheClient(t *testing.T) {
	e := scopus.NewStatusError(429, time.Minute)
	if !errors.Is(e, scopus.ErrRateLimited) || !e.Retryable || !e.HasRetryAfter || e.RetryAfter != time.Minute {
		t.Fatalf("429 = %#v", e)
	}
	if e := scopus.NewStatusError(404, time.Minute); !errors.Is(e, scopus.ErrNotFound) || e.Retryable || e.HasRetryAfter {
		t.Fatalf("404 = %#v", e)
	}
}
