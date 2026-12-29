package scopus_test

import (
	"strconv"
	"testing"
	"time"

	scopus "github.com/mgknetcom/scopus-laravel-go"
	"go.laravel.com/date"
	"go.laravel.com/db"
	"go.laravel.com/queuetest"
)

func TestSyncCommandQueuesStaleProfiles(t *testing.T) {
	app := fakeApp(t, scopus.NewFakeAPI(0))
	queued := queuetest.New(app)
	service := scopus.From(app.Context())
	stale, err := service.CreateProfile(app.Context(), "1000000001", "", 0)
	must(t, err)
	fresh, err := service.CreateProfile(app.Context(), "1000000002", "", 0)
	must(t, err)
	never, err := service.CreateProfile(app.Context(), "1000000003", "", 0)
	must(t, err)
	now := date.Now(app.Context())
	_, err = db.Table(scopus.ProfilesTable).WhereEq("id", stale.ID).Update(app.Context(), db.Values{"last_synced_at": now.AddDate(0, 0, -8)})
	must(t, err)
	_, err = db.Table(scopus.ProfilesTable).WhereEq("id", fresh.ID).Update(app.Context(), db.Values{"last_synced_at": now.AddDate(0, 0, -1)})
	must(t, err)

	app.Command("scopus:profiles:sync").AssertSuccessful().AssertErrorOutputContains("Queued 2 Scopus profile synchronizations.")
	queued.AssertPushedTimes[scopus.SyncProfileJob](2)
	queued.AssertNotPushed(func(job queuetest.Job[scopus.SyncProfileJob]) bool { return job.Job.ProfileID == fresh.ID })
	queued.AssertPushed(func(job queuetest.Job[scopus.SyncProfileJob]) bool { return job.Job.ProfileID == never.ID })
}

func TestSyncCommandOptionsAndArguments(t *testing.T) {
	app := fakeApp(t, scopus.NewFakeAPI(0))
	queued := queuetest.New(app)
	service := scopus.From(app.Context())
	for i := range 3 {
		_, err := service.CreateProfile(app.Context(), "100000000"+strconv.Itoa(i), "", 0)
		must(t, err)
	}
	app.Command("scopus:profiles:sync --limit=1").AssertSuccessful().AssertErrorOutputContains("Queued 1 ")
	queued.AssertPushedTimes[scopus.SyncProfileJob](1)

	app.Command("scopus:profiles:sync --stale=0 3").AssertSuccessful().AssertErrorOutputContains("Queued 1 ")
	app.Command("scopus:profiles:sync 999").AssertFailed().AssertErrorOutputContains("Scopus profile [999] was not found.")
	app.Command("scopus:profiles:sync nope").AssertFailed().AssertErrorOutputContains("Scopus profile [nope] was not found.")
	app.Command("scopus:profiles:sync --limit=0").AssertFailed().AssertErrorOutputContains("--limit must be positive")
	app.Command("scopus:profiles:sync --stale=-1").AssertFailed()
}

func TestDiscoverCommandQueuesDiscoveries(t *testing.T) {
	app := fakeApp(t, scopus.NewFakeAPI(0))
	queued := queuetest.New(app)
	profile := createProfile(t, app)
	app.Command("scopus:works:discover").AssertSuccessful().AssertErrorOutputContains("Queued 1 Scopus publication discoveries.")
	queued.AssertPushed(func(job queuetest.Job[scopus.DiscoverWorksJob]) bool { return job.Job.ProfileID == profile.ID })
	app.Command("scopus:works:discover 999").AssertFailed().AssertErrorOutputContains("was not found")
	app.Command("scopus:works:discover --limit=0").AssertFailed()
}

func TestCommandsRequireAnAPIKey(t *testing.T) {
	app := newApp(t, scopus.New())
	queued := queuetest.New(app)
	createProfile(t, app)
	app.Command("scopus:profiles:sync").AssertFailed().AssertErrorOutputContains("SCOPUS_API_KEY is not configured.")
	app.Command("scopus:works:discover").AssertFailed().AssertErrorOutputContains("SCOPUS_API_KEY is not configured.")
	queued.AssertNothingPushed()
}

func TestPruneKeepsDecisionsAndHonorsRetention(t *testing.T) {
	app := fakeApp(t, scopus.NewFakeAPI(0))
	ctx := app.Context()
	profile := createProfile(t, app)
	now := date.Now(ctx)
	old := now.AddDate(0, 0, -400)

	for _, run := range []db.Values{
		{"finished_at": old}, {"finished_at": now}, {"finished_at": nil},
	} {
		run["scopus_profile_id"], run["operation"], run["status"], run["started_at"] = profile.ID, "profile", "success", old
		must(t, db.Table(scopus.SyncRunsTable).Insert(ctx, run))
	}
	for i, status := range []string{"matched", "failed", "imported", "ignored", "pending", "matched"} {
		resolved := old
		if i == 5 {
			resolved = now
		}
		must(t, db.Table(scopus.SuggestionsTable).Insert(ctx, db.Values{
			"scopus_profile_id": profile.ID, "eid": "2-s2.0-" + strconv.Itoa(i), "title": "T", "status": status,
			"resolved_at": resolved, "discovered_at": old, "raw_payload": `{"eid":"x"}`,
		}))
	}

	app.Command("scopus:prune --dry-run").AssertSuccessful().
		AssertOutputContains("Would prune 1 sync runs.").
		AssertOutputContains("Would prune 2 resolved suggestions.").
		AssertOutputContains("Would prune 6 raw payloads.")
	app.AssertDatabaseCount(scopus.SyncRunsTable, 3).AssertDatabaseCount(scopus.SuggestionsTable, 6)

	app.Command("scopus:prune").AssertSuccessful().AssertErrorOutputContains("Pruned 1 sync runs, 2 resolved suggestions and 4 raw payloads.")
	app.AssertDatabaseCount(scopus.SyncRunsTable, 2).AssertDatabaseCount(scopus.SuggestionsTable, 4)
	app.AssertDatabaseHas(scopus.SuggestionsTable, db.Values{"status": "imported", "raw_payload": nil})
	app.AssertDatabaseHas(scopus.SuggestionsTable, db.Values{"status": "ignored"})

	app.Travel(24 * time.Hour)
	app.Command("scopus:prune --runs=0 --resolved=0 --raw=0").AssertSuccessful().AssertErrorOutputContains("Pruned 1 sync runs, 1 resolved suggestions and 0 raw payloads.")
	app.Command("scopus:prune --runs=-1").AssertFailed().AssertErrorOutputContains("Retention values must be non-negative integers.")
}
