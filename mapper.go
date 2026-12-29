package scopus

import (
	"encoding/json"
	"strings"
)

// mapAuthorMetrics maps an Author Retrieval response. Scopus wraps the
// profile in a list; a bare object is accepted too.
func mapAuthorMetrics(payload map[string]any) AuthorMetrics {
	profile := firstNonNil(
		path(payload, "author-retrieval-response", "0"),
		path(payload, "author-retrieval-response"),
	)
	name := firstNonNil(
		path(profile, "preferred-name"),
		path(profile, "author-profile", "preferred-name"),
	)

	return AuthorMetrics{
		CitationCount: nonNegativeInt(path(profile, "coredata", "citation-count")),
		DocumentCount: nonNegativeInt(path(profile, "coredata", "document-count")),
		HIndex:        optionalNonNegativeInt(path(profile, "h-index")),
		CitedByCount:  optionalNonNegativeInt(path(profile, "coredata", "cited-by-count")),
		CoauthorCount: optionalNonNegativeInt(path(profile, "coauthor-count")),
		GivenName:     text(path(name, "given-name")),
		Surname:       text(path(name, "surname")),
		IndexedName:   text(path(name, "ce:indexed-name")),
		Initials:      text(path(name, "initials")),
		ORCID:         text(path(profile, "orcid")),
	}
}

// mapSearchEntry maps one Scopus Search entry. Entries without an EID or a
// title (including the "Result set was empty" placeholder) are skipped.
func mapSearchEntry(entry map[string]any, keepRaw bool) (Work, bool) {
	eid := text(entry["eid"])
	title := text(entry["dc:title"])
	if eid == "" || title == "" {
		return Work{}, false
	}
	description := text(entry["subtypeDescription"])

	work := Work{
		EID:           eid,
		ScopusID:      scopusID(entry["dc:identifier"]),
		Title:         title,
		DOI:           doi(entry["prism:doi"]),
		Authors:       text(entry["dc:creator"]),
		DocumentType:  description,
		MappedType:    DocumentTypeFromDescription(description),
		Year:          year(entry["prism:coverDate"]),
		ISBN:          identifier(entry["prism:isbn"]),
		ISSN:          identifier(entry["prism:issn"]),
		Pages:         text(entry["prism:pageRange"]),
		SourceTitle:   text(entry["prism:publicationName"]),
		CitationCount: nonNegativeInt(entry["citedby-count"]),
	}
	if keepRaw {
		work.Raw = rawJSON(entry)
	}
	return work, true
}

// mapAbstract merges an Abstract Retrieval response into the search summary.
// Values missing from the abstract fall back to the summary.
func mapAbstract(payload map[string]any, summary Work, keepRaw bool) Work {
	var response any = payload
	if r, ok := payload["abstracts-retrieval-response"]; ok {
		response = r
	}
	core := path(response, "coredata")
	source := asMap(path(response, "item", "bibrecord", "head", "source"))

	description := orText(text(path(core, "subtypeDescription")), summary.DocumentType)
	mapped := DocumentTypeFromDescription(description)

	// Articles use the source title, other publication types prefer the
	// conference event name when one is available.
	confName := text(path(source, "additional-srcinfo", "conferenceinfo", "confevent", "confname"))
	var conference string
	if mapped == DocumentArticle {
		conference = orText(summary.SourceTitle, confName)
	} else {
		conference = orText(confName, summary.SourceTitle)
	}

	workYear := year(path(core, "prism:coverDate"))
	if workYear == 0 {
		workYear = year(path(source, "publicationyear", "@first"))
	}
	if workYear == 0 {
		workYear = year(path(source, "publicationyear", "@attributes", "first"))
	}
	if workYear == 0 {
		workYear = summary.Year
	}

	work := Work{
		EID:           summary.EID,
		ScopusID:      orText(summary.ScopusID, scopusID(path(core, "dc:identifier"))),
		Title:         orText(text(path(core, "dc:title")), summary.Title),
		DOI:           orText(doi(path(core, "prism:doi")), summary.DOI),
		Authors:       orText(authors(path(response, "authors", "author")), summary.Authors),
		DocumentType:  description,
		MappedType:    mapped,
		Year:          workYear,
		ISBN:          orText(identifier(source["isbn"]), summary.ISBN),
		ISSN:          orText(identifier(path(core, "prism:issn")), summary.ISSN),
		Pages:         orText(pages(source), summary.Pages),
		Publisher:     orText(text(path(source, "publisher", "publishername")), summary.Publisher),
		Conference:    conference,
		SourceTitle:   orText(text(path(core, "prism:publicationName")), summary.SourceTitle),
		CitationCount: max(summary.CitationCount, nonNegativeInt(path(core, "citedby-count"))),
	}
	if keepRaw {
		work.Raw = rawJSON(payload)
	}
	return work
}

// authors formats the author list: the first author surname-first
// ("Ivanov, I."), the others initials-first ("P. Petrova").
func authors(value any) string {
	var list []any
	switch v := value.(type) {
	case []any:
		list = v
	case map[string]any:
		list = []any{v}
	default:
		return ""
	}

	names := make([]string, 0, len(list))
	index := 0
	for _, item := range list {
		author, ok := item.(map[string]any)
		if !ok {
			continue
		}
		surname := text(author["surname"])
		initials := text(author["initials"])
		var name string
		switch {
		case surname == "":
			name = text(author["ce:indexed-name"])
		case index == 0:
			name = strings.Trim(surname+", "+initials, " ,")
		case initials != "":
			name = initials + " " + surname
		default:
			name = surname
		}
		index++
		if name != "" {
			names = append(names, name)
		}
	}
	return strings.Join(names, ", ")
}

func pages(source map[string]any) string {
	first := orText(
		text(path(source, "volisspag", "pagerange", "@first")),
		text(path(source, "volisspag", "pagerange", "@attributes", "first")),
	)
	last := orText(
		text(path(source, "volisspag", "pagerange", "@last")),
		text(path(source, "volisspag", "pagerange", "@attributes", "last")),
	)
	switch {
	case first != "" && last != "" && first != last:
		return first + "-" + last
	default:
		return first
	}
}

func rawJSON(value any) json.RawMessage {
	b, err := json.Marshal(value)
	if err != nil {
		return nil
	}
	return b
}
