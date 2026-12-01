package handler

import (
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/strelov1/freehire/internal/search/search"
)

// TestNewSearchBackends_FTSWiresPostgresFacets pins the CareerSpark wiring:
// with the FTS searcher configured, the jobs search comes from FTS and the
// facet counts from Postgres — so /jobs/facets answers instead of 503ing.
// Company search and sitemaps stay nil: they page an index this deploy has
// none of.
func TestNewSearchBackends_FTSWiresPostgresFacets(t *testing.T) {
	// A zero pool is never queried here; it only proves the wiring takes the
	// pool branch. The guard is on nil, not on connectivity.
	pool := &pgxpool.Pool{}
	sb := newSearchBackends(Config{SearchFTS: &search.FTS{}, Pool: pool})
	if sb.jobs == nil {
		t.Error("jobs is nil, want the FTS searcher")
	}
	if sb.facets == nil {
		t.Error("facets is nil, want the Postgres counter")
	}
	if sb.companies != nil {
		t.Error("companies is non-nil, want it unconfigured")
	}
	if sb.sitemapJobs != nil || sb.sitemapCompanies != nil || sb.sitemapFreshJobs != nil {
		t.Error("a sitemap is non-nil, want them unconfigured")
	}
}

// A nil pool must not produce a nil *PGFacets inside the facetCounter
// interface: that non-nil interface would defeat the handlers' nil checks
// and then dereference nil on the first query.
func TestNewSearchBackends_FTSWithoutPoolLeavesFacetsNil(t *testing.T) {
	sb := newSearchBackends(Config{SearchFTS: &search.FTS{}})
	if sb.jobs == nil {
		t.Error("jobs is nil, want the FTS searcher")
	}
	if sb.facets != nil {
		t.Error("facets is non-nil with no pool, want the 503 path")
	}
}
