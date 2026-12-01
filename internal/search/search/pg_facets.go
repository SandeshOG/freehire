// Postgres facet counts for the FTS-only deploy.
//
// CareerSpark runs without Meilisearch: the jobs search is Postgres FTS
// (FTS) and there is no facet index. PGFacets is the facet half of that
// search — it answers FacetCounts, DisjunctiveFacetCounts and DistinctCount
// from the same jobs_read view, reusing the FTS filter translation
// (ftsBuilder) and the same base window (open, live, non-duplicate,
// non-private, India-only), so the counts are the counts of the rows the FTS
// search serves for the same parameters.
//
// The feed scope rides in the filter, not in a separate parameter: the
// handler ANDs FreeOnlyFragment (posted_ts <= the 15-day cutoff) onto the
// filter for free callers, exactly as Client.Search does for the list. The
// counter only ever reads the filter, so it counts the same rows the list
// shows — a free caller never gets live-inclusive totals. Facet counts are
// aggregates, so no per-job masking applies; the scope is the whole story.
//
// Four attributes are deliberately uncomputable from jobs_read and are
// omitted from every distribution (their filter fragments are already
// skipped by the FTS translator, so list and counts stay consistent):
//
//   - role_type: a Go multilingual title matcher (dict/roletype Derive),
//     not replicable in SQL without drifting from it.
//   - ai_archetype: a Go rule table over skills and category
//     (ai/aiarchetype Derive) — a SQL copy would drift.
//   - source_type: the mapping lives in the ingest adapter registry, which
//     the search layer must not import (depguard).
//   - reality.class: a read-time ghost classification with no column.
//
// Those four keep showing their options without counts in the UI, exactly
// as every facet does today while the endpoint 503s. Every other facet the
// UI displays gets counts.
//
// Cost: the distributions are GROUP BYs over the filtered set (~140k rows
// today) with no dedicated indexes — the filtered set has to be scanned
// either way, and a new index per facet would be thirty indexes slowing
// every ingest. The handler caches plain counts for five minutes and
// collapses concurrent misses with singleflight, and the counter bounds
// itself to four concurrent facet queries so the list and search endpoints
// keep pool headroom.
package search

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"sync"

	"github.com/jackc/pgx/v5/pgxpool"
	"golang.org/x/sync/errgroup"

	"github.com/strelov1/freehire/internal/job/jobview"
)

// pgFacetConcurrency bounds how many facet SQL queries run at once. The API
// pool is small (maxConns 10), and a disjunctive request fans out to dozens
// of GROUP BYs; four in flight keeps the list and search endpoints from
// starving while the 30s facet timeout still has ample room.
const pgFacetConcurrency = 4

// pgFacetValues maps every computable facet attribute (the index attribute,
// as the handler requests it — enrichment facets carry the "enrichment."
// prefix) to the SQL expression
// yielding one value per matching row. The expression is the SAME one the
// FTS translator uses for that attribute's equality fragment, so a facet's
// counts are the counts of the rows the filter selects. Scalar expressions
// yield one value per row; set-returning expressions (unnest,
// jsonb_array_elements_text) yield one row per element, so multi-valued
// attributes count each value. NULL values are excluded from every
// distribution: a row that does not state a value is not a value.
var pgFacetValues = map[string]string{
	"source":                     "source",
	"company_slug":               "company_slug",
	"regions":                    "unnest(regions)",
	"work_mode":                  "work_mode",
	"enrichment.employment_type": "enrichment->>'employment_type'",
	"enrichment.education_level": "enrichment->>'education_level'",
	"enrichment.seniority":       "enrichment->>'seniority'",
	"enrichment.category":        "enrichment->>'category'",
	"enrichment.domains":         "jsonb_array_elements_text(enrichment->'domains')",
	"countries":                  "unnest(countries)",
	"cities":                     "unnest(cities)",
	"metros":                     "unnest(metros)",
	"enrichment.company_type":    "enrichment->>'company_type'",
	"enrichment.company_size":    "enrichment->>'company_size'",
	"enrichment.salary_currency": "enrichment->>'salary_currency'",
	"enrichment.salary_period":   "enrichment->>'salary_period'",
	"skills":                     "unnest(skills)",
	// is_tech is a nullable boolean column: rows that do not state it carry
	// neither value.
	"is_tech": "CASE WHEN is_tech THEN 'true' WHEN NOT is_tech THEN 'false' END",
	// Equity is a top-level text column (NULL when unstated), not enrichment.
	"equity":                      "equity",
	"clearance_levels":            "unnest(clearance_levels)",
	"collections":                 "unnest(collections)",
	"enrichment.relocation":       "enrichment->>'relocation'",
	"enrichment.english_level":    "enrichment->>'english_level'",
	"enrichment.posting_language": "enrichment->>'posting_language'",
	"perks":                       "unnest(perks)",
	"engagement":                  "unnest(engagement)",
	// visa_sponsorship is a JSON boolean. String comparison, not a boolean
	// cast: a malformed value degrades to "unstated" instead of failing the
	// whole endpoint (the filter translator casts, and keeps that exposure).
	"enrichment.visa_sponsorship": "CASE WHEN enrichment->>'visa_sponsorship' = 'true' THEN 'true' WHEN enrichment->>'visa_sponsorship' = 'false' THEN 'false' END",
}

// pgFacetBoolTrue maps true-or-absent attributes to the condition selecting
// the rows that carry the value "true". Rows failing the condition carry no
// value at all — there is no "false" bucket for these, matching the
// Meilisearch distributions (a missing attribute is not a value).
var pgFacetBoolTrue = map[string]string{
	// requires_clearance and via_recruiter are nullable booleans: only TRUE
	// rows carry the value.
	"requires_clearance": "requires_clearance IS TRUE",
	"via_recruiter":      "via_recruiter IS TRUE",
	// ai_interview is derived from the count of AI-interview reports.
	"ai_interview": "ai_interview_reports > 0",
}

// pgFacetStats maps continuous numeric attributes to the guarded numeric
// expression MIN/MAX is taken over. Stats never produce a distribution; the
// handler drops numeric distributions anyway (statOnly). The regex guard
// keeps one malformed value from failing the whole endpoint: a value that
// is not a plain number is treated as unstated. (The filter translator
// casts unguarded and keeps that exposure for search filters.)
//
// attr is the index attribute ("enrichment.salary_min"); the JSON key is the
// part after the "enrichment." prefix.
func pgFacetStatExpr(attr string) string {
	expr := "enrichment->>'" + strings.TrimPrefix(attr, "enrichment.") + "'"
	return "CASE WHEN " + expr + " ~ '^-?[0-9]+(\\.[0-9]+)?([eE][+-]?[0-9]+)?$' THEN (" + expr + ")::numeric END"
}

var pgFacetStatAttrs = []string{"enrichment.salary_min", "enrichment.salary_max", "enrichment.experience_years_min"}

// pgFacetsOmitted lists the facet attributes the counter cannot compute from
// jobs_read. They are omitted from every distribution rather than answered
// wrong; see the package comment.
var pgFacetsOmitted = []string{"role_type", "ai_archetype", "source_type", "reality.class"}

// PGFacets counts facets in Postgres. It satisfies the handler's facetCounter
// interface (FacetCounts, DisjunctiveFacetCounts, DistinctCount).
type PGFacets struct {
	pool *pgxpool.Pool
	sem  chan struct{}
	// autoApply is the provider list for auto_apply_available, snapshotted
	// from jobview.AutoApplyProviders at construction. The Go map stays the
	// single source of truth; the counter reads its own copy so a query's
	// parameter list is built once.
	autoApply []string
}

// NewPGFacets returns a Postgres-backed facet counter sharing pool with the
// FTS searcher. pool must be non-nil; the caller (register_search) guards it
// so a nil *PGFacets never lands in the facetCounter interface.
func NewPGFacets(pool *pgxpool.Pool) *PGFacets {
	providers := make([]string, 0, len(jobview.AutoApplyProviders))
	for provider := range jobview.AutoApplyProviders {
		providers = append(providers, provider)
	}
	return &PGFacets{pool: pool, sem: make(chan struct{}, pgFacetConcurrency), autoApply: providers}
}

// baseWhere builds the shared WHERE clause for one facet query: the open,
// India-only window, the keyword predicate, and the caller's filter groups,
// translated exactly as FTS.Search translates them. args holds the query
// parameters in $n order.
//
// A filter shape the translator cannot read is an error, never a widening:
// silently dropping a fragment could count rows outside the caller's scope
// (notably the free-feed fragment). The handler only ever passes nil,
// [][]string, []string, or a plain string fragment.
func (c *PGFacets) baseWhere(query string, filter any) (string, []any, error) {
	b := &ftsBuilder{}
	// Same window as FTS.Search: open, live, non-duplicate, non-private.
	b.conds = append(b.conds, "closed_at IS NULL AND duplicate_of IS NULL AND NOT is_private")
	// Same India scope as FTS.Search.
	india := b.arg(indiaSources)
	b.conds = append(b.conds, "(countries @> ARRAY['IN'] OR source = ANY("+india+"))")
	// Same keyword predicate as FTS.Search: title, company, description.
	if q := strings.TrimSpace(query); q != "" {
		tsquery := "plainto_tsquery('english', " + b.arg(q) + ")"
		b.conds = append(b.conds, "to_tsvector('english', title || ' ' || company || ' ' || coalesce(description, '')) @@ "+tsquery)
	}
	switch flt := filter.(type) {
	case nil:
		// No filter groups.
	case [][]string:
		for _, group := range flt {
			b.and(group)
		}
	case []string:
		b.and(flt)
	case string:
		// A single fragment, e.g. the free-feed fragment ANDed onto a nil
		// base filter by AndFragment.
		b.and([]string{flt})
	default:
		return "", nil, fmt.Errorf("search: pg facets: unsupported filter shape %T: %w", filter, ErrBadQuery)
	}
	return strings.Join(b.conds, " AND "), b.args, nil
}

// acquire takes one slot of the facet semaphore, or fails on cancellation.
func (c *PGFacets) acquire(ctx context.Context) error {
	select {
	case c.sem <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (c *PGFacets) release() { <-c.sem }

// queryTotal counts the rows matching where.
func (c *PGFacets) queryTotal(ctx context.Context, where string, args []any) (int64, error) {
	if err := c.acquire(ctx); err != nil {
		return 0, err
	}
	defer c.release()
	var total int64
	if err := c.pool.QueryRow(ctx, "SELECT count(*) FROM jobs_read WHERE "+where, args...).Scan(&total); err != nil {
		return 0, err
	}
	return total, nil
}

// queryDistribution counts one facet's values over the rows matching where.
// The value expression is read from pgFacetValues (scalar or set-returning)
// or pgFacetBoolTrue (true-or-absent). An attribute with no entry — the
// omitted four, a stat-only numeric, or an unknown name — answers nil, never
// an error and never an empty distribution: the endpoint stays up, and the
// missing key says what it could not count, so the UI keeps showing that
// facet's options without counts (today's degrade) instead of an empty list.
func (c *PGFacets) queryDistribution(ctx context.Context, where string, args []any, attr string) (map[string]int64, error) {
	if attr == "auto_apply_available" {
		return c.queryBoolTrue(ctx, where, args, "source = ANY($"+strconv.Itoa(len(args)+1)+")", append(args, c.autoApply))
	}
	if cond, ok := pgFacetBoolTrue[attr]; ok {
		return c.queryBoolTrue(ctx, where, args, cond, args)
	}
	expr, ok := pgFacetValues[attr]
	if !ok {
		return nil, nil
	}
	if err := c.acquire(ctx); err != nil {
		return nil, err
	}
	defer c.release()
	rows, err := c.pool.Query(ctx,
		"SELECT v, count(*) AS n FROM (SELECT "+expr+" AS v FROM jobs_read WHERE "+where+") s "+
			"WHERE v IS NOT NULL GROUP BY v ORDER BY n DESC, v ASC LIMIT "+strconv.Itoa(maxValuesPerFacet),
		args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	dist := map[string]int64{}
	for rows.Next() {
		var value string
		var n int64
		if err := rows.Scan(&value, &n); err != nil {
			return nil, err
		}
		dist[value] = n
	}
	return dist, rows.Err()
}

// queryBoolTrue answers a true-or-absent attribute: a single "true" bucket
// with the count of rows matching cond, or an empty distribution.
func (c *PGFacets) queryBoolTrue(ctx context.Context, where string, args []any, cond string, condArgs []any) (map[string]int64, error) {
	if err := c.acquire(ctx); err != nil {
		return nil, err
	}
	defer c.release()
	var n int64
	if err := c.pool.QueryRow(ctx, "SELECT count(*) FROM jobs_read WHERE "+where+" AND "+cond, condArgs...).Scan(&n); err != nil {
		return nil, err
	}
	if n == 0 {
		return map[string]int64{}, nil
	}
	return map[string]int64{"true": n}, nil
}

// queryStats returns MIN/MAX for each requested numeric attribute, over the
// rows matching where. Attributes with no stated value are absent from the
// result.
func (c *PGFacets) queryStats(ctx context.Context, where string, args []any, attrs []string) (map[string]FacetStat, error) {
	if len(attrs) == 0 {
		return map[string]FacetStat{}, nil
	}
	if err := c.acquire(ctx); err != nil {
		return nil, err
	}
	defer c.release()
	var sel strings.Builder
	for i, attr := range attrs {
		if i > 0 {
			sel.WriteString(", ")
		}
		expr := pgFacetStatExpr(attr)
		// Positional aliases: the attribute name carries a dot, which is not
		// a valid alias. Scan order matches attrs order.
		sel.WriteString("MIN(" + expr + ") AS m" + strconv.Itoa(i) + ", MAX(" + expr + ") AS x" + strconv.Itoa(i))
	}
	rows, err := c.pool.Query(ctx, "SELECT "+sel.String()+" FROM jobs_read WHERE "+where, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	if !rows.Next() {
		return map[string]FacetStat{}, rows.Err()
	}
	// Scan into pointers-to-pointers: a NULL min/max (no stated value) leaves
	// the slot nil, so the attribute is absent from the stats.
	ptrs := make([]*float64, 2*len(attrs))
	scanArgs := make([]any, 0, 2*len(attrs))
	for i := range ptrs {
		scanArgs = append(scanArgs, &ptrs[i])
	}
	if err := rows.Scan(scanArgs...); err != nil {
		return nil, err
	}
	stats := map[string]FacetStat{}
	for i, attr := range attrs {
		minV, maxV := ptrs[2*i], ptrs[2*i+1]
		if minV == nil || maxV == nil {
			continue
		}
		stats[attr] = FacetStat{Min: *minV, Max: *maxV}
	}
	return stats, rows.Err()
}

// facetSearch is the facetSearcher the shared disjunctive helper and the
// region widening take: total plus one distribution per requested facet plus
// stats for the requested numeric attributes. Region widening is the
// caller's job, exactly as with the Meilisearch client.
func (c *PGFacets) facetSearch(ctx context.Context, query string, filter any, facets []string) (rawFacets, error) {
	where, args, err := c.baseWhere(query, filter)
	if err != nil {
		return rawFacets{}, err
	}
	out := rawFacets{Distribution: map[string]map[string]int64{}, Stats: map[string]FacetStat{}}
	g, gctx := errgroup.WithContext(ctx)
	var mu sync.Mutex
	g.Go(func() error {
		total, err := c.queryTotal(gctx, where, args)
		if err != nil {
			return err
		}
		mu.Lock()
		out.Total = total
		mu.Unlock()
		return nil
	})
	statAttrs := make([]string, 0, len(pgFacetStatAttrs))
	for _, attr := range facets {
		attr := attr
		for _, statAttr := range pgFacetStatAttrs {
			if attr == statAttr {
				statAttrs = append(statAttrs, attr)
				break
			}
		}
		g.Go(func() error {
			dist, err := c.queryDistribution(gctx, where, args, attr)
			if err != nil {
				return err
			}
			if dist == nil {
				// Uncomputable attribute (see queryDistribution): omitted
				// from the answer, never an empty distribution.
				return nil
			}
			mu.Lock()
			out.Distribution[attr] = dist
			mu.Unlock()
			return nil
		})
	}
	if len(statAttrs) > 0 {
		g.Go(func() error {
			stats, err := c.queryStats(gctx, where, args, statAttrs)
			if err != nil {
				return err
			}
			mu.Lock()
			out.Stats = stats
			mu.Unlock()
			return nil
		})
	}
	if err := g.Wait(); err != nil {
		return rawFacets{}, err
	}
	return out, nil
}

// FacetCounts counts every requested facet under one filter, widening the
// implied regions exactly as the Meilisearch client does.
func (c *PGFacets) FacetCounts(ctx context.Context, p FacetParams) (FacetResult, error) {
	raw, err := c.facetSearch(ctx, p.Query, p.Filter, p.Facets)
	if err != nil {
		return FacetResult{}, queryErr(ctx, "search: pg facets", err)
	}
	res := buildFacetResult(raw)
	if err := widenImpliedRegionCounts(ctx, p.Query, p.Filter, res.Facets["regions"], c.facetSearch); err != nil {
		return FacetResult{}, queryErr(ctx, "search: pg facets", err)
	}
	return res, nil
}

// DisjunctiveFacetCounts counts each facet under the filter minus its own
// selection, reusing the shared helper.
func (c *PGFacets) DisjunctiveFacetCounts(ctx context.Context, query string, reqs []FacetReq, totalFilter any) (FacetResult, error) {
	res, err := disjunctiveFacetCounts(ctx, query, reqs, totalFilter, c.facetSearch)
	if err != nil {
		return FacetResult{}, queryErr(ctx, "search: pg facets", err)
	}
	return res, nil
}

// DistinctCount counts the distinct values of one attribute under the filter.
// Only called with company_slug in practice (the companies facet).
func (c *PGFacets) DistinctCount(ctx context.Context, query string, filter any, attr string) (int64, error) {
	where, args, err := c.baseWhere(query, filter)
	if err != nil {
		return 0, queryErr(ctx, "search: pg facets", err)
	}
	if attr == "auto_apply_available" {
		n, err := c.queryBoolTrue(ctx, where, args, "source = ANY($"+strconv.Itoa(len(args)+1)+")", append(args, c.autoApply))
		if err != nil {
			return 0, queryErr(ctx, "search: pg facets", err)
		}
		if len(n) == 0 {
			return 0, nil
		}
		return 1, nil
	}
	if cond, ok := pgFacetBoolTrue[attr]; ok {
		dist, err := c.queryBoolTrue(ctx, where, args, cond, args)
		if err != nil {
			return 0, queryErr(ctx, "search: pg facets", err)
		}
		if len(dist) == 0 {
			return 0, nil
		}
		return 1, nil
	}
	expr, ok := pgFacetValues[attr]
	if !ok {
		for _, statAttr := range pgFacetStatAttrs {
			if attr == statAttr {
				expr = pgFacetStatExpr(attr)
				ok = true
				break
			}
		}
	}
	if !ok {
		return 0, fmt.Errorf("search: pg facets: cannot count distinct values of %q: %w", attr, ErrBadQuery)
	}
	if err := c.acquire(ctx); err != nil {
		return 0, queryErr(ctx, "search: pg facets", err)
	}
	defer c.release()
	var n int64
	if err := c.pool.QueryRow(ctx,
		"SELECT count(DISTINCT v) FROM (SELECT "+expr+" AS v FROM jobs_read WHERE "+where+") s WHERE v IS NOT NULL",
		args...).Scan(&n); err != nil {
		return 0, queryErr(ctx, "search: pg facets", err)
	}
	return n, nil
}
