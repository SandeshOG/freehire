//go:build integration

// Integration tests for PGFacets against a real Postgres (testdb). They prove
// the counts match the rows the FTS search serves for the same parameters —
// including the free-feed scope — without Meilisearch. Run with:
//
//	go test -tags=integration ./internal/search/search/
package search

import (
	"context"
	"net/url"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/strelov1/freehire/internal/platform/testdb"
)

// seedPGFacetsJobs plants one small catalogue: eight countable rows, one
// non-India row, one live row, one closed row, one duplicate and one private
// row. Posted dates are 20 days ago (free feed) except the live row (1 day
// ago) and the NULL-posted_at row (created 20 days ago, so its effective
// posting date is 20 days ago).
func seedPGFacetsJobs(t *testing.T, pool *pgxpool.Pool) {
	t.Helper()
	ctx := context.Background()
	_, err := pool.Exec(ctx, `
INSERT INTO jobs (source, external_id, url, title, company, company_slug, public_slug,
  countries, regions, cities, metros, skills, work_mode, is_tech, posted_at, enrichment,
  requires_clearance, via_recruiter, ai_interview_reports, equity, clearance_levels, perks, engagement, collections)
VALUES
  ('naukri', 'pg-a', 'https://example.test/a', 'Senior Golang Engineer', 'Acme', 'acme', 'seed-a',
   ARRAY['in'], ARRAY['in'], ARRAY['Bengaluru'], ARRAY['Bengaluru'], ARRAY['go','postgres'], 'remote', true,
   now() - interval '20 days',
   '{"seniority":"senior","category":"backend","salary_min":100000,"salary_max":200000,"experience_years_min":3}'::jsonb,
   false, false, 0, NULL, NULL, NULL, NULL, NULL),
  ('hirist', 'pg-b', 'https://example.test/b', 'Frontend Engineer', 'Acme', 'acme', 'seed-b',
   ARRAY['in'], ARRAY['in'], ARRAY['Mumbai'], ARRAY['Mumbai'], ARRAY['react'], 'hybrid', true,
   now() - interval '20 days',
   '{"seniority":"middle","category":"frontend","salary_min":80000,"salary_max":150000,"experience_years_min":2}'::jsonb,
   false, false, 0, NULL, NULL, NULL, NULL, NULL),
  ('linkedin', 'pg-c', 'https://example.test/c', 'Backend Engineer', 'Outland', 'outland', 'seed-c',
   ARRAY['US'], ARRAY['us'], ARRAY['Austin'], ARRAY['Austin'], ARRAY['go'], 'remote', true,
   now() - interval '20 days',
   '{"seniority":"senior","category":"backend","salary_min":100000,"salary_max":200000,"experience_years_min":3}'::jsonb,
   false, false, 0, NULL, NULL, NULL, NULL, NULL),
  ('naukri', 'pg-d', 'https://example.test/d', 'Data Analyst', 'Globex', 'globex', 'seed-d',
   ARRAY['in'], ARRAY['in'], ARRAY['Pune'], ARRAY['Pune'], ARRAY['python'], 'onsite', true,
   now() - interval '1 day',
   '{"seniority":"junior","category":"data","salary_min":90000,"salary_max":180000,"experience_years_min":1}'::jsonb,
   false, false, 0, NULL, NULL, NULL, NULL, NULL),
  ('naukri', 'pg-e', 'https://example.test/e', 'Backend Engineer', 'Acme', 'acme', 'seed-e',
   ARRAY['in'], ARRAY['in'], ARRAY['Bengaluru'], ARRAY['Bengaluru'], ARRAY['go'], 'remote', true,
   now() - interval '20 days',
   '{"seniority":"senior","category":"backend","salary_min":100000,"salary_max":200000,"experience_years_min":3}'::jsonb,
   false, false, 0, NULL, NULL, NULL, NULL, NULL),
  ('naukri', 'pg-g', 'https://example.test/g', 'Backend Engineer', 'Acme', 'acme', 'seed-g',
   ARRAY['in'], ARRAY['in'], ARRAY['Bengaluru'], ARRAY['Bengaluru'], ARRAY['go'], 'remote', true,
   now() - interval '20 days',
   '{"seniority":"senior","category":"backend","salary_min":100000,"salary_max":200000,"experience_years_min":3}'::jsonb,
   false, false, 0, NULL, NULL, NULL, NULL, NULL),
  ('naukri', 'pg-h', 'https://example.test/h', 'Backend Engineer', 'Globex', 'globex', 'seed-h',
   ARRAY['in'], ARRAY['in'], ARRAY['Delhi'], ARRAY['Delhi'], ARRAY['go'], 'remote', true,
   NULL,
   '{"seniority":"senior","category":"backend","salary_min":120000,"salary_max":240000,"experience_years_min":5}'::jsonb,
   false, false, 0, NULL, NULL, NULL, NULL, NULL),
  ('naukri', 'pg-i', 'https://example.test/i', 'Backend Engineer', 'Globex', 'globex', 'seed-i',
   ARRAY['in'], ARRAY['uk'], ARRAY['Bengaluru'], ARRAY['Bengaluru'], ARRAY['go'], 'remote', true,
   now() - interval '20 days',
   '{"seniority":"senior","category":"backend","salary_min":110000,"salary_max":220000,"experience_years_min":4}'::jsonb,
   false, false, 0, NULL, NULL, NULL, NULL, NULL),
  ('naukri', 'pg-j', 'https://example.test/j', 'Backend Engineer', 'Globex', 'globex', 'seed-j',
   ARRAY['in'], ARRAY['eu'], ARRAY['Mumbai'], ARRAY['Mumbai'], ARRAY['react'], 'hybrid', true,
   now() - interval '20 days',
   '{"seniority":"middle","category":"backend","salary_min":70000,"salary_max":140000,"experience_years_min":2}'::jsonb,
   false, false, 0, NULL, NULL, NULL, NULL, NULL),
  ('greenhouse', 'pg-k', 'https://example.test/k', 'Backend Engineer', 'Globex', 'globex', 'seed-k',
   ARRAY['in'], ARRAY['in'], ARRAY['Delhi'], ARRAY['Delhi'], ARRAY['go'], 'onsite', true,
   now() - interval '20 days',
   '{"seniority":"junior","category":"backend","salary_min":130000,"salary_max":260000,"experience_years_min":6}'::jsonb,
   false, false, 0, NULL, NULL, NULL, NULL, NULL),
  ('naukri', 'pg-l', 'https://example.test/l', 'Backend Engineer', 'Globex', 'globex', 'seed-l',
   ARRAY['in'], ARRAY['in'], ARRAY['Bengaluru'], ARRAY['Bengaluru'], ARRAY['go','python'], 'remote', false,
   now() - interval '20 days',
   '{"seniority":"senior","category":"backend","salary_min":95000,"salary_max":190000,"experience_years_min":3,
     "domains":["fintech"],"visa_sponsorship":true,"salary_currency":"INR","salary_period":"monthly",
     "company_type":"startup","company_size":"51-200","education_level":"bachelor","relocation":"yes",
     "english_level":"fluent","posting_language":"en","employment_type":"full-time"}'::jsonb,
   true, true, 2, '0.1%', ARRAY['secret'], ARRAY['gym'], ARRAY['full-time'], ARRAY['yc'])
`)
	if err != nil {
		t.Fatalf("seed jobs: %v", err)
	}
	// The rows the window must exclude: closed, private, and a duplicate of
	// seed-a. They need seed-a's id, so they go in after the main insert.
	// seed-h's created_at is also moved 20 days back: its posted_at is NULL,
	// so its effective posting date is its created_at.
	_, err = pool.Exec(ctx, `
UPDATE jobs SET closed_at = now() WHERE public_slug = 'seed-e';
UPDATE jobs SET is_private = true WHERE public_slug = 'seed-g';
UPDATE jobs SET created_at = now() - interval '20 days' WHERE public_slug = 'seed-h';
INSERT INTO jobs (source, external_id, url, title, company, company_slug, public_slug,
  countries, posted_at, duplicate_of, enrichment)
VALUES ('naukri', 'pg-f', 'https://example.test/f', 'Backend Engineer', 'Acme', 'acme', 'seed-f',
  ARRAY['in'], now() - interval '20 days',
  (SELECT id FROM jobs WHERE public_slug = 'seed-a'), '{}'::jsonb);
`)
	if err != nil {
		t.Fatalf("seed excluded rows: %v", err)
	}
}

// pgFacetsAttrs is every attribute the handler can request: all string facets
// plus the extras.
func pgFacetsAttrs() []string {
	attrs := make([]string, 0, len(StringFacets)+4)
	for _, attr := range StringFacets {
		attrs = append(attrs, attr)
	}
	attrs = append(attrs,
		"enrichment.visa_sponsorship",
		"enrichment.salary_min",
		"enrichment.salary_max",
		"enrichment.experience_years_min",
	)
	return attrs
}

func TestPGFacetsIntegration_Counts(t *testing.T) {
	ctx := context.Background()
	pool := testdb.Pool(t)
	seedPGFacetsJobs(t, pool)
	c := NewPGFacets(pool)

	res, err := c.FacetCounts(ctx, FacetParams{Facets: pgFacetsAttrs()})
	if err != nil {
		t.Fatalf("FacetCounts: %v", err)
	}
	// Eight countable rows: the non-India, closed, duplicate and private rows
	// are outside the window.
	if res.Total != 8 {
		t.Fatalf("total = %d, want 8", res.Total)
	}
	dist := func(attr string) map[string]int64 { return res.Facets[attr] }
	want := func(attr string, values map[string]int64) {
		t.Helper()
		got := dist(attr)
		if len(got) != len(values) {
			t.Errorf("%s = %v, want %v", attr, got, values)
			return
		}
		for v, n := range values {
			if got[v] != n {
				t.Errorf("%s[%q] = %d, want %d", attr, v, got[v], n)
			}
		}
	}
	want("source", map[string]int64{"naukri": 6, "hirist": 1, "greenhouse": 1})
	want("company_slug", map[string]int64{"acme": 2, "globex": 6})
	want("work_mode", map[string]int64{"remote": 4, "hybrid": 2, "onsite": 2})
	want("enrichment.seniority", map[string]int64{"senior": 4, "middle": 2, "junior": 2})
	want("enrichment.category", map[string]int64{"backend": 6, "frontend": 1, "data": 1})
	want("skills", map[string]int64{"go": 4, "postgres": 1, "react": 2, "python": 2})
	// Regions: uk implies eu, so the eu bucket counts both eu and uk rows.
	want("regions", map[string]int64{"in": 6, "uk": 1, "eu": 2})
	want("cities", map[string]int64{"Bengaluru": 3, "Mumbai": 2, "Delhi": 2, "Pune": 1})
	want("metros", map[string]int64{"Bengaluru": 3, "Mumbai": 2, "Delhi": 2, "Pune": 1})
	want("is_tech", map[string]int64{"true": 7, "false": 1})
	want("auto_apply_available", map[string]int64{"true": 1})
	want("requires_clearance", map[string]int64{"true": 1})
	want("via_recruiter", map[string]int64{"true": 1})
	want("ai_interview", map[string]int64{"true": 1})
	want("equity", map[string]int64{"0.1%": 1})
	want("clearance_levels", map[string]int64{"secret": 1})
	want("perks", map[string]int64{"gym": 1})
	want("engagement", map[string]int64{"full-time": 1})
	want("domains", map[string]int64{"fintech": 1})
	want("enrichment.visa_sponsorship", map[string]int64{"true": 1})
	want("enrichment.salary_currency", map[string]int64{"INR": 1})
	want("enrichment.salary_period", map[string]int64{"monthly": 1})
	want("enrichment.company_type", map[string]int64{"startup": 1})
	want("enrichment.company_size", map[string]int64{"51-200": 1})
	want("enrichment.education_level", map[string]int64{"bachelor": 1})
	want("enrichment.relocation", map[string]int64{"yes": 1})
	want("enrichment.english_level", map[string]int64{"fluent": 1})
	want("enrichment.posting_language", map[string]int64{"en": 1})
	want("enrichment.employment_type", map[string]int64{"full-time": 1})
	want("collections", map[string]int64{"yc": 1})
	// The uncomputable four are omitted, never answered wrong.
	for _, attr := range []string{"role_type", "ai_archetype", "source_type", "reality.class"} {
		if _, ok := res.Facets[attr]; ok {
			t.Errorf("facets[%q] is present, want it omitted", attr)
		}
	}
	// Stats are min/max over the eight rows.
	stat := func(attr string, min, max float64) {
		t.Helper()
		got, ok := res.Stats[attr]
		if !ok {
			t.Errorf("stats[%q] missing", attr)
			return
		}
		if got.Min != min || got.Max != max {
			t.Errorf("stats[%q] = {%v, %v}, want {%v, %v}", attr, got.Min, got.Max, min, max)
		}
	}
	stat("enrichment.salary_min", 70000, 130000)
	stat("enrichment.salary_max", 140000, 260000)
	stat("enrichment.experience_years_min", 1, 6)

	companies, err := c.DistinctCount(ctx, "", nil, "company_slug")
	if err != nil {
		t.Fatalf("DistinctCount: %v", err)
	}
	if companies != 2 {
		t.Errorf("DistinctCount(company_slug) = %d, want 2", companies)
	}
}

func TestPGFacetsIntegration_FreeOnlyScope(t *testing.T) {
	ctx := context.Background()
	pool := testdb.Pool(t)
	seedPGFacetsJobs(t, pool)
	c := NewPGFacets(pool)

	// The free-feed fragment alone: the live row drops out, the NULL-posted_at
	// row stays (its effective date is its created_at, 20 days ago).
	res, err := c.FacetCounts(ctx, FacetParams{Filter: FreeOnlyFragment(), Facets: pgFacetsAttrs()})
	if err != nil {
		t.Fatalf("FacetCounts(free): %v", err)
	}
	if res.Total != 7 {
		t.Fatalf("free total = %d, want 7", res.Total)
	}
	if got := res.Facets["source"]["naukri"]; got != 5 {
		t.Errorf("free source[naukri] = %d, want 5", got)
	}

	// The fragment ANDed onto a filter group, as the handler does.
	filter := AndFragment(FilterFromValues(url.Values{"source": {"naukri"}}), FreeOnlyFragment())
	res, err = c.FacetCounts(ctx, FacetParams{Filter: filter, Facets: []string{"enrichment.seniority"}})
	if err != nil {
		t.Fatalf("FacetCounts(free+source): %v", err)
	}
	if res.Total != 5 {
		t.Fatalf("free+naukri total = %d, want 5", res.Total)
	}
	if got := res.Facets["enrichment.seniority"]; len(got) != 1 || got["senior"] != 4 {
		t.Errorf("free+naukri seniority = %v, want {senior: 4}", got)
	}

	// Disjunctive counting under the scope: each facet counts under the
	// filter minus its own selection, the total under the full filter.
	reqs := []FacetReq{
		{Attr: "source", Filter: FreeOnlyFragment()},
		{Attr: "enrichment.seniority", Filter: filter},
	}
	res, err = c.DisjunctiveFacetCounts(ctx, "", reqs, filter)
	if err != nil {
		t.Fatalf("DisjunctiveFacetCounts(free): %v", err)
	}
	if res.Total != 5 {
		t.Fatalf("disjunctive total = %d, want 5", res.Total)
	}
	if got := res.Facets["source"]; len(got) != 3 || got["naukri"] != 5 || got["hirist"] != 1 || got["greenhouse"] != 1 {
		t.Errorf("disjunctive source = %v, want {naukri: 5, hirist: 1, greenhouse: 1}", got)
	}
	if got := res.Facets["enrichment.seniority"]; len(got) != 1 || got["senior"] != 4 {
		t.Errorf("disjunctive seniority = %v, want {senior: 4}", got)
	}
}

func TestPGFacetsIntegration_Keyword(t *testing.T) {
	ctx := context.Background()
	pool := testdb.Pool(t)
	seedPGFacetsJobs(t, pool)
	c := NewPGFacets(pool)

	res, err := c.FacetCounts(ctx, FacetParams{Query: "golang", Facets: []string{"source"}})
	if err != nil {
		t.Fatalf("FacetCounts(golang): %v", err)
	}
	if res.Total != 1 {
		t.Fatalf("keyword total = %d, want 1", res.Total)
	}
	if got := res.Facets["source"]; len(got) != 1 || got["naukri"] != 1 {
		t.Errorf("keyword source = %v, want {naukri: 1}", got)
	}
}

// TestPGFacetsIntegration_NonArrayDomains is the regression test for the
// live facets 500: jsonb_array_elements_text errors on a non-array value,
// and the enrichment writer's LLM sometimes stores domains as a scalar
// string or an object instead of an array. Those rows must still count
// toward the total and every other facet; they simply contribute no domains
// value, and the endpoint must stay up.
func TestPGFacetsIntegration_NonArrayDomains(t *testing.T) {
	ctx := context.Background()
	pool := testdb.Pool(t)
	seedPGFacetsJobs(t, pool)
	_, err := pool.Exec(ctx, `
INSERT INTO jobs (source, external_id, url, title, company, company_slug, public_slug,
  countries, posted_at, enrichment)
VALUES
  ('naukri', 'pg-m', 'https://example.test/m', 'Backend Engineer', 'Acme', 'acme', 'seed-m',
   ARRAY['IN'], now() - interval '20 days', '{"domains":"fintech"}'::jsonb),
  ('naukri', 'pg-n', 'https://example.test/n', 'Backend Engineer', 'Acme', 'acme', 'seed-n',
   ARRAY['IN'], now() - interval '20 days', '{"domains":{"name":"fintech"}}'::jsonb);
`)
	if err != nil {
		t.Fatalf("seed non-array domains rows: %v", err)
	}
	c := NewPGFacets(pool)

	res, err := c.FacetCounts(ctx, FacetParams{Facets: pgFacetsAttrs()})
	if err != nil {
		t.Fatalf("FacetCounts(non-array domains): %v", err)
	}
	// Eight countable seed rows plus the two malformed-domains rows.
	if res.Total != 10 {
		t.Fatalf("total = %d, want 10", res.Total)
	}
	// Only the one well-formed seed row counts a domains value.
	if got := res.Facets["enrichment.domains"]; len(got) != 1 || got["fintech"] != 1 {
		t.Errorf("domains = %v, want {fintech: 1}", got)
	}
}
