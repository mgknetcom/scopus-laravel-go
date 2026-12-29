package scopus

// Events dispatched with go.laravel.com/event. Listen to them with
// laravel.Listen in the application's listeners.

// ProfileSynced is dispatched after author metrics are stored.
type ProfileSynced struct {
	Profile Profile
	Metrics AuthorMetrics
	Run     SyncRun
}

// WorkDiscovered is dispatched after a suggestion is created, matched,
// failed or refreshed. Created is true for a work seen for the first time.
type WorkDiscovered struct {
	Profile    Profile
	Suggestion Suggestion
	Created    bool
}

// SuggestionImported is dispatched after the Importer's transaction commits.
type SuggestionImported struct {
	Suggestion Suggestion
	Reference  Reference
}

// SyncFailed is dispatched after a metrics synchronization or a discovery
// fails. The failure is already stored on the profile and the run.
type SyncFailed struct {
	Profile Profile
	Run     SyncRun
	Err     error
}
