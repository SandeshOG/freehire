package search

import (
	"errors"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

// TestFreeOnlyFragment pins the free-feed scope fragment: a posted_ts <= bound
// at the hour-rounded 15-day cutoff, which the translator renders as the
// effective-posting-date predicate.
func TestFreeOnlyFragment(t *testing.T) {
	frag := FreeOnlyFragment()
	if !strings.HasPrefix(frag, "posted_ts <= ") {
		t.Fatalf("FreeOnlyFragment() = %q, want a posted_ts <= bound", frag)
	}
	n, err := strconv.ParseInt(strings.TrimPrefix(frag, "posted_ts <= "), 10, 64)
	if err != nil {
		t.Fatalf("FreeOnlyFragment() = %q, cutoff is not an integer: %v", frag, err)
	}
	cutoff := time.Unix(n, 0)
	now := time.Now()
	// Hour-rounded, so the cutoff sits within the hour before 15 days ago.
	if cutoff.After(now.Add(-FreeOnlyDays*24*time.Hour)) || cutoff.Before(now.Add(-FreeOnlyDays*24*time.Hour-time.Hour)) {
		t.Fatalf("FreeOnlyFragment() cutoff = %v, want within the hour before %d days ago", cutoff, FreeOnlyDays)
	}
	b := &ftsBuilder{}
	got, ok := translateFragment(b, frag)
	if !ok {
		t.Fatalf("translateFragment(%q) = not ok, want the COALESCE predicate", frag)
	}
	if want := "COALESCE(posted_at, created_at) <= to_timestamp($1)"; got != want {
		t.Fatalf("translateFragment(%q) = %q, want %q", frag, got, want)
	}
}

// TestPGFacetCoverage pins the facet vocabulary the counter answers: every
// attribute the handler can request has a value expression, a true-or-absent
// condition, a stats expression, or a documented reason it cannot be counted.
// Adding a facet to StringFacets without deciding its mapping fails here
// instead of silently dropping its counts.
func TestPGFacetCoverage(t *testing.T) {
	all := map[string]bool{}
	for _, attr := range StringFacets {
		all[attr] = true
	}
	for _, attr := range []string{
		"enrichment.visa_sponsorship",
		"enrichment.salary_min",
		"enrichment.salary_max",
		"enrichment.experience_years_min",
	} {
		all[attr] = true
	}
	covered := map[string]bool{"auto_apply_available": true}
	for attr := range pgFacetValues {
		covered[attr] = true
	}
	for attr := range pgFacetBoolTrue {
		covered[attr] = true
	}
	for _, attr := range pgFacetStatAttrs {
		covered[attr] = true
	}
	for _, attr := range pgFacetsOmitted {
		covered[attr] = true
	}
	for attr := range all {
		if !covered[attr] {
			t.Errorf("facet attribute %q has no Postgres mapping and is not on the omitted list", attr)
		}
	}
	for attr := range covered {
		if !all[attr] {
			t.Errorf("Postgres facet mapping for %q has no facet attribute behind it", attr)
		}
	}
	// The four tables must be disjoint: one attribute, one way to count it.
	seen := map[string]string{}
	mark := func(attr, where string) {
		if prev, ok := seen[attr]; ok {
			t.Errorf("facet attribute %q is in both %s and %s", attr, prev, where)
		}
		seen[attr] = where
	}
	for attr := range pgFacetValues {
		mark(attr, "pgFacetValues")
	}
	for attr := range pgFacetBoolTrue {
		mark(attr, "pgFacetBoolTrue")
	}
	for _, attr := range pgFacetStatAttrs {
		mark(attr, "pgFacetStatAttrs")
	}
	for _, attr := range pgFacetsOmitted {
		mark(attr, "pgFacetsOmitted")
		if all[attr] {
			continue
		}
		t.Errorf("omitted facet attribute %q is not a facet attribute", attr)
	}
}

// TestPGFacetDomainsExpr pins the domains guard: jsonb_array_elements_text
// errors on a non-array value, and the enrichment writer's LLM sometimes
// returns a scalar or an object instead of an array, so the expression must
// substitute an empty array for anything that is not one — otherwise a
// single malformed row fails the whole endpoint.
func TestPGFacetDomainsExpr(t *testing.T) {
	expr := pgFacetValues["enrichment.domains"]
	if !strings.HasPrefix(expr, "jsonb_array_elements_text(") {
		t.Errorf("pgFacetValues[enrichment.domains] = %q, want a jsonb_array_elements_text call", expr)
	}
	if !strings.Contains(expr, "jsonb_typeof(enrichment->'domains') = 'array'") {
		t.Errorf("pgFacetValues[enrichment.domains] = %q, want the array-type guard", expr)
	}
	if !strings.Contains(expr, "ELSE '[]'::jsonb") {
		t.Errorf("pgFacetValues[enrichment.domains] = %q, want the empty-array fallback", expr)
	}
	if !pgFacetIsSetValued(expr) {
		t.Errorf("pgFacetIsSetValued(enrichment.domains) = false, want true (the guard must not change the split)")
	}
}

// TestPGFacetStatExpr pins the numeric guard: a malformed enrichment value
// degrades to unstated instead of failing the endpoint.
func TestPGFacetStatExpr(t *testing.T) {
	expr := pgFacetStatExpr("enrichment.salary_min")
	if !strings.Contains(expr, "::numeric") {
		t.Errorf("pgFacetStatExpr(%q) = %q, want a numeric cast", "enrichment.salary_min", expr)
	}
	if !strings.Contains(expr, "enrichment->>'salary_min'") {
		t.Errorf("pgFacetStatExpr(%q) = %q, want the enrichment read", "enrichment.salary_min", expr)
	}
	if !strings.Contains(expr, "~ '^-?[0-9]+") {
		t.Errorf("pgFacetStatExpr(%q) = %q, want the numeric guard", "enrichment.salary_min", expr)
	}
}

// TestPGCombinedSQL pins the single-scan query: GROUPING SETS over the
// scalar attributes, one FILTER count per true-or-absent attribute, and the
// jobs table — never the jobs_read view with its per-row activity join.
func TestPGCombinedSQL(t *testing.T) {
	sql, args := pgCombinedSQL("closed_at IS NULL", []any{"in"}, []string{"naukri"})
	if !strings.Contains(sql, "FROM jobs WHERE closed_at IS NULL") {
		t.Errorf("pgCombinedSQL() = %q, want FROM jobs", sql)
	}
	if strings.Contains(sql, "jobs_read") {
		t.Errorf("pgCombinedSQL() = %q, want no jobs_read", sql)
	}
	if !strings.Contains(sql, "GROUP BY GROUPING SETS") {
		t.Errorf("pgCombinedSQL() = %q, want GROUPING SETS", sql)
	}
	if !strings.Contains(sql, "GROUPING(") {
		t.Errorf("pgCombinedSQL() = %q, want the GROUPING mask", sql)
	}
	// One value column per scalar attribute, one FILTER count per
	// true-or-absent attribute, and the auto-apply list as the last
	// parameter.
	if got := strings.Count(sql, " AS v"); got != len(pgCombinedScalarAttrs) {
		t.Errorf("pgCombinedSQL() has %d value columns, want %d", got, len(pgCombinedScalarAttrs))
	}
	if got := strings.Count(sql, "FILTER (WHERE"); got != len(pgFacetBoolTrue)+1 {
		t.Errorf("pgCombinedSQL() has %d FILTER counts, want %d", got, len(pgFacetBoolTrue)+1)
	}
	if !strings.Contains(sql, "source = ANY($2)") {
		t.Errorf("pgCombinedSQL() = %q, want the auto-apply parameter last", sql)
	}
	if len(args) != 2 {
		t.Fatalf("pgCombinedSQL() args = %#v, want the base args plus the provider list", args)
	}
	if got, ok := args[1].([]string); !ok || len(got) != 1 || got[0] != "naukri" {
		t.Errorf("pgCombinedSQL() args[1] = %#v, want [naukri]", args[1])
	}
}

// TestPGCombinedScalarPartition pins the split behind the single scan: every
// scalar-valued facet attribute is counted by the combined query, and only
// the set-valued ones and company_slug keep their own query.
func TestPGCombinedScalarPartition(t *testing.T) {
	if !slices.IsSorted(pgCombinedScalarAttrs) {
		t.Errorf("pgCombinedScalarAttrs = %v, want sorted (the GROUPING mask indexes it)", pgCombinedScalarAttrs)
	}
	inCombined := map[string]bool{}
	for _, attr := range pgCombinedScalarAttrs {
		if inCombined[attr] {
			t.Errorf("pgCombinedScalarAttrs lists %q twice", attr)
		}
		inCombined[attr] = true
	}
	for attr, expr := range pgFacetValues {
		want := !pgFacetIsSetValued(expr) && attr != "company_slug"
		if inCombined[attr] != want {
			t.Errorf("pgCombinedScalarAttrs contains %q = %v, want %v", attr, inCombined[attr], want)
		}
	}
	for _, attr := range []string{"regions", "countries", "cities", "metros", "skills", "enrichment.domains", "clearance_levels", "collections", "perks", "engagement"} {
		if !pgFacetIsSetValued(pgFacetValues[attr]) {
			t.Errorf("pgFacetIsSetValued(%q) = false, want true", attr)
		}
	}
}

// TestPGFacetsBaseWhere checks the shared WHERE clause on SQL text and
// parameters only — no database. The counter reuses the FTS translator, so
// the clause must be the same window the FTS search serves.
func TestPGFacetsBaseWhere(t *testing.T) {
	c := &PGFacets{}
	cases := []struct {
		name      string
		query     string
		filter    any
		wantSQL   []string
		notSQL    []string
		wantArgs  []any
		wantErrIs error
	}{
		{
			name:     "no query no filter is the open India window",
			wantSQL:  []string{"closed_at IS NULL AND duplicate_of IS NULL AND NOT is_private AND closed_reason <> 'employer_deleted'", "(countries @> ARRAY['in'] OR source = ANY($1))"},
			wantArgs: []any{indiaSources},
		},
		{
			name:     "keyword adds the plainto_tsquery predicate",
			query:    "golang",
			wantSQL:  []string{"to_tsvector('english', title || ' ' || company || ' ' || coalesce(description, '')) @@ plainto_tsquery('english', $2)"},
			wantArgs: []any{indiaSources, "golang"},
		},
		{
			name:     "filter groups translate like the FTS search",
			filter:   [][]string{{`source = "naukri"`, `work_mode = "remote"`}},
			wantSQL:  []string{"source = $2", "work_mode = $3"},
			wantArgs: []any{indiaSources, "naukri", "remote"},
		},
		{
			name:     "free-feed fragment reads the effective posting date",
			filter:   FreeOnlyFragment(),
			wantSQL:  []string{"COALESCE(posted_at, created_at) <= to_timestamp($2)"},
			wantArgs: nil, // args asserted loosely: the cutoff is time-dependent
		},
		{
			name:   "free-feed fragment ANDed onto a filter group",
			filter: [][]string{{`source = "naukri"`}, {FreeOnlyFragment()}},
			wantSQL: []string{
				"source = $2",
				"COALESCE(posted_at, created_at) <= to_timestamp($3)",
			},
		},
		{
			name:      "an unreadable filter shape is an error, never a widening",
			filter:    map[string]string{"source": "naukri"},
			wantErrIs: ErrBadQuery,
		},
		{
			name:    "an unsupported fragment is skipped like the FTS search",
			filter:  [][]string{{`role_type = "people_manager"`, `source = "naukri"`}},
			wantSQL: []string{"source = $2"},
			notSQL:  []string{"role_type"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			where, args, err := c.baseWhere(tc.query, tc.filter)
			if tc.wantErrIs != nil {
				if err == nil || !errors.Is(err, tc.wantErrIs) {
					t.Fatalf("baseWhere() err = %v, want %v", err, tc.wantErrIs)
				}
				return
			}
			if err != nil {
				t.Fatalf("baseWhere() err = %v", err)
			}
			for _, want := range tc.wantSQL {
				if !strings.Contains(where, want) {
					t.Errorf("baseWhere() SQL = %q, want substring %q", where, want)
				}
			}
			for _, not := range tc.notSQL {
				if strings.Contains(where, not) {
					t.Errorf("baseWhere() SQL = %q, want no %q", where, not)
				}
			}
			if tc.wantArgs != nil {
				if !reflect.DeepEqual(args, tc.wantArgs) {
					t.Errorf("baseWhere() args = %#v, want %#v", args, tc.wantArgs)
				}
			}
		})
	}
}
