package scopus_test

import (
	"context"
	"fmt"

	scopus "github.com/mgknetcom/scopus-laravel-go"
	laravel "go.laravel.com"
)

// Install the package in bootstrap/app.go. Settings come from SCOPUS_*
// environment variables; the callback adds the application's adapters.
func ExampleNew() {
	_ = laravel.Options{
		Packages: []laravel.Package{
			scopus.New(func(cfg *scopus.Config) {
				cfg.Matcher = scopus.MatcherFunc(func(ctx context.Context, p scopus.Profile, w scopus.Work) (*scopus.Reference, error) {
					// Look the work up by DOI, then by normalized title.
					return nil, nil
				})
			}),
		},
	}
}

// FakeAPI replaces Scopus in tests of an application.
func ExampleFakeAPI() {
	api := scopus.NewFakeAPI(0).
		SetMetrics("57212345678", scopus.AuthorMetrics{CitationCount: 120, DocumentCount: 9}).
		SetWorks("57212345678", scopus.Work{EID: "2-s2.0-1", Title: "A paper"})

	metrics, _ := api.AuthorMetrics(context.Background(), "57212345678")
	works, _ := scopus.Works(context.Background(), api, "57212345678")
	fmt.Println(metrics.CitationCount, len(works), works[0].Title)
	// Output: 120 1 A paper
}
