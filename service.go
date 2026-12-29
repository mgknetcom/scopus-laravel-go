package scopus

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"strings"

	"go.laravel.com/date"
	"go.laravel.com/db"
	"go.laravel.com/event"
)

// Errors of the stored workflow.
var (
	// ErrProfileNotFound: no scopus_profiles row has the given ID.
	ErrProfileNotFound = errors.New("scopus: profile not found")
	// ErrSuggestionNotFound: no scopus_suggestions row has the given ID.
	ErrSuggestionNotFound = errors.New("scopus: suggestion not found")
	// ErrInvalidOwner: an owner type was given without an owner ID or the
	// other way around.
	ErrInvalidOwner = fmt.Errorf("%w: owner type and owner ID must be provided together", ErrConfiguration)
	// ErrImporterNotConfigured: Config.Importer is not set.
	ErrImporterNotConfigured = fmt.Errorf("%w: set Config.Importer before importing Scopus suggestions", ErrConfiguration)
	// ErrInvalidTransition: the suggestion is not in a state that allows the
	// action, for example ignoring an imported suggestion.
	ErrInvalidTransition = errors.New("scopus: the suggestion cannot change to that status")
)

// Scopus is the service the package installs. Get it with From.
type Scopus struct {
	cfg Config
	api API
}

// Config returns a copy of the final settings.
func (s *Scopus) Config() Config { return s.cfg }

// API returns the Scopus client (or the replacement from Config.API). It
// returns nil when no API key is configured.
func (s *Scopus) API() API { return s.api }

func (s *Scopus) client() (API, error) {
	if s.api == nil {
		return nil, ErrMissingAPIKey
	}
	return s.api, nil
}

// CreateProfile stores a profile for a Scopus author ID. ownerType and
// ownerID name the application model it belongs to (for example "users"
// and a user ID); pass "" and 0 for a profile without an owner.
func (s *Scopus) CreateProfile(ctx context.Context, authorID, ownerType string, ownerID int64) (Profile, error) {
	id, err := NormalizeAuthorID(authorID)
	if err != nil {
		return Profile{}, err
	}
	ownerType = strings.TrimSpace(ownerType)
	if (ownerType == "") != (ownerID == 0) {
		return Profile{}, ErrInvalidOwner
	}
	now := date.Now(ctx)
	values := db.Values{
		"author_id":   id,
		"sync_status": string(SyncStatusIdle),
		"created_at":  now,
		"updated_at":  now,
		"owner_type":  nil,
		"owner_id":    nil,
	}
	if ownerType != "" {
		values["owner_type"], values["owner_id"] = ownerType, ownerID
	}
	profileID, err := db.Table(ProfilesTable).InsertGetID(ctx, values)
	if err != nil {
		return Profile{}, err
	}
	return s.Profile(ctx, profileID)
}

// Profile reads a profile.
func (s *Scopus) Profile(ctx context.Context, id int64) (Profile, error) {
	profile, err := db.Table(ProfilesTable).WhereEq("id", id).First[Profile](ctx)
	if db.IsNotFound(err) {
		return Profile{}, ErrProfileNotFound
	}
	return profile, err
}

// Suggestion reads a suggestion.
func (s *Scopus) Suggestion(ctx context.Context, id int64) (Suggestion, error) {
	suggestion, err := db.Table(SuggestionsTable).WhereEq("id", id).First[Suggestion](ctx)
	if db.IsNotFound(err) {
		return Suggestion{}, ErrSuggestionNotFound
	}
	return suggestion, err
}

// Suggestions lists the suggestions of a profile with the given statuses
// (all statuses when none are given), newest first.
func (s *Scopus) Suggestions(ctx context.Context, profileID int64, statuses ...SuggestionStatus) ([]Suggestion, error) {
	query := db.Table(SuggestionsTable).WhereEq("scopus_profile_id", profileID)
	if len(statuses) > 0 {
		values := make([]string, len(statuses))
		for i, status := range statuses {
			values[i] = string(status)
		}
		query = query.WhereIn("status", values)
	}
	return query.OrderByDesc("id").Get[Suggestion](ctx)
}

// SyncProfile fetches the author metrics of a profile and stores them. It
// records a sync run, and dispatches ProfileSynced on success or SyncStatusFailed
// on failure.
func (s *Scopus) SyncProfile(ctx context.Context, profileID int64) (AuthorMetrics, error) {
	profile, err := s.Profile(ctx, profileID)
	if err != nil {
		return AuthorMetrics{}, err
	}
	run, err := s.start(ctx, profile, OperationProfile)
	if err != nil {
		return AuthorMetrics{}, err
	}

	metrics, err := s.syncMetrics(ctx, profile, run)
	if err != nil {
		return AuthorMetrics{}, s.fail(ctx, profile.ID, run.ID, err)
	}
	return metrics, nil
}

func (s *Scopus) syncMetrics(ctx context.Context, profile Profile, run SyncRun) (AuthorMetrics, error) {
	api, err := s.client()
	if err != nil {
		return AuthorMetrics{}, err
	}
	metrics, err := api.AuthorMetrics(ctx, profile.AuthorID)
	if err != nil {
		return AuthorMetrics{}, err
	}
	now := date.Now(ctx)
	if _, err := db.Table(ProfilesTable).WhereEq("id", profile.ID).Update(ctx, db.Values{
		"citation_count": metrics.CitationCount,
		"document_count": metrics.DocumentCount,
		"h_index":        metrics.HIndex,
		"cited_by_count": metrics.CitedByCount,
		"coauthor_count": metrics.CoauthorCount,
		"given_name":     nullable(metrics.GivenName),
		"surname":        nullable(metrics.Surname),
		"indexed_name":   nullable(metrics.IndexedName),
		"initials":       nullable(metrics.Initials),
		"orcid":          nullable(metrics.ORCID),
		"sync_status":    string(SyncStatusSuccess),
		"sync_error":     nil,
		"last_synced_at": now,
		"updated_at":     now,
	}); err != nil {
		return AuthorMetrics{}, err
	}
	if err := s.finish(ctx, run.ID, DiscoveryResult{}); err != nil {
		return AuthorMetrics{}, err
	}
	synced, err := s.Profile(ctx, profile.ID)
	if err != nil {
		return AuthorMetrics{}, err
	}
	finished, err := s.run(ctx, run.ID)
	if err != nil {
		return AuthorMetrics{}, err
	}
	return metrics, event.Dispatch(ctx, ProfileSynced{Profile: synced, Metrics: metrics, Run: finished})
}

// start records a running sync run and marks the profile as running.
func (s *Scopus) start(ctx context.Context, profile Profile, operation string) (SyncRun, error) {
	now := date.Now(ctx)
	id, err := db.Table(SyncRunsTable).InsertGetID(ctx, db.Values{
		"scopus_profile_id": profile.ID,
		"operation":         operation,
		"status":            string(SyncStatusRunning),
		"started_at":        now,
		"created_at":        now,
		"updated_at":        now,
	})
	if err != nil {
		return SyncRun{}, err
	}
	if _, err := db.Table(ProfilesTable).WhereEq("id", profile.ID).Update(ctx, db.Values{
		"sync_status":     string(SyncStatusRunning),
		"sync_error":      nil,
		"last_attempt_at": now,
		"updated_at":      now,
	}); err != nil {
		return SyncRun{}, err
	}
	return s.run(ctx, id)
}

func (s *Scopus) run(ctx context.Context, id int64) (SyncRun, error) {
	return db.Table(SyncRunsTable).WhereEq("id", id).First[SyncRun](ctx)
}

func (s *Scopus) finish(ctx context.Context, runID int64, result DiscoveryResult) error {
	now := date.Now(ctx)
	_, err := db.Table(SyncRunsTable).WhereEq("id", runID).Update(ctx, db.Values{
		"status":        string(SyncStatusSuccess),
		"found_count":   result.Found,
		"created_count": result.Created,
		"updated_count": result.Updated,
		"matched_count": result.Matched,
		"finished_at":   now,
		"updated_at":    now,
	})
	return err
}

// fail records cause on the profile and the run, dispatches SyncStatusFailed and
// returns cause (joined with any error from recording it). It keeps working
// when ctx was canceled.
func (s *Scopus) fail(ctx context.Context, profileID, runID int64, cause error) error {
	ctx = context.WithoutCancel(ctx)
	message := truncate(cause.Error(), 1000)
	now := date.Now(ctx)
	err := db.Transaction(ctx, func(ctx context.Context) error {
		if _, err := db.Table(ProfilesTable).WhereEq("id", profileID).Update(ctx, db.Values{
			"sync_status": string(SyncStatusFailed),
			"sync_error":  message,
			"updated_at":  now,
		}); err != nil {
			return err
		}
		_, err := db.Table(SyncRunsTable).WhereEq("id", runID).Update(ctx, db.Values{
			"status":      string(SyncStatusFailed),
			"error":       message,
			"finished_at": now,
			"updated_at":  now,
		})
		return err
	})
	if err != nil {
		return errors.Join(cause, err)
	}
	profile, err := s.Profile(ctx, profileID)
	if err != nil {
		return errors.Join(cause, err)
	}
	run, err := s.run(ctx, runID)
	if err != nil {
		return errors.Join(cause, err)
	}
	if err := event.Dispatch(ctx, SyncFailed{Profile: profile, Run: run, Err: cause}); err != nil {
		return errors.Join(cause, err)
	}
	return cause
}

// ImportSuggestion passes a suggestion to Config.Importer inside a
// transaction and marks it imported. Importing an already imported
// suggestion returns its reference without calling the importer again.
// SuggestionStatusImported is dispatched after the commit.
func (s *Scopus) ImportSuggestion(ctx context.Context, suggestionID int64) (Reference, error) {
	var reference Reference
	imported := false
	err := db.Transaction(ctx, func(ctx context.Context) error {
		locked, err := db.Table(SuggestionsTable).WhereEq("id", suggestionID).LockForUpdate().First[Suggestion](ctx)
		if db.IsNotFound(err) {
			return ErrSuggestionNotFound
		}
		if err != nil {
			return err
		}
		if locked.Status == SuggestionStatusImported && locked.ImportedModelType != nil && locked.ImportedModelID != nil {
			reference = Reference{ModelType: *locked.ImportedModelType, ModelID: *locked.ImportedModelID, Reason: "Already imported"}
			return nil
		}
		if s.cfg.Importer == nil {
			return ErrImporterNotConfigured
		}
		reference, err = s.cfg.Importer.Import(ctx, locked)
		if err != nil {
			return err
		}
		now := date.Now(ctx)
		if _, err := db.Table(SuggestionsTable).WhereEq("id", suggestionID).Update(ctx, db.Values{
			"status":              string(SuggestionStatusImported),
			"imported_model_type": reference.ModelType,
			"imported_model_id":   reference.ModelID,
			"match_reason":        limit(reference.Reason, 255),
			"resolved_at":         now,
			"updated_at":          now,
		}); err != nil {
			return err
		}
		imported = true
		return nil
	})
	if err != nil || !imported {
		return reference, err
	}
	suggestion, err := s.Suggestion(ctx, suggestionID)
	if err != nil {
		return reference, err
	}
	return reference, event.Dispatch(ctx, SuggestionImported{Suggestion: suggestion, Reference: reference})
}

// IgnoreSuggestion dismisses a pending suggestion.
func (s *Scopus) IgnoreSuggestion(ctx context.Context, suggestionID int64) error {
	return s.transition(ctx, suggestionID, []SuggestionStatus{SuggestionStatusPending}, db.Values{
		"status":      string(SuggestionStatusIgnored),
		"resolved_at": date.Now(ctx),
	})
}

// ReopenSuggestion returns an ignored or failed suggestion to review and
// clears its stored reason.
func (s *Scopus) ReopenSuggestion(ctx context.Context, suggestionID int64) error {
	return s.transition(ctx, suggestionID, []SuggestionStatus{SuggestionStatusIgnored, SuggestionStatusFailed}, db.Values{
		"status":       string(SuggestionStatusPending),
		"resolved_at":  nil,
		"match_reason": nil,
	})
}

func (s *Scopus) transition(ctx context.Context, id int64, from []SuggestionStatus, values db.Values) error {
	allowed := make([]string, len(from))
	for i, status := range from {
		allowed[i] = string(status)
	}
	values = maps.Clone(values)
	values["updated_at"] = date.Now(ctx)
	changed, err := db.Table(SuggestionsTable).WhereEq("id", id).WhereIn("status", allowed).Update(ctx, values)
	if err != nil || changed > 0 {
		return err
	}
	if _, err := s.Suggestion(ctx, id); err != nil {
		return err
	}
	return ErrInvalidTransition
}

func truncate(s string, n int) string {
	if runes := []rune(s); len(runes) > n {
		return string(runes[:n])
	}
	return s
}
