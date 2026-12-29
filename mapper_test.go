package scopus_test

import (
	"encoding/json"
	"net/http"
	"testing"

	scopus "github.com/mgknetcom/scopus-laravel-go"
)

func TestAuthorMetricsAreMappedCompletely(t *testing.T) {
	f := newFakeScopus(t)
	f.author = serve(t, "author_full.json")
	m, err := f.client().AuthorMetrics(t.Context(), authorID)
	must(t, err)
	if m.CitationCount != 1234 || m.DocumentCount != 42 || *m.HIndex != 17 || *m.CitedByCount != 29 || *m.CoauthorCount != 31 ||
		m.GivenName != "Ivan" || m.Surname != "Ivanov" || m.IndexedName != "Ivanov I." || m.Initials != "I." || m.ORCID != "0000-0001-2345-6789" {
		t.Fatalf("metrics = %+v", m)
	}
}

func TestAbsentAuthorMetricsHaveSafeDefaults(t *testing.T) {
	for name, body := range map[string]any{
		"empty":       map[string]any{},
		"bare object": map[string]any{"author-retrieval-response": map[string]any{"coredata": map[string]any{"citation-count": 5}, "author-profile": map[string]any{"preferred-name": map[string]any{"surname": "Nested"}}}},
	} {
		f := newFakeScopus(t)
		f.author = serveJSON(body)
		m, err := f.client().AuthorMetrics(t.Context(), authorID)
		must(t, err)
		if m.HIndex != nil || m.CitedByCount != nil || m.CoauthorCount != nil || m.DocumentCount != 0 {
			t.Fatalf("%s: metrics = %+v", name, m)
		}
		if name == "bare object" && (m.CitationCount != 5 || m.Surname != "Nested") {
			t.Fatalf("bare object: metrics = %+v", m)
		}
	}
}

func TestDocumentTypesAreNormalized(t *testing.T) {
	for description, want := range map[string]scopus.DocumentType{
		"Article":          scopus.DocumentArticle,
		"Business Article": scopus.DocumentArticle,
		"Conference Paper": scopus.DocumentConferencePaper,
		" book ":           scopus.DocumentBook,
		"Book Chapter":     scopus.DocumentBookChapter,
		"Chapter":          scopus.DocumentBookChapter,
		"Editorial":        scopus.DocumentOther,
		"":                 scopus.DocumentOther,
	} {
		if got := scopus.DocumentTypeFromDescription(description); got != want {
			t.Fatalf("%q = %s, want %s", description, got, want)
		}
	}
}

func searchAndAbstract(t *testing.T, search, abstract string) (scopus.Work, scopus.Work) {
	t.Helper()
	f := newFakeScopus(t)
	f.search = serve(t, search)
	f.abstract = serve(t, abstract)
	c := f.client()
	works, err := c.Works(t.Context(), authorID)
	must(t, err)
	if len(works) == 0 {
		t.Fatal("no works")
	}
	work, err := c.Abstract(t.Context(), works[0])
	must(t, err)
	return works[0], work
}

func TestSearchAndAbstractMetadataAreMapped(t *testing.T) {
	summary, work := searchAndAbstract(t, "search_conference_entry.json", "abstract_conference.json")
	if summary.DOI != "10.1000/test" || summary.Year != 2025 || summary.MappedType != scopus.DocumentConferencePaper ||
		summary.ScopusID != "123" || summary.Authors != "Ivanov, I." || summary.CitationCount != 9 || summary.SourceTitle != "Proceedings of Science" {
		t.Fatalf("summary = %+v", summary)
	}
	if work.Authors != "Ivanov, I., P. Petrova" || work.Pages != "12-19" || work.Publisher != "Academic Press" ||
		work.Conference != "Science 2025" || work.CitationCount != 10 || work.ISBN != "978-1-2345-6789-0" || work.Raw != nil {
		t.Fatalf("work = %+v", work)
	}
}

func TestMalformedAndOptionalValuesAreNormalized(t *testing.T) {
	f := newFakeScopus(t)
	f.search = serve(t, "search_malformed_entry.json")
	works, err := f.client().Works(t.Context(), authorID)
	must(t, err)
	if len(works) != 1 {
		t.Fatalf("entries without an EID or a title were kept: %+v", works)
	}
	w := works[0]
	if w.EID != "2-s2.0-456" || w.ScopusID != "456" || w.Title != "Defensive mapping" || w.DOI != "" ||
		w.ISBN != "9781234567890" || w.ISSN != "1234-5678" || w.Year != 2023 || w.CitationCount != 0 || w.MappedType != scopus.DocumentOther {
		t.Fatalf("work = %+v", w)
	}
}

func abstractOf(t *testing.T, summary scopus.Work, fixtureName string) scopus.Work {
	t.Helper()
	f := newFakeScopus(t)
	f.abstract = serve(t, fixtureName)
	work, err := f.client().Abstract(t.Context(), summary)
	must(t, err)
	return work
}

func TestAbstractFallsBackToSearchMetadata(t *testing.T) {
	summary := scopus.Work{
		EID: "2-s2.0-789", ScopusID: "789", Title: "Search title", DOI: "10.1000/search", Authors: "Search Author",
		DocumentType: "Book Chapter", MappedType: scopus.DocumentBookChapter, Year: 2022, ISBN: "9781234567890",
		Pages: "10-20", Publisher: "Search Publisher", SourceTitle: "Search Source", CitationCount: 12,
	}
	w := abstractOf(t, summary, "abstract_fallback.json")
	if w.Title != "Search title" || w.DOI != "10.1000/search" || w.Authors != "Indexed, Author" || w.Year != 2022 ||
		w.Pages != "10-20" || w.Publisher != "Search Publisher" || w.Conference != "Search Source" || w.CitationCount != 12 {
		t.Fatalf("work = %+v", w)
	}
}

func TestAbstractWithANullSourceDoesNotCrash(t *testing.T) {
	w := abstractOf(t, scopus.Work{EID: "2-s2.0-null-source", Title: "Sparse record", MappedType: scopus.DocumentOther}, "abstract_null_source.json")
	if w.Title != "Sparse record" || w.Pages != "" || w.Conference != "" || w.Publisher != "" {
		t.Fatalf("work = %+v", w)
	}
}

func TestFirstWellFormedAuthorStaysSurnameFirst(t *testing.T) {
	w := abstractOf(t, scopus.Work{EID: "2-s2.0-1", Title: "T"}, "abstract_malformed_authors.json")
	if w.Authors != "Petrova, M., G. Georgiev" {
		t.Fatalf("authors = %q", w.Authors)
	}
}

func TestArticlesPreferTheSourceTitleOverTheConference(t *testing.T) {
	f := newFakeScopus(t)
	f.abstract = serveJSON(map[string]any{"abstracts-retrieval-response": map[string]any{
		"coredata": map[string]any{"subtypeDescription": "Article"},
		"item": map[string]any{"bibrecord": map[string]any{"head": map[string]any{"source": map[string]any{
			"additional-srcinfo": map[string]any{"conferenceinfo": map[string]any{"confevent": map[string]any{"confname": "Event"}}},
			"publicationyear":    map[string]any{"@attributes": map[string]any{"first": "2019"}},
			"volisspag":          map[string]any{"pagerange": map[string]any{"@attributes": map[string]any{"first": "7", "last": "7"}}},
		}}}},
	}})
	c := f.client()
	w, err := c.Abstract(t.Context(), scopus.Work{EID: "2-s2.0-1", Title: "T", SourceTitle: "Journal"})
	must(t, err)
	if w.Conference != "Journal" || w.Year != 2019 || w.Pages != "7" {
		t.Fatalf("work = %+v", w)
	}
	w, err = c.Abstract(t.Context(), scopus.Work{EID: "2-s2.0-1", Title: "T"})
	must(t, err)
	if w.Conference != "Event" {
		t.Fatalf("conference = %q", w.Conference)
	}
}

func TestDOIsAreNormalized(t *testing.T) {
	for raw, want := range map[string]string{
		"10.1000/ABC":                    "10.1000/abc",
		"https://doi.org/10.1000/abc":    "10.1000/abc",
		"http://dx.doi.org/10.1000/abc":  "10.1000/abc",
		"doi:10.1000/abc":                "10.1000/abc",
		"DOI: 10.1000/abc":               "10.1000/abc",
		"urn:isbn:123":                   "",
		"https://example.com/10.1000/ab": "",
	} {
		f := newFakeScopus(t)
		e := entry("2-s2.0-1", "T")
		e["prism:doi"] = raw
		f.search = serveJSON(page("1", e))
		works, err := f.client().Works(t.Context(), authorID)
		must(t, err)
		if works[0].DOI != want {
			t.Fatalf("%q = %q, want %q", raw, works[0].DOI, want)
		}
	}
}

func TestYearsAreStandaloneFourDigitNumbers(t *testing.T) {
	for name, test := range map[string]struct {
		value any
		want  int
	}{
		"ISO date":                {"2019-05-01", 2019},
		"nineteenth century":      {"1895-01-01", 1895},
		"integer":                 {2021, 2021},
		"part of a longer number": {"120245", 0},
		"array":                   {[]string{"2020"}, 0},
		"missing":                 {nil, 0},
		"too early":               {"1795", 0},
	} {
		f := newFakeScopus(t)
		e := entry("2-s2.0-1", "T")
		e["prism:coverDate"] = test.value
		f.search = serveJSON(page("1", e))
		works, err := f.client().Works(t.Context(), authorID)
		must(t, err)
		if works[0].Year != test.want {
			t.Fatalf("%s: year = %d, want %d", name, works[0].Year, test.want)
		}
	}
}

func TestCountsAcceptNumbersAndStrings(t *testing.T) {
	for raw, want := range map[any]int{"1,234": 1234, 77: 77, "12.9": 12, "abc": 0, true: 0, "-3": 0} {
		f := newFakeScopus(t)
		e := entry("2-s2.0-1", "T")
		e["citedby-count"] = raw
		f.search = serveJSON(page("1", e))
		works, err := f.client().Works(t.Context(), authorID)
		must(t, err)
		if works[0].CitationCount != want {
			t.Fatalf("%v = %d, want %d", raw, works[0].CitationCount, want)
		}
	}
}

func TestRawPayloadsAreKeptOnlyWhenEnabled(t *testing.T) {
	f := newFakeScopus(t)
	f.search = serveJSON(page("1", entry("2-s2.0-raw", "Raw payload")))
	f.abstract = serve(t, "abstract_article.json")

	works, err := f.client().Works(t.Context(), authorID)
	must(t, err)
	if works[0].Raw != nil {
		t.Fatal("raw payload kept without the option")
	}

	c := f.client(func(cfg *scopus.ClientConfig) { cfg.StoreRawPayloads = true })
	works, err = c.Works(t.Context(), authorID)
	must(t, err)
	var raw map[string]any
	must(t, json.Unmarshal(works[0].Raw, &raw))
	if raw["eid"] != "2-s2.0-raw" || raw["dc:title"] != "Raw payload" || len(raw) != 2 {
		t.Fatalf("raw = %s", works[0].Raw)
	}
	w, err := c.Abstract(t.Context(), works[0])
	must(t, err)
	if !json.Valid(w.Raw) || len(w.Raw) < 20 {
		t.Fatalf("abstract raw = %s", w.Raw)
	}
}

func TestSingleAuthorObjectIsAccepted(t *testing.T) {
	f := newFakeScopus(t)
	f.abstract = func(w http.ResponseWriter, r *http.Request) {
		serveJSON(map[string]any{"abstracts-retrieval-response": map[string]any{"authors": map[string]any{"author": map[string]any{"ce:indexed-name": "Solo A."}}}})(w, r)
	}
	w, err := f.client().Abstract(t.Context(), scopus.Work{EID: "2-s2.0-1", Title: "T"})
	must(t, err)
	if w.Authors != "Solo A." {
		t.Fatalf("authors = %q", w.Authors)
	}
}
