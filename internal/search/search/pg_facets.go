// Postgres facet counts for the FTS-only deploy.
//
// CareerSpark runs without Meilisearch: the jobs search is Postgres FTS
// (FTS) and there is no facet index. PGFacets is the facet half of that
// search — it answers FacetCounts, DisjunctiveFacetCounts and DistinctCount
// from the jobs table, reusing the FTS filter translation
// (ftsBuilder) and the same base window (open, live, non-duplicate,
// non-private, India-only), so the counts are the counts of the rows the FTS
// search serves for the same parameters.
//
// The counter reads jobs, not the jobs_read view: the view LEFT JOINs every
// row to job_activity, and a facet aggregation touches every matching row,
// so the join costs one index lookup per row per facet — on the 1-OCPU Micro
// that put a plain facets call past the 30s timeout. No facet reads an
// activity column (last_seen_at, hydrated_at, liveness_strikes), and the
// view's only other filter, closed_reason <> 'employer_deleted', is stated
// in the base WHERE instead, so the counted row set is the view's row set.
//
// The feed scope rides in the filter, not in a separate parameter: the
// handler ANDs FreeOnlyFragment (posted_ts <= the 15-day cutoff) onto the
// filter for free callers, exactly as Client.Search does for the list. The
// counter only ever reads the filter, so it counts the same rows the list
// shows — a free caller never gets live-inclusive totals. Facet counts are
// aggregates, so no per-job masking applies; the scope is the whole story.
//
// Four attributes are deliberately uncomputable from jobs and are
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
// Cost: one scan of the filtered set (~140k rows today) counts the total,
// every scalar distribution and every true-or-absent bucket together
// (GROUPING SETS, queryCombined). The numeric stats take a second scan
// (their regex guard would otherwise be evaluated once per grouping set per
// row), and each set-valued attribute (unnest / jsonb_array_elements_text)
// takes one more — a plain facets call is twelve scans, not thirty. A new
// index per facet would be thirty indexes slowing every ingest, so there
// are none: the filtered set is scanned either way. The handler caches plain
// counts for five minutes and collapses concurrent misses with singleflight,
// and the counter bounds itself to four concurrent facet queries so the list
// and search endpoints keep pool headroom.
package search

import (
	"context"
	"fmt"
	"sort"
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
	// domains is the one set-valued expression that reads JSON, not an array
	// column: jsonb_array_elements_text errors on a non-array value, and the
	// enrichment writer's LLM sometimes returns a scalar ("fintech") or an
	// object instead of an array (see enrich.sliceOrWrap). The CASE makes
	// the call total on its own — a row with no domains array contributes
	// zero rows — the same guard jobs_reports uses for enrichment.skills.
	// Without it one malformed row fails the whole endpoint.
	"enrichment.domains":         "jsonb_array_elements_text(CASE WHEN jsonb_typeof(enrichment->'domains') = 'array' THEN enrichment->'domains' ELSE '[]'::jsonb END)",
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
// jobs. They are omitted from every distribution rather than answered
// wrong; see the package comment.
var pgFacetsOmitted = []string{"role_type", "ai_archetype", "source_type", "reality.class"}

// pgFacetIsSetValued reports whether a facet value expression yields one row
// per element (array expansion) rather than one value per row.
func pgFacetIsSetValued(expr string) bool {
	return strings.HasPrefix(expr, "unnest(") || strings.HasPrefix(expr, "jsonb_array_elements_text(")
}

// pgCombinedScalarAttrs are the scalar-valued pgFacetValues attributes the
// combined GROUPING SETS query counts in one scan, in fixed sorted order —
// the GROUPING bitmask indexes into this list. Set-valued attributes keep
// their own query: expanding them in the same scan would multiply the other
// sets' rows. company_slug is excluded too: it has thousands of values and
// is counted only when named, so it keeps its own LIMITed query.
var pgCombinedScalarAttrs = func() []string {
	attrs := make([]string, 0, len(pgFacetValues))
	for attr, expr := range pgFacetValues {
		if attr == "company_slug" || pgFacetIsSetValued(expr) {
			continue
		}
		attrs = append(attrs, attr)
	}
	sort.Strings(attrs)
	return attrs
}()

// pgCombinedBoolAttrs returns the true-or-absent attributes the combined
// query counts with FILTER, in fixed order: pgFacetBoolTrue's keys sorted,
// then auto_apply_available last (its condition carries a parameter).
func pgCombinedBoolAttrs() []string {
	attrs := make([]string, 0, len(pgFacetBoolTrue)+1)
	for attr := range pgFacetBoolTrue {
		attrs = append(attrs, attr)
	}
	sort.Strings(attrs)
	return append(attrs, "auto_apply_available")
}

// pgCombinedCounts is the answer of the single GROUPING SETS scan: the total
// plus every scalar distribution and every true-or-absent count under the
// same WHERE. facetSearch keeps only the attributes the caller asked for;
// the numeric stats come from queryStats, not from here — their regex guard
// would be evaluated once per grouping set per row.
type pgCombinedCounts struct {
	total int64
	dists map[string]map[string]int64
}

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
	// closed_reason <> 'employer_deleted' is the jobs_read view's own
	// filter, stated here because the counter reads jobs directly (see the
	// package comment); the column is NOT NULL DEFAULT '', so the predicate
	// is exact.
	b.conds = append(b.conds, "closed_at IS NULL AND duplicate_of IS NULL AND NOT is_private AND closed_reason <> 'employer_deleted'")
	// Same India scope as FTS.Search.
	india := b.arg(indiaSources)
	b.conds = append(b.conds, "(countries @> ARRAY['in'] OR source = ANY("+india+"))")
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

// pgCombinedSQL builds the single-scan GROUPING SETS query: the total, one
// distribution per scalar attribute, and one FILTER count per true-or-absent
// attribute, all under where. It returns the SQL and its parameters (args
// plus the auto-apply provider list). Pure so tests can pin the shape
// without a database.
func pgCombinedSQL(where string, args []any, autoApply []string) (string, []any) {
	exprs := make([]string, len(pgCombinedScalarAttrs))
	for i, attr := range pgCombinedScalarAttrs {
		exprs[i] = pgFacetValues[attr]
	}
	boolAttrs := pgCombinedBoolAttrs()

	// The auto-apply list rides as the last parameter; the copy keeps the
	// caller's args untouched (facetSearch shares them across goroutines).
	qargs := make([]any, len(args), len(args)+1)
	copy(qargs, args)
	qargs = append(qargs, autoApply)

	var b strings.Builder
	b.WriteString("SELECT GROUPING(")
	b.WriteString(strings.Join(exprs, ", "))
	b.WriteString(")::bigint AS g")
	for i, expr := range exprs {
		b.WriteString(", " + expr + " AS v" + strconv.Itoa(i))
	}
	b.WriteString(", count(*) AS n")
	for i, attr := range boolAttrs {
		cond, ok := pgFacetBoolTrue[attr]
		if !ok {
			// auto_apply_available: the provider list is the last parameter.
			cond = "source = ANY($" + strconv.Itoa(len(qargs)) + ")"
		}
		b.WriteString(", count(*) FILTER (WHERE " + cond + ") AS b" + strconv.Itoa(i))
	}
	b.WriteString(" FROM jobs WHERE " + where + " GROUP BY GROUPING SETS ((), ")
	for i, expr := range exprs {
		if i > 0 {
			b.WriteString(", ")
		}
		b.WriteString("(" + expr + ")")
	}
	b.WriteString(")")
	return b.String(), qargs
}

// queryCombined runs the single GROUPING SETS scan and demuxes its rows:
// the all-grouped row is the total (its FILTER counts are the set's
// true-or-absent counts), and every other row belongs to the grouping set
// of its one non-NULL value column. A NULL value group has no non-NULL
// column and is skipped, exactly as the per-attribute queries'
// WHERE v IS NOT NULL. The demux never reads the GROUPING bit order: the
// total row is the all-ones mask under any assignment, and a grouped
// column is the only non-NULL one in its rows.
func (c *PGFacets) queryCombined(ctx context.Context, where string, args []any) (pgCombinedCounts, error) {
	if err := c.acquire(ctx); err != nil {
		return pgCombinedCounts{}, err
	}
	defer c.release()
	sql, qargs := pgCombinedSQL(where, args, c.autoApply)
	rows, err := c.pool.Query(ctx, sql, qargs...)
	if err != nil {
		return pgCombinedCounts{}, err
	}
	defer rows.Close()

	out := pgCombinedCounts{dists: map[string]map[string]int64{}}
	n := len(pgCombinedScalarAttrs)
	allOnes := int64((1 << n) - 1)
	boolAttrs := pgCombinedBoolAttrs()
	for rows.Next() {
		var g int64
		vals := make([]*string, n)
		var cnt int64
		bools := make([]int64, len(boolAttrs))
		scan := make([]any, 0, 2+n+len(bools))
		scan = append(scan, &g)
		for i := range vals {
			scan = append(scan, &vals[i])
		}
		scan = append(scan, &cnt)
		for i := range bools {
			scan = append(scan, &bools[i])
		}
		if err := rows.Scan(scan...); err != nil {
			return pgCombinedCounts{}, err
		}
		if g == allOnes {
			out.total = cnt
			for i, attr := range boolAttrs {
				if bools[i] > 0 {
					out.dists[attr] = map[string]int64{"true": bools[i]}
				} else {
					out.dists[attr] = map[string]int64{}
				}
			}
			continue
		}
		// Exactly one value column is non-NULL: the grouped attribute.
		// Any other shape is not a set this query asks for.
		idx := -1
		for i := range vals {
			if vals[i] != nil {
				if idx >= 0 {
					idx = -2
					break
				}
				idx = i
			}
		}
		if idx < 0 || vals[idx] == nil {
			continue
		}
		attr := pgCombinedScalarAttrs[idx]
		dist := out.dists[attr]
		if dist == nil {
			dist = map[string]int64{}
			out.dists[attr] = dist
		}
		dist[*vals[idx]] = cnt
	}
	return out, rows.Err()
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
		"SELECT v, count(*) AS n FROM (SELECT "+expr+" AS v FROM jobs WHERE "+where+") s "+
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
	if err := c.pool.QueryRow(ctx, "SELECT count(*) FROM jobs WHERE "+where+" AND "+cond, condArgs...).Scan(&n); err != nil {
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
	rows, err := c.pool.Query(ctx, "SELECT "+sel.String()+" FROM jobs WHERE "+where, args...)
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
//
// One GROUPING SETS scan counts the total, every scalar distribution and
// every true-or-absent bucket together; the numeric stats take one more
// scan, and each set-valued attribute (and company_slug) takes its own.
// A plain facets call is twelve scans, not thirty — the shape that kept
// the endpoint under the 30s timeout on the 1-OCPU Micro.
func (c *PGFacets) facetSearch(ctx context.Context, query string, filter any, facets []string) (rawFacets, error) {
	where, args, err := c.baseWhere(query, filter)
	if err != nil {
		return rawFacets{}, err
	}
	out := rawFacets{Distribution: map[string]map[string]int64{}, Stats: map[string]FacetStat{}}
	// The attributes this request wants, and which of them need their own
	// query: set-valued attributes and company_slug. Scalar and
	// true-or-absent attributes ride the combined scan; stats ride one
	// query; the rest are uncomputable and stay omitted.
	want := make(map[string]bool, len(facets))
	statAttrs := make([]string, 0, len(pgFacetStatAttrs))
	ownQuery := make([]string, 0, len(facets))
	for _, attr := range facets {
		want[attr] = true
		for _, statAttr := range pgFacetStatAttrs {
			if attr == statAttr {
				statAttrs = append(statAttrs, attr)
				break
			}
		}
		if attr == "company_slug" || pgFacetIsSetValued(pgFacetValues[attr]) {
			ownQuery = append(ownQuery, attr)
		}
	}
	g, gctx := errgroup.WithContext(ctx)
	var mu sync.Mutex
	g.Go(func() error {
		combined, err := c.queryCombined(gctx, where, args)
		if err != nil {
			return err
		}
		mu.Lock()
		out.Total = combined.total
		for attr, dist := range combined.dists {
			if want[attr] {
				out.Distribution[attr] = dist
			}
		}
		// A requested scalar attribute with no counted value keeps its key
		// with an empty distribution, as the per-attribute queries answer
		// it — a missing key would read as "could not count" instead of
		// "counted, nothing there". True-or-absent attributes are always
		// set by the combined scan, even at zero.
		for _, attr := range pgCombinedScalarAttrs {
			if want[attr] {
				if _, ok := out.Distribution[attr]; !ok {
					out.Distribution[attr] = map[string]int64{}
				}
			}
		}
		mu.Unlock()
		return nil
	})
	for _, attr := range ownQuery {
		attr := attr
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
		"SELECT count(DISTINCT v) FROM (SELECT "+expr+" AS v FROM jobs WHERE "+where+") s WHERE v IS NOT NULL",
		args...).Scan(&n); err != nil {
		return 0, queryErr(ctx, "search: pg facets", err)
	}
	return n, nil
}
