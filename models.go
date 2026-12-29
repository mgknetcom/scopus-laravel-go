package scopus

import (
	"encoding/json"
	"time"

	"go.laravel.com/db"
)

// SyncStatus is the state of a profile or of a synchronization run.
type SyncStatus string

// Synchronization states.
const (
	SyncStatusIdle    SyncStatus = "idle"
	SyncStatusRunning SyncStatus = "running"
	SyncStatusSuccess SyncStatus = "success"
	SyncStatusFailed  SyncStatus = "failed"
)

// SuggestionStatus is the review state of a discovered work.
type SuggestionStatus string

// Suggestion states.
const (
	// SuggestionStatusPending waits for an administrator (or automatic import).
	SuggestionStatusPending SuggestionStatus = "pending"
	// SuggestionStatusImported was imported into the application by the Importer.
	SuggestionStatusImported SuggestionStatus = "imported"
	// SuggestionStatusIgnored was dismissed by an administrator.
	SuggestionStatusIgnored SuggestionStatus = "ignored"
	// SuggestionStatusMatched already exists in the application (Matcher).
	SuggestionStatusMatched SuggestionStatus = "matched"
	// SuggestionStatusFailed could not be fetched or imported. MatchReason says why.
	SuggestionStatusFailed SuggestionStatus = "failed"
)

// Operations recorded in SyncRun.Operation.
const (
	OperationProfile   = "profile"
	OperationDiscovery = "discovery"
)

// Table names used by the migrations and the queries of this package.
const (
	ProfilesTable    = "scopus_profiles"
	SuggestionsTable = "scopus_suggestions"
	SyncRunsTable    = "scopus_sync_runs"
)

// Profile links an application model (the owner) to a Scopus author ID and
// stores the author's latest metrics.
type Profile struct {
	ID            int64      `json:"id"`
	OwnerType     *string    `json:"owner_type"`
	OwnerID       *int64     `json:"owner_id"`
	AuthorID      string     `json:"author_id"`
	CitationCount int        `json:"citation_count"`
	DocumentCount int        `json:"document_count"`
	HIndex        *int       `json:"h_index" db:"h_index"`
	CitedByCount  *int       `json:"cited_by_count"`
	CoauthorCount *int       `json:"coauthor_count"`
	GivenName     *string    `json:"given_name"`
	Surname       *string    `json:"surname"`
	IndexedName   *string    `json:"indexed_name"`
	Initials      *string    `json:"initials"`
	ORCID         *string    `json:"orcid" db:"orcid"`
	SyncStatus    SyncStatus `json:"sync_status"`
	SyncError     *string    `json:"sync_error"`
	// DiscoveryCursor is the search offset to resume an interrupted
	// discovery from, and DiscoveryTotal the result count it reported.
	DiscoveryCursor *int       `json:"discovery_cursor"`
	DiscoveryTotal  *int       `json:"discovery_total"`
	LastAttemptAt   *time.Time `json:"last_attempt_at"`
	LastSyncedAt    *time.Time `json:"last_synced_at"`
	CreatedAt       *time.Time `json:"created_at"`
	UpdatedAt       *time.Time `json:"updated_at"`
}

// TableName returns the profiles table.
func (Profile) TableName() string { return ProfilesTable }

// Suggestion is a work discovered for a profile, unique per profile and EID.
type Suggestion struct {
	ID                int64                     `json:"id"`
	ScopusProfileID   int64                     `json:"scopus_profile_id"`
	EID               string                    `json:"eid" db:"eid"`
	ScopusID          *string                   `json:"scopus_id"`
	DOI               *string                   `json:"doi" db:"doi"`
	Title             string                    `json:"title"`
	Authors           *string                   `json:"authors"`
	DocumentType      *string                   `json:"document_type"`
	MappedType        DocumentType              `json:"mapped_type"`
	Year              *int                      `json:"year"`
	ISBN              *string                   `json:"isbn" db:"isbn"`
	ISSN              *string                   `json:"issn" db:"issn"`
	Pages             *string                   `json:"pages"`
	Publisher         *string                   `json:"publisher"`
	Conference        *string                   `json:"conference"`
	SourceTitle       *string                   `json:"source_title"`
	CitationCount     int                       `json:"citation_count"`
	Status            SuggestionStatus          `json:"status"`
	MatchReason       *string                   `json:"match_reason"`
	ImportedModelType *string                   `json:"imported_model_type"`
	ImportedModelID   *int64                    `json:"imported_model_id"`
	RawPayload        *db.JSON[json.RawMessage] `json:"raw_payload,omitempty"`
	DiscoveredAt      time.Time                 `json:"discovered_at"`
	ResolvedAt        *time.Time                `json:"resolved_at"`
	CreatedAt         *time.Time                `json:"created_at"`
	UpdatedAt         *time.Time                `json:"updated_at"`
}

// TableName returns the suggestions table.
func (Suggestion) TableName() string { return SuggestionsTable }

// Pending reports whether the suggestion waits for review.
func (s Suggestion) Pending() bool { return s.Status == SuggestionStatusPending }

// SyncRun records one metrics synchronization or discovery.
type SyncRun struct {
	ID              int64      `json:"id"`
	ScopusProfileID int64      `json:"scopus_profile_id"`
	Operation       string     `json:"operation"`
	Status          SyncStatus `json:"status"`
	FoundCount      int        `json:"found_count"`
	CreatedCount    int        `json:"created_count"`
	UpdatedCount    int        `json:"updated_count"`
	MatchedCount    int        `json:"matched_count"`
	Error           *string    `json:"error"`
	StartedAt       time.Time  `json:"started_at"`
	FinishedAt      *time.Time `json:"finished_at"`
	CreatedAt       *time.Time `json:"created_at"`
	UpdatedAt       *time.Time `json:"updated_at"`
}

// TableName returns the sync runs table.
func (SyncRun) TableName() string { return SyncRunsTable }

// Reference points at an application record, for example the publication a
// work was matched with or imported as.
type Reference struct {
	ModelType string `json:"model_type"`
	ModelID   int64  `json:"model_id"`
	Reason    string `json:"reason,omitempty"`
}

// DiscoveryResult counts what one discovery run did.
type DiscoveryResult struct {
	Found   int `json:"found"`
	Created int `json:"created"`
	Updated int `json:"updated"`
	Matched int `json:"matched"`
}

// suggestionValues are the columns a work fills, with free text cut to the
// width of its column so a long title cannot abort a discovery on databases
// that enforce VARCHAR lengths. Empty values are nil (NULL).
func suggestionValues(w Work) db.Values {
	values := db.Values{
		"eid":            w.EID,
		"scopus_id":      limit(w.ScopusID, 40),
		"doi":            limit(w.DOI, 255),
		"title":          *limit(w.Title, 255),
		"authors":        nullable(w.Authors),
		"document_type":  limit(w.DocumentType, 80),
		"mapped_type":    string(orDocumentType(w.MappedType)),
		"year":           nil,
		"isbn":           limit(w.ISBN, 255),
		"issn":           limit(w.ISSN, 255),
		"pages":          limit(w.Pages, 255),
		"publisher":      limit(w.Publisher, 255),
		"conference":     limit(w.Conference, 255),
		"source_title":   limit(w.SourceTitle, 255),
		"citation_count": w.CitationCount,
		"raw_payload":    nil,
	}
	if w.Year != 0 {
		values["year"] = w.Year
	}
	if len(w.Raw) > 0 {
		values["raw_payload"] = db.NewJSON(w.Raw)
	}
	return values
}

func orDocumentType(t DocumentType) DocumentType {
	if t == "" {
		return DocumentOther
	}
	return t
}

func nullable(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

// limit cuts s to n characters (not bytes) and trims trailing spaces. An
// empty s is nil. Title is never empty, so dereferencing it is safe.
func limit(s string, n int) *string {
	if s == "" {
		return nil
	}
	if runes := []rune(s); len(runes) > n {
		s = string(runes[:n])
		for len(s) > 0 && (s[len(s)-1] == ' ' || s[len(s)-1] == '\t' || s[len(s)-1] == '\n' || s[len(s)-1] == '\r') {
			s = s[:len(s)-1]
		}
	}
	return &s
}
