package search

import (
	"strings"
	"testing"
)

// TestFTSTranslateFragment checks the Meilisearch-fragment → Postgres
// translation on the fragments the jobs UI actually emits. No database is
// involved: only the builder's SQL text and parameters are asserted.
func TestFTSTranslateFragment(t *testing.T) {
	cases := []struct {
		frag string
		want string // SQL substring expected (parameters are $1, $2, ...)
		args []any
	}{
		{`countries = "IN"`, `countries @> ARRAY[$1]`, []any{"IN"}},
		{`work_mode = "remote"`, `work_mode = $1`, []any{"remote"}},
		{`enrichment.seniority = "senior"`, `enrichment->>'seniority' = $1`, []any{"senior"}},
		{`skills = "go"`, `skills @> ARRAY[$1]`, []any{"go"}},
		{`company_slug = "acme"`, `company_slug = $1`, []any{"acme"}},
		{`source != "linkedin"`, `NOT (source = $1)`, []any{"linkedin"}},
		{`countries IN ["IN", "US"]`, `(countries @> ARRAY[$1] OR countries @> ARRAY[$2])`, []any{"IN", "US"}},
		{`source NOT IN ["x", "y"]`, `(NOT (source = $1) AND NOT (source = $2))`, []any{"x", "y"}},
		{`posted_ts >= 1700000000`, `posted_at >= to_timestamp($1)`, []any{int64(1700000000)}},
		// <= reads the EFFECTIVE posting date (posted_at when known, else
		// created_at): the free-feed fragment's only producer.
		{`posted_ts <= 1700000000`, `COALESCE(posted_at, created_at) <= to_timestamp($1)`, []any{int64(1700000000)}},
		{`enrichment.salary_min >= 100000`, `(enrichment->>'salary_min')::numeric >= $1`, []any{int64(100000)}},
		{`regions IS EMPTY`, `regions = '{}'`, nil},
		{`regions IS NOT EMPTY`, `NOT (regions = '{}')`, nil},
		{`enrichment.seniority NOT EXISTS`, `NOT (enrichment ? $1)`, []any{"seniority"}},
		{`id IN [1, 2]`, `(id = $1 OR id = $2)`, []any{int64(1), int64(2)}},
		{`enrichment.visa_sponsorship = true`, `(enrichment->>'visa_sponsorship')::boolean = $1`, []any{true}},
		{`NOT requires_clearance = true`, ``, nil}, // unsupported: skipped
		{`role_type = "people_manager"`, ``, nil},  // unsupported: skipped
	}
	for _, tc := range cases {
		b := &ftsBuilder{}
		got, ok := translateFragment(b, tc.frag)
		if tc.want == "" {
			if ok {
				t.Errorf("translateFragment(%q) = %q, want skipped", tc.frag, got)
			}
			continue
		}
		if !ok {
			t.Errorf("translateFragment(%q) not honoured, want %q", tc.frag, tc.want)
			continue
		}
		if got != tc.want {
			t.Errorf("translateFragment(%q) = %q, want %q", tc.frag, got, tc.want)
		}
		if len(b.args) != len(tc.args) {
			t.Errorf("translateFragment(%q) args = %v, want %v", tc.frag, b.args, tc.args)
			continue
		}
		for i, want := range tc.args {
			if b.args[i] != want {
				t.Errorf("translateFragment(%q) arg %d = %v (%T), want %v (%T)", tc.frag, i, b.args[i], b.args[i], want, want)
			}
		}
	}
}

func TestFTSBuilderAndGroups(t *testing.T) {
	b := &ftsBuilder{}
	b.and([]string{`countries = "IN"`, `regions = "in-ka"`})
	b.and([]string{`work_mode = "remote"`})
	got := strings.Join(b.conds, " AND ")
	want := `(countries @> ARRAY[$1] OR regions @> ARRAY[$2]) AND work_mode = $3`
	if got != want {
		t.Errorf("groups = %q, want %q", got, want)
	}
	if len(b.args) != 3 {
		t.Errorf("args = %v, want 3", b.args)
	}
}
