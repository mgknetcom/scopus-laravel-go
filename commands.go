package scopus

import (
	"context"
	"errors"
	"flag"
	"strconv"

	laravel "go.laravel.com"
	"go.laravel.com/console"
	"go.laravel.com/date"
	"go.laravel.com/db"
)

// errNegativeRetention rejects a negative retention period.
var errNegativeRetention = errors.New("scopus: retention values must be non-negative integers")

// PruneOptions overrides the configured retention for one Prune call. A nil
// value uses the configuration.
type PruneOptions struct {
	SyncRunsDays            *int
	ResolvedSuggestionsDays *int
	RawPayloadsDays         *int
	// DryRun counts the matching rows without changing them.
	DryRun bool
}

// PruneResult counts the rows Prune deleted or cleared (or would, in a dry
// run).
type PruneResult struct {
	SyncRuns            int64
	ResolvedSuggestions int64
	RawPayloads         int64
}

// Prune deletes finished sync runs and matched or failed suggestions older
// than their retention, and clears old raw payloads. Imported and ignored
// suggestions are never deleted: they record an administrator's decision,
// and deleting one would make the next discovery offer the work again.
func (s *Scopus) Prune(ctx context.Context, options PruneOptions) (PruneResult, error) {
	days := func(value *int, fallback int) (int, error) {
		if value == nil {
			return fallback, nil
		}
		if *value < 0 {
			return 0, errNegativeRetention
		}
		return *value, nil
	}
	runsDays, err1 := days(options.SyncRunsDays, s.cfg.SyncRunsRetentionDays)
	resolvedDays, err2 := days(options.ResolvedSuggestionsDays, s.cfg.ResolvedSuggestionsRetentionDays)
	rawDays, err3 := days(options.RawPayloadsDays, s.cfg.RawPayloadsRetentionDays)
	if err := errors.Join(err1, err2, err3); err != nil {
		return PruneResult{}, errNegativeRetention
	}

	now := date.Now(ctx)
	runs := func() *db.Query {
		return db.Table(SyncRunsTable).WhereNotNull("finished_at").WhereLt("finished_at", now.AddDate(0, 0, -runsDays))
	}
	resolved := func() *db.Query {
		return db.Table(SuggestionsTable).
			WhereIn("status", []string{string(SuggestionStatusMatched), string(SuggestionStatusFailed)}).
			WhereNotNull("resolved_at").
			WhereLt("resolved_at", now.AddDate(0, 0, -resolvedDays))
	}
	raw := func() *db.Query {
		return db.Table(SuggestionsTable).WhereNotNull("raw_payload").WhereLt("discovered_at", now.AddDate(0, 0, -rawDays))
	}

	var result PruneResult
	if options.DryRun {
		for _, count := range []struct {
			query *db.Query
			into  *int64
		}{{runs(), &result.SyncRuns}, {resolved(), &result.ResolvedSuggestions}, {raw(), &result.RawPayloads}} {
			n, err := count.query.Count(ctx)
			if err != nil {
				return result, err
			}
			*count.into = int64(n)
		}
		return result, nil
	}

	var err error
	if result.SyncRuns, err = runs().Delete(ctx); err != nil {
		return result, err
	}
	if result.ResolvedSuggestions, err = resolved().Delete(ctx); err != nil {
		return result, err
	}
	result.RawPayloads, err = raw().Update(ctx, db.Values{"raw_payload": nil, "updated_at": now})
	return result, err
}

var profileArgument = []laravel.Argument{{Name: "profile", Description: "Scopus profile ID"}}

// missingKey reports a missing API key the way the Laravel commands do.
func missingKey(s *Scopus, c *console.Console) error {
	if s.api != nil {
		return nil
	}
	c.Error("SCOPUS_API_KEY is not configured.")
	return console.Exit(1)
}

// selectProfiles returns the IDs to queue: the given profile, or up to
// limit profiles matched by filter.
func selectProfiles(ctx context.Context, c *console.Console, limit int, filter func(*db.Query) *db.Query) ([]int64, error) {
	query := db.Table(ProfilesTable).OrderBy("id").Limit(limit)
	if len(c.Args) == 0 {
		return filter(query).Pluck[int64](ctx, "id")
	}
	id, err := strconv.ParseInt(c.Args[0], 10, 64)
	var ids []int64
	if err == nil {
		if ids, err = query.WhereEq("id", id).Pluck[int64](ctx, "id"); err != nil {
			return nil, err
		}
	}
	if len(ids) == 0 {
		c.Errorf("Scopus profile [%s] was not found.", c.Args[0])
		return nil, console.Exit(1)
	}
	return ids, nil
}

type syncProfilesCommand struct{ stale, limit int }

func (*syncProfilesCommand) Name() string { return "scopus:profiles:sync" }
func (*syncProfilesCommand) Description() string {
	return "Queue Scopus author metric synchronization"
}
func (*syncProfilesCommand) Arguments() []laravel.Argument { return profileArgument }
func (s *syncProfilesCommand) Flags(f *flag.FlagSet) {
	f.IntVar(&s.stale, "stale", 7, "Only profiles not synchronized in this many `days`")
	f.IntVar(&s.limit, "limit", 100, "Maximum profiles to queue")
}
func (s *syncProfilesCommand) Run(ctx context.Context, c *console.Console) error {
	service := From(ctx)
	if err := missingKey(service, c); err != nil {
		return err
	}
	if s.stale < 0 || s.limit < 1 {
		c.Error("--stale must be non-negative and --limit must be positive.")
		return console.Exit(1)
	}
	cutoff := date.Now(ctx).AddDate(0, 0, -s.stale)
	ids, err := selectProfiles(ctx, c, s.limit, func(q *db.Query) *db.Query {
		return q.WhereGroup(func(q *db.Query) *db.Query {
			return q.WhereNull("last_synced_at").OrWhereLt("last_synced_at", cutoff)
		})
	})
	if err != nil {
		return err
	}
	for _, id := range ids {
		if _, err := service.QueueProfileSync(ctx, id); err != nil {
			return err
		}
	}
	c.Infof("Queued %d Scopus profile synchronizations.", len(ids))
	return nil
}

type discoverWorksCommand struct{ limit int }

func (*discoverWorksCommand) Name() string { return "scopus:works:discover" }
func (*discoverWorksCommand) Description() string {
	return "Queue Scopus publication discovery for profiles"
}
func (*discoverWorksCommand) Arguments() []laravel.Argument { return profileArgument }
func (d *discoverWorksCommand) Flags(f *flag.FlagSet) {
	f.IntVar(&d.limit, "limit", 100, "Maximum profiles to queue")
}
func (d *discoverWorksCommand) Run(ctx context.Context, c *console.Console) error {
	service := From(ctx)
	if err := missingKey(service, c); err != nil {
		return err
	}
	if d.limit < 1 {
		c.Error("--limit must be positive.")
		return console.Exit(1)
	}
	ids, err := selectProfiles(ctx, c, d.limit, func(q *db.Query) *db.Query { return q })
	if err != nil {
		return err
	}
	for _, id := range ids {
		if _, err := service.QueueDiscovery(ctx, id); err != nil {
			return err
		}
	}
	c.Infof("Queued %d Scopus publication discoveries.", len(ids))
	return nil
}

// optionalInt is an int flag that remembers whether it was set.
type optionalInt struct{ value *int }

func (o *optionalInt) String() string {
	if o == nil || o.value == nil {
		return ""
	}
	return strconv.Itoa(*o.value)
}

func (o *optionalInt) Set(s string) error {
	n, err := strconv.Atoi(s)
	if err != nil {
		return err
	}
	o.value = &n
	return nil
}

type pruneCommand struct {
	runs, resolved, raw optionalInt
	dryRun              bool
}

func (*pruneCommand) Name() string { return "scopus:prune" }
func (*pruneCommand) Description() string {
	return "Prune old Scopus synchronization history, resolved suggestions and raw API payloads"
}
func (p *pruneCommand) Flags(f *flag.FlagSet) {
	f.Var(&p.runs, "runs", "Delete completed sync runs older than this many `days`")
	f.Var(&p.resolved, "resolved", "Delete matched and failed suggestions resolved more than this many `days` ago")
	f.Var(&p.raw, "raw", "Clear raw payloads older than this many `days`")
	f.BoolVar(&p.dryRun, "dry-run", false, "Report matching rows without changing data")
}
func (p *pruneCommand) Run(ctx context.Context, c *console.Console) error {
	result, err := From(ctx).Prune(ctx, PruneOptions{
		SyncRunsDays:            p.runs.value,
		ResolvedSuggestionsDays: p.resolved.value,
		RawPayloadsDays:         p.raw.value,
		DryRun:                  p.dryRun,
	})
	if err != nil {
		if errors.Is(err, errNegativeRetention) {
			c.Error("Retention values must be non-negative integers.")
			return console.Exit(1)
		}
		return err
	}
	if p.dryRun {
		c.Linef("Would prune %d sync runs.", result.SyncRuns)
		c.Linef("Would prune %d resolved suggestions.", result.ResolvedSuggestions)
		c.Linef("Would prune %d raw payloads.", result.RawPayloads)
		return nil
	}
	c.Infof("Pruned %d sync runs, %d resolved suggestions and %d raw payloads.", result.SyncRuns, result.ResolvedSuggestions, result.RawPayloads)
	return nil
}
