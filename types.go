package scopus

import (
	"encoding/json"
	"strings"
)

// DocumentType is the normalized type of a Scopus work.
type DocumentType string

// Normalized document types.
const (
	DocumentArticle         DocumentType = "article"
	DocumentConferencePaper DocumentType = "conference_paper"
	DocumentBook            DocumentType = "book"
	DocumentBookChapter     DocumentType = "book_chapter"
	DocumentOther           DocumentType = "other"
)

// DocumentTypeFromDescription maps a Scopus subtype description such as
// "Conference Paper" to a normalized DocumentType. Unknown descriptions map
// to DocumentOther.
func DocumentTypeFromDescription(description string) DocumentType {
	switch strings.ToLower(strings.TrimSpace(description)) {
	case "article", "business article":
		return DocumentArticle
	case "conference paper":
		return DocumentConferencePaper
	case "book":
		return DocumentBook
	case "book chapter", "chapter":
		return DocumentBookChapter
	default:
		return DocumentOther
	}
}

// AuthorMetrics is the result of the Author Retrieval API.
//
// Counts that Scopus may omit are pointers: nil means "not reported", which
// is different from zero. Missing names are empty strings.
type AuthorMetrics struct {
	CitationCount int    `json:"citation_count"`
	DocumentCount int    `json:"document_count"`
	HIndex        *int   `json:"h_index"`
	CitedByCount  *int   `json:"cited_by_count"`
	CoauthorCount *int   `json:"coauthor_count"`
	GivenName     string `json:"given_name,omitempty"`
	Surname       string `json:"surname,omitempty"`
	IndexedName   string `json:"indexed_name,omitempty"`
	Initials      string `json:"initials,omitempty"`
	ORCID         string `json:"orcid,omitempty"`
}

// Work is a publication found in Scopus. A work from a search page carries
// summary fields only; Client.Abstract fills in authors, publisher,
// conference and the other details.
//
// Missing text values are empty strings and an unknown year is 0.
type Work struct {
	EID           string       `json:"eid"`
	ScopusID      string       `json:"scopus_id,omitempty"`
	Title         string       `json:"title"`
	DOI           string       `json:"doi,omitempty"`
	Authors       string       `json:"authors,omitempty"`
	DocumentType  string       `json:"document_type,omitempty"`
	MappedType    DocumentType `json:"mapped_type"`
	Year          int          `json:"year,omitempty"`
	ISBN          string       `json:"isbn,omitempty"`
	ISSN          string       `json:"issn,omitempty"`
	Pages         string       `json:"pages,omitempty"`
	Publisher     string       `json:"publisher,omitempty"`
	Conference    string       `json:"conference,omitempty"`
	SourceTitle   string       `json:"source_title,omitempty"`
	CitationCount int          `json:"citation_count"`

	// Raw is the original JSON for this work. It is set only when
	// Config.StoreRawPayloads is true.
	Raw json.RawMessage `json:"raw,omitempty"`
}

// WorksPage is one page of an author's works from the Scopus Search API.
type WorksPage struct {
	// Works on this page, without duplicate EIDs.
	Works []Work
	// Start is the offset this page was requested with.
	Start int
	// NextStart is the offset of the next page. Store it to resume an
	// interrupted discovery.
	NextStart int
	// Total is the number of results Scopus reported, capped by
	// Config.MaxResults.
	Total int
	// Complete reports that this is the last page.
	Complete bool
}
