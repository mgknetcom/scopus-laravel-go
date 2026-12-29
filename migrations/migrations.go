// Package migrations creates the tables of the Scopus package:
// scopus_profiles, scopus_suggestions and scopus_sync_runs. The schema
// matches the migration of the Laravel package.
package migrations

import (
	"context"

	"go.laravel.com/db"
	"go.laravel.com/schema"
)

// All lists the migrations in the order they run.
var All = []db.Migration{
	{Name: "2026_09_08_000000_create_scopus_profiles_table", Run: func(ctx context.Context) error {
		return schema.Create(ctx, "scopus_profiles", func(t *schema.Blueprint) {
			t.ID()
			t.NullableMorphs("owner")
			t.String("author_id").Length(32).Unique()
			t.Integer("citation_count").Unsigned().Default(0)
			t.Integer("document_count").Unsigned().Default(0)
			t.Integer("h_index").Unsigned().Nullable()
			t.Integer("cited_by_count").Unsigned().Nullable()
			t.Integer("coauthor_count").Unsigned().Nullable()
			t.String("given_name").Nullable()
			t.String("surname").Nullable()
			t.String("indexed_name").Nullable()
			t.String("initials").Length(40).Nullable()
			t.String("orcid").Length(40).Nullable()
			t.String("sync_status").Length(32).Default("idle")
			t.Text("sync_error").Nullable()
			t.Integer("discovery_cursor").Unsigned().Nullable()
			t.Integer("discovery_total").Unsigned().Nullable()
			t.Timestamp("last_attempt_at").Nullable().Index()
			t.Timestamp("last_synced_at").Nullable().Index()
			t.Timestamps()
		})
	}},
	{Name: "2026_09_08_000001_create_scopus_suggestions_table", Run: func(ctx context.Context) error {
		return schema.Create(ctx, "scopus_suggestions", func(t *schema.Blueprint) {
			t.ID()
			t.ForeignID("scopus_profile_id").References("scopus_profiles").CascadeOnDelete()
			t.String("eid").Length(80)
			t.String("scopus_id").Length(40).Nullable().Index()
			t.String("doi").Nullable().Index()
			t.String("title")
			t.Text("authors").Nullable()
			t.String("document_type").Length(80).Nullable()
			t.String("mapped_type").Length(40).Default("other")
			t.SmallInteger("year").Unsigned().Nullable().Index()
			t.String("isbn").Nullable()
			t.String("issn").Nullable()
			t.String("pages").Nullable()
			t.String("publisher").Nullable()
			t.String("conference").Nullable()
			t.String("source_title").Nullable()
			t.Integer("citation_count").Unsigned().Default(0)
			t.String("status").Length(32).Default("pending").Index()
			t.String("match_reason").Nullable()
			t.NullableMorphs("imported_model")
			t.JSON("raw_payload").Nullable()
			t.Timestamp("discovered_at")
			t.Timestamp("resolved_at").Nullable()
			t.Timestamps()
			t.Unique("scopus_profile_id", "eid")
		})
	}},
	{Name: "2026_09_08_000002_create_scopus_sync_runs_table", Run: func(ctx context.Context) error {
		return schema.Create(ctx, "scopus_sync_runs", func(t *schema.Blueprint) {
			t.ID()
			t.ForeignID("scopus_profile_id").References("scopus_profiles").CascadeOnDelete()
			t.String("operation").Length(32)
			t.String("status").Length(32).Default("running")
			t.Integer("found_count").Unsigned().Default(0)
			t.Integer("created_count").Unsigned().Default(0)
			t.Integer("updated_count").Unsigned().Default(0)
			t.Integer("matched_count").Unsigned().Default(0)
			t.Text("error").Nullable()
			t.Timestamp("started_at")
			t.Timestamp("finished_at").Nullable()
			t.Timestamps()
			t.Index("operation", "status", "started_at")
		})
	}},
}
