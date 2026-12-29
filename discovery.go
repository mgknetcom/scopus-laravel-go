package scopus

import (
	"context"
	"errors"

	"go.laravel.com/date"
	"go.laravel.com/db"
	"go.laravel.com/event"
)

// Discover reads every work of a profile's author and stores it as a
// suggestion, once per profile and EID:
//
//   - a work the Matcher recognises is stored as matched without an
//     abstract request (an imported or ignored decision is kept and only
//     its metadata is refreshed);
//   - a new work gets its abstract and becomes a pending suggestion, which
//     Config.AutoImport passes straight to the Importer;
//   - a new work whose abstract can never be fetched (for example HTTP 404)
//     is stored as failed;
//   - a known work is refreshed from the search summary, never blanking a
//     value that only the abstract provided, and keeps its status.
//
// The search offset is saved after every page, so a retryable failure
// resumes at the last completed page. The run is recorded in
// scopus_sync_runs and WorkDiscovered is dispatched for every work.
func (s *Scopus) Discover(ctx context.Context, profileID int64) (DiscoveryResult, error) {
	profile, err := s.Profile(ctx, profileID)
	if err != nil {
		return DiscoveryResult{}, err
	}
	run, err := s.start(ctx, profile, OperationDiscovery)
	if err != nil {
		return DiscoveryResult{}, err
	}
	result, err := s.discover(ctx, profile, run)
	if err != nil {
		return result, s.fail(ctx, profile.ID, run.ID, err)
	}
	return result, nil
}

func (s *Scopus) discover(ctx context.Context, profile Profile, run SyncRun) (DiscoveryResult, error) {
	var result DiscoveryResult
	api, err := s.client()
	if err != nil {
		return result, err
	}
	cursor := 0
	if profile.DiscoveryCursor != nil {
		cursor = *profile.DiscoveryCursor
	}

	for page, err := range api.WorkPages(ctx, profile.AuthorID, cursor) {
		if err != nil {
			return result, err
		}
		for _, summary := range page.Works {
			result.Found++
			if err := s.discoverWork(ctx, profile, summary, &result); err != nil {
				return result, err
			}
		}
		values := db.Values{"discovery_cursor": nil, "discovery_total": nil, "updated_at": date.Now(ctx)}
		if !page.Complete {
			values["discovery_cursor"], values["discovery_total"] = page.NextStart, page.Total
		}
		if _, err := db.Table(ProfilesTable).WhereEq("id", profile.ID).Update(ctx, values); err != nil {
			return result, err
		}
	}

	now := date.Now(ctx)
	if _, err := db.Table(ProfilesTable).WhereEq("id", profile.ID).Update(ctx, db.Values{
		"sync_status":      string(SyncStatusSuccess),
		"sync_error":       nil,
		"last_synced_at":   now,
		"discovery_cursor": nil,
		"discovery_total":  nil,
		"updated_at":       now,
	}); err != nil {
		return result, err
	}
	return result, s.finish(ctx, run.ID, result)
}

func (s *Scopus) discoverWork(ctx context.Context, profile Profile, summary Work, result *DiscoveryResult) error {
	existing, err := db.Table(SuggestionsTable).
		WhereEq("scopus_profile_id", profile.ID).
		WhereEq("eid", summary.EID).
		First[Suggestion](ctx)
	found := err == nil
	if err != nil && !db.IsNotFound(err) {
		return err
	}

	var reference *Reference
	if s.cfg.Matcher != nil {
		if reference, err = s.cfg.Matcher.Match(ctx, profile, summary); err != nil {
			return err
		}
	}

	now := date.Now(ctx)
	switch {
	case reference != nil && found && (existing.Status == SuggestionStatusImported || existing.Status == SuggestionStatusIgnored):
		// An administrator already imported or ignored this work: refresh
		// its metadata but keep the decision and its link.
		result.Matched++
		return s.refresh(ctx, profile, existing.ID, summary, false)

	case reference != nil:
		values := suggestionValues(summary)
		values["status"] = string(SuggestionStatusMatched)
		values["match_reason"] = limit(orText(reference.Reason, "Matched by host application"), 255)
		values["imported_model_type"] = reference.ModelType
		values["imported_model_id"] = reference.ModelID
		values["resolved_at"] = now
		id, err := s.save(ctx, profile.ID, existing, found, values)
		if err != nil {
			return err
		}
		result.Matched++
		return s.announce(ctx, profile, id, !found)

	case found:
		// A refresh reuses the search summary, not a new abstract request.
		result.Updated++
		return s.refresh(ctx, profile, existing.ID, summary, false)
	}

	work, err := s.api.Abstract(ctx, summary)
	if err != nil {
		if !permanent(ctx, err) {
			return err
		}
		values := suggestionValues(summary)
		values["status"] = string(SuggestionStatusFailed)
		values["match_reason"] = limit(truncate(err.Error(), 255), 255)
		values["resolved_at"] = now
		id, err := s.save(ctx, profile.ID, existing, false, values)
		if err != nil {
			return err
		}
		result.Created++
		return s.announce(ctx, profile, id, true)
	}

	values := suggestionValues(work)
	values["status"] = string(SuggestionStatusPending)
	id, err := s.save(ctx, profile.ID, existing, false, values)
	if err != nil {
		return err
	}
	if err := s.autoImport(ctx, id); err != nil {
		return err
	}
	result.Created++
	return s.announce(ctx, profile, id, true)
}

// permanent reports whether a failed abstract request should be stored as
// a failed suggestion instead of failing the whole run: Scopus answered,
// and retrying the same request cannot help.
func permanent(ctx context.Context, err error) bool {
	var apiErr *APIError
	return ctx.Err() == nil && errors.As(err, &apiErr) && !apiErr.Retryable &&
		!errors.Is(err, context.Canceled) && !errors.Is(err, context.DeadlineExceeded)
}

// save inserts a suggestion or updates the existing one, keeping its
// original discovery time.
func (s *Scopus) save(ctx context.Context, profileID int64, existing Suggestion, found bool, values db.Values) (int64, error) {
	now := date.Now(ctx)
	values["updated_at"] = now
	if found {
		values["discovered_at"] = existing.DiscoveredAt
		_, err := db.Table(SuggestionsTable).WhereEq("id", existing.ID).Update(ctx, values)
		return existing.ID, err
	}
	values["scopus_profile_id"] = profileID
	values["discovered_at"] = now
	values["created_at"] = now
	return db.Table(SuggestionsTable).InsertGetID(ctx, values)
}

// refresh updates the metadata of a known suggestion from a search summary.
// Empty values never overwrite stored ones and the raw payload is kept.
func (s *Scopus) refresh(ctx context.Context, profile Profile, id int64, summary Work, created bool) error {
	values := db.Values{"updated_at": date.Now(ctx)}
	for column, value := range suggestionValues(summary) {
		if column == "raw_payload" || isNil(value) {
			continue
		}
		values[column] = value
	}
	if _, err := db.Table(SuggestionsTable).WhereEq("id", id).Update(ctx, values); err != nil {
		return err
	}
	return s.announce(ctx, profile, id, created)
}

func isNil(value any) bool {
	if value == nil {
		return true
	}
	p, ok := value.(*string)
	return ok && p == nil
}

func (s *Scopus) announce(ctx context.Context, profile Profile, suggestionID int64, created bool) error {
	suggestion, err := s.Suggestion(ctx, suggestionID)
	if err != nil {
		return err
	}
	return event.Dispatch(ctx, WorkDiscovered{Profile: profile, Suggestion: suggestion, Created: created})
}

// autoImport imports a new suggestion when Config.AutoImport is on. An
// import failure is stored on the suggestion and does not stop discovery.
func (s *Scopus) autoImport(ctx context.Context, suggestionID int64) error {
	if !s.cfg.AutoImport {
		return nil
	}
	_, err := s.ImportSuggestion(ctx, suggestionID)
	if err == nil {
		return nil
	}
	if ctx.Err() != nil {
		return err
	}
	now := date.Now(ctx)
	_, updateErr := db.Table(SuggestionsTable).WhereEq("id", suggestionID).Update(ctx, db.Values{
		"status":       string(SuggestionStatusFailed),
		"match_reason": limit(truncate(err.Error(), 255), 255),
		"resolved_at":  now,
		"updated_at":   now,
	})
	return updateErr
}
