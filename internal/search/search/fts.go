// Package search — Postgres full-text search.
//
// FTS is the search backend for deployments without Meilisearch (CareerSpark).
// It implements the same Search method the Meilisearch client offers, so the
// HTTP handlers keep one searcher interface: the server wires FTS when
// MEILI_MASTER_KEY is empty (see cmd/server).
//
// Translation rules:
//   - The keyword query becomes plainto_tsquery (phraseto_tsquery for a phrase
//     query) over title + company + description, ranked by ts_rank.
//   - The [][]string filter groups FilterFromValues builds are translated
//     fragment by fragment: groups AND, fragments inside a group OR. Only the
//     attributes in ftsAttr are honoured; anything else is recorded in
//     Unsupported and skipped (see UnsupportedAttrs), so a caller that needs
//     an exact answer must not rely on it. The facets the jobs UI offers
//     (countries, regions, cities, work_mode, seniority, category, skills,
//     employment_type, salary and date bounds) are all honoured.
//   - Every value is a query parameter; only attribute names come from the
//     fixed ftsAttr map, so a caller-supplied value can never inject SQL.
//   - CareerSpark is India-only: every query is additionally narrowed to
//     India jobs (countries contains IN, or a source in the India allowlist).
package search

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/strelov1/freehire/internal/job/jobview"
	"github.com/strelov1/freehire/internal/platform/db"
)

// FTS answers SearchParams from Postgres instead of Meilisearch.
type FTS struct {
	pool *pgxpool.Pool
}

// NewFTS builds an FTS searcher over a pool. The pool is the server's own
// (the same one *db.Queries wraps), so no second connection pool is opened.
func NewFTS(pool *pgxpool.Pool) *FTS { return &FTS{pool: pool} }

// UnsupportedAttrs lists the filter attributes the FTS translator skips. A
// query that only uses honoured attributes answers exactly; one that uses
// these answers wider than asked. Kept visible so the gap is a decision, not
// a silent widening.
var UnsupportedAttrs = []string{
	"requires_clearance", "clearance_levels", "via_recruiter",
	"ai_interview", "auto_apply_available", "ai_archetype", "role_type",
	"reality", "apply_questions",
}

// ftsAttr maps a Meilisearch filter attribute to its Postgres predicate
// template. The template carries one %s for the parameter placeholder
// ($1, $2, ...), which the builder numbers. Array attributes match by
// containment; enrichment attributes read one JSON key.
var ftsAttr = map[string]string{
	"source":       `source = %s`,
	"company_slug": `company_slug = %s`,
	"work_mode":    `work_mode = %s`,
	"countries":    `countries @> ARRAY[%s]`,
	"regions":      `regions @> ARRAY[%s]`,
	"cities":       `cities @> ARRAY[%s]`,
	"metros":       `metros @> ARRAY[%s]`,
	"skills":       `skills @> ARRAY[%s]`,
	"collections":  `collections @> ARRAY[%s]`,
	// enrichment.* are JSON keys on jobs.enrichment.
	"enrichment.seniority":        `enrichment->>'seniority' = %s`,
	"enrichment.category":         `enrichment->>'category' = %s`,
	"enrichment.employment_type":  `enrichment->>'employment_type' = %s`,
	"enrichment.education_level":  `enrichment->>'education_level' = %s`,
	"enrichment.company_type":     `enrichment->>'company_type' = %s`,
	"enrichment.company_size":     `enrichment->>'company_size' = %s`,
	"enrichment.salary_currency":  `enrichment->>'salary_currency' = %s`,
	"enrichment.salary_period":    `enrichment->>'salary_period' = %s`,
	"enrichment.relocation":       `enrichment->>'relocation' = %s`,
	"enrichment.english_level":    `enrichment->>'english_level' = %s`,
	"enrichment.posting_language": `enrichment->>'posting_language' = %s`,
	"enrichment.domains":          `enrichment->'domains' @> to_jsonb(ARRAY[%s])`,
	"enrichment.clearance_levels": `enrichment->'clearance_levels' @> to_jsonb(ARRAY[%s])`,
	"enrichment.equity":           `enrichment->>'equity' = %s`,
	"id":                          `id = %s`,
}

// ftsBoolAttr maps boolean Meilisearch attributes to Postgres predicates.
var ftsBoolAttr = map[string]string{
	"enrichment.visa_sponsorship": `(enrichment->>'visa_sponsorship')::boolean = %s`,
	"is_tech":                     `is_tech = %s`,
}

// ftsNumAttr maps numeric Meilisearch attributes to Postgres predicates.
// posted_ts/created_ts are unix seconds; the rest are enrichment numbers.
var ftsNumAttr = map[string]string{
	"enrichment.salary_min":           `(enrichment->>'salary_min')::numeric >= %s`,
	"enrichment.salary_max":           `(enrichment->>'salary_max')::numeric <= %s`,
	"enrichment.experience_years_min": `(enrichment->>'experience_years_min')::numeric %s %s`,
}

// ftsBuilder accumulates one query's WHERE clause and its parameters.
type ftsBuilder struct {
	conds []string
	args  []any
}

func (b *ftsBuilder) arg(v any) string {
	b.args = append(b.args, v)
	return "$" + strconv.Itoa(len(b.args))
}

// and appends one AND group: its fragments are ORed.
func (b *ftsBuilder) and(fragments []string) {
	translated := make([]string, 0, len(fragments))
	for _, frag := range fragments {
		if sql, ok := translateFragment(b, frag); ok {
			translated = append(translated, sql)
		}
	}
	if len(translated) == 0 {
		return
	}
	if len(translated) == 1 {
		b.conds = append(b.conds, translated[0])
		return
	}
	b.conds = append(b.conds, "("+strings.Join(translated, " OR ")+")")
}

// translateFragment turns one Meilisearch filter fragment into Postgres SQL.
// It reports false for fragments this backend cannot honour (see
// UnsupportedAttrs); the caller skips those rather than failing the search.
func translateFragment(b *ftsBuilder, frag string) (string, bool) {
	frag = strings.TrimSpace(frag)
	if frag == "" {
		return "", false
	}
	// NOT <fragment>: negate the inner fragment.
	if strings.HasPrefix(frag, "NOT ") {
		if inner, ok := translateFragment(b, strings.TrimSpace(frag[4:])); ok {
			return "NOT (" + inner + ")", true
		}
		return "", false
	}
	// attr IS EMPTY / IS NOT EMPTY (regions "none" sentinel).
	if strings.HasSuffix(frag, " IS EMPTY") {
		return isEmptySQL(strings.TrimSpace(strings.TrimSuffix(frag, " IS EMPTY")))
	}
	if strings.HasSuffix(frag, " IS NOT EMPTY") {
		if sql, ok := isEmptySQL(strings.TrimSpace(strings.TrimSuffix(frag, " IS NOT EMPTY"))); ok {
			return "NOT (" + sql + ")", true
		}
		return "", false
	}
	// attr NOT EXISTS / EXISTS (enrichment key absent/present).
	if strings.HasSuffix(frag, " NOT EXISTS") {
		attr := strings.TrimSpace(strings.TrimSuffix(frag, " NOT EXISTS"))
		if key, ok := enrichmentKey(attr); ok {
			return "NOT (enrichment ? " + b.arg(key) + ")", true
		}
		return "", false
	}
	if strings.HasSuffix(frag, " EXISTS") {
		attr := strings.TrimSpace(strings.TrimSuffix(frag, " EXISTS"))
		if key, ok := enrichmentKey(attr); ok {
			return "(enrichment ? " + b.arg(key) + ")", true
		}
		return "", false
	}
	// attr IN [...] / NOT IN [...] (string or numeric lists).
	if idx := strings.Index(frag, " NOT IN ["); idx > 0 {
		attr := strings.TrimSpace(frag[:idx])
		vals, ok := parseQuotedList(frag[idx+len(" NOT IN ["):])
		if !ok {
			return "", false
		}
		return notInSQL(b, attr, vals)
	}
	if idx := strings.Index(frag, " IN ["); idx > 0 {
		attr := strings.TrimSpace(frag[:idx])
		vals, ok := parseQuotedList(frag[idx+len(" IN ["):])
		if !ok {
			return "", false
		}
		return inSQL(b, attr, vals)
	}
	// attr >= n / <= n (numeric bounds).
	for _, op := range []string{" >= ", " <= "} {
		if idx := strings.Index(frag, op); idx > 0 {
			attr := strings.TrimSpace(frag[:idx])
			num, err := strconv.ParseInt(strings.TrimSpace(frag[idx+len(op):]), 10, 64)
			if err != nil {
				return "", false
			}
			return numSQL(b, attr, op, num)
		}
	}
	// attr != "v" (exclude).
	if idx := strings.Index(frag, ` != `); idx > 0 {
		attr := strings.TrimSpace(frag[:idx])
		val, ok := unquote(strings.TrimSpace(frag[idx+len(` != `):]))
		if !ok {
			return "", false
		}
		if sql, ok := eqSQL(b, attr, val); ok {
			return "NOT (" + sql + ")", true
		}
		return "", false
	}
	// attr = "v" (equality) or attr = true/false (boolean).
	if idx := strings.Index(frag, " = "); idx > 0 {
		attr := strings.TrimSpace(frag[:idx])
		raw := strings.TrimSpace(frag[idx+3:])
		if raw == "true" || raw == "false" {
			if tmpl, ok := ftsBoolAttr[attr]; ok {
				return fmt.Sprintf(tmpl, b.arg(raw == "true")), true
			}
			return "", false
		}
		val, ok := unquote(raw)
		if !ok {
			return "", false
		}
		return eqSQL(b, attr, val)
	}
	return "", false
}

// isEmptySQL renders `attr IS EMPTY` for an array attribute.
func isEmptySQL(attr string) (string, bool) {
	switch attr {
	case "countries", "regions", "cities", "metros", "skills", "collections":
		return attr + " = '{}'", true
	}
	return "", false
}

// enrichmentKey returns the JSON key for an enrichment.* attribute.
func enrichmentKey(attr string) (string, bool) {
	key, ok := strings.CutPrefix(attr, "enrichment.")
	return key, ok && key != ""
}

// eqSQL renders one equality fragment against the attribute map. The id
// attribute is numeric: its value is parsed to int64 so the parameter binds
// as a bigint rather than text.
func eqSQL(b *ftsBuilder, attr, val string) (string, bool) {
	tmpl, ok := ftsAttr[attr]
	if !ok {
		return "", false
	}
	if attr == "id" {
		n, err := strconv.ParseInt(val, 10, 64)
		if err != nil {
			return "", false
		}
		return fmt.Sprintf(tmpl, b.arg(n)), true
	}
	return fmt.Sprintf(tmpl, b.arg(val)), true
}

// inSQL renders `attr IN [...]` as an OR of equalities.
func inSQL(b *ftsBuilder, attr string, vals []string) (string, bool) {
	parts := make([]string, 0, len(vals))
	for _, v := range vals {
		if sql, ok := eqSQL(b, attr, v); ok {
			parts = append(parts, sql)
		}
	}
	if len(parts) == 0 {
		return "", false
	}
	if len(parts) == 1 {
		return parts[0], true
	}
	return "(" + strings.Join(parts, " OR ") + ")", true
}

// notInSQL renders `attr NOT IN [...]` as an AND of negated equalities.
func notInSQL(b *ftsBuilder, attr string, vals []string) (string, bool) {
	parts := make([]string, 0, len(vals))
	for _, v := range vals {
		if sql, ok := eqSQL(b, attr, v); ok {
			parts = append(parts, "NOT ("+sql+")")
		}
	}
	if len(parts) == 0 {
		return "", false
	}
	if len(parts) == 1 {
		return parts[0], true
	}
	return "(" + strings.Join(parts, " AND ") + ")", true
}

// numSQL renders a numeric bound. posted_ts/created_ts are unix seconds;
// salary/experience bounds are enrichment numbers; >= and <= are honoured,
// and the experience bound's direction is the fragment's own. The posted_ts
// <= bound reads the EFFECTIVE posting date (COALESCE, see below); >= keeps
// the posted_at bound the live search uses.
func numSQL(b *ftsBuilder, attr, op string, num int64) (string, bool) {
	// Timestamps are unix seconds: both >= and <= narrow, via to_timestamp.
	switch attr {
	case "posted_ts":
		if strings.TrimSpace(op) == "<=" {
			// posted_ts is the EFFECTIVE posting date: a posting counts from
			// its original posting date when known, else from when it was
			// first seen (jobview.EffectivePostedAt) — the same COALESCE the
			// SQL list and the FTS search use for the free-feed window. No
			// user filter produces posted_ts <= today (the free-feed fragment
			// is the only producer), so this direction serves only that scope.
			return fmt.Sprintf("COALESCE(posted_at, created_at) <= to_timestamp(%s)", b.arg(num)), true
		}
		return fmt.Sprintf("posted_at %s to_timestamp(%s)", strings.TrimSpace(op), b.arg(num)), true
	case "created_ts":
		return fmt.Sprintf("created_at %s to_timestamp(%s)", strings.TrimSpace(op), b.arg(num)), true
	}
	tmpl, ok := ftsNumAttr[attr]
	if !ok {
		return "", false
	}
	if strings.Contains(tmpl, "%s %s") {
		return fmt.Sprintf(tmpl, strings.TrimSpace(op), b.arg(num)), true
	}
	return fmt.Sprintf(tmpl, b.arg(num)), true
}

// parseQuotedList parses `["a", "b"]` (or [1, 2]) into values, honouring
// backslash escapes the way the filter builder quotes them.
func parseQuotedList(s string) ([]string, bool) {
	s = strings.TrimSpace(s)
	if !strings.HasSuffix(s, "]") {
		return nil, false
	}
	s = s[:len(s)-1]
	var out []string
	for _, part := range strings.Split(s, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		if strings.HasPrefix(part, `"`) {
			v, ok := unquote(part)
			if !ok {
				return nil, false
			}
			out = append(out, v)
			continue
		}
		out = append(out, part)
	}
	return out, true
}

// unquote parses a double-quoted, backslash-escaped value.
func unquote(s string) (string, bool) {
	if len(s) < 2 || s[0] != '"' || s[len(s)-1] != '"' {
		return "", false
	}
	var b strings.Builder
	for i := 1; i < len(s)-1; i++ {
		if s[i] == '\\' && i+1 < len(s)-1 {
			i++
		}
		b.WriteByte(s[i])
	}
	return b.String(), true
}

// indiaSources is the provider allowlist the FTS India predicate uses. It
// mirrors sources.IndiaProviders without importing ingest from search
// (layering: search may not import ingest).
var indiaSources = []string{
	"naukri", "hirist", "iimjobs", "shine", "instahyre", "keka", "darwinbox",
	"foundit", "cutshort", "unstop", "herkey", "zohorecruit", "freshteam", "greythr",
	"pyjamahr", "greenhouse", "lever", "workday", "ashby",
}

// Search runs a keyword + filter query against Postgres and returns hits in
// the same shape as the Meilisearch client: JobDocuments built from the
// jobs_read rows, newest first when there is no keyword, ranked by ts_rank
// when there is one. Vector ranking is not supported: a vector request falls
// back to keyword ranking, which the match sort's caller already treats as a
// degraded answer.
func (f *FTS) Search(ctx context.Context, p SearchParams) (SearchResult, error) {
	b := &ftsBuilder{}
	// Open, live, non-duplicate, non-private postings only — the same window
	// ListJobs serves (see internal/platform/db/queries/jobs.sql).
	b.conds = append(b.conds, "closed_at IS NULL AND duplicate_of IS NULL AND NOT is_private")
	// India-only: a posting counts when it names India, or its source is one
	// of the India providers.
	india := b.arg(indiaSources)
	b.conds = append(b.conds, "(countries @> ARRAY['in'] OR source = ANY("+india+"))")
	if p.FreeOnly {
		// CareerSpark free tier: postings posted at least FreeOnlyDays ago.
		// COALESCE follows the catalogue's posting-time rule (see
		// jobs_open_enrich_freshness_idx): a posting with no posted_at counts
		// from when ingest first wrote it.
		b.conds = append(b.conds, "COALESCE(posted_at, created_at) <= now() - make_interval(days => "+b.arg(FreeOnlyDays)+")")
	}

	query := strings.TrimSpace(p.Query)
	rankExpr := ""
	if query != "" {
		tsquery := "plainto_tsquery('english', " + b.arg(query) + ")"
		if p.PhraseQuery {
			tsquery = "phraseto_tsquery('english', " + b.arg(query) + ")"
		}
		b.conds = append(b.conds, "to_tsvector('english', title || ' ' || company || ' ' || coalesce(description, '')) @@ "+tsquery)
		rankExpr = "ts_rank(to_tsvector('english', title || ' ' || company || ' ' || coalesce(description, '')), " + tsquery + ")"
	}

	// Filter groups: [][]string (FilterFromValues), []string (one group) or a
	// single fragment string. Anything else is ignored rather than guessed.
	switch flt := p.Filter.(type) {
	case nil:
	case [][]string:
		for _, group := range flt {
			b.and(group)
		}
	case []string:
		b.and(flt)
	case string:
		b.and([]string{flt})
	}

	where := strings.Join(b.conds, " AND ")
	limit, offset := p.Limit, p.Offset
	if limit <= 0 {
		limit = 20
	}
	if limit > 100 {
		limit = 100
	}
	if offset < 0 {
		offset = 0
	}
	limitArg, offsetArg := b.arg(int32(limit)), b.arg(int32(offset))

	order := "created_at DESC, id DESC"
	if rankExpr != "" {
		order = rankExpr + " DESC, created_at DESC, id DESC"
	}
	if sort := ftsSort(p.Sort); sort != "" {
		order = sort
	}

	rows, err := f.pool.Query(ctx,
		"SELECT * FROM jobs_read WHERE "+where+" ORDER BY "+order+" LIMIT "+limitArg+" OFFSET "+offsetArg, b.args...)
	if err != nil {
		return SearchResult{}, fmt.Errorf("search: fts query: %w", err)
	}
	defer rows.Close()
	jobs, err := pgx.CollectRows(rows, pgx.RowToStructByNameLax[db.Job])
	if err != nil {
		return SearchResult{}, fmt.Errorf("search: fts decode: %w", err)
	}

	var total int64
	if err := f.pool.QueryRow(ctx,
		"SELECT count(*) FROM jobs_read WHERE "+where, b.args[:len(b.args)-2]...).Scan(&total); err != nil {
		return SearchResult{}, fmt.Errorf("search: fts count: %w", err)
	}

	views, err := jobview.FromRows(jobs)
	if err != nil {
		return SearchResult{}, fmt.Errorf("search: fts view: %w", err)
	}
	docs := make([]JobDocument, len(jobs))
	for i, job := range jobs {
		docs[i] = JobDocument{
			Job:       views[i],
			ID:        job.ID,
			PostedTS:  tsUnix(job.PostedAt),
			CreatedTS: tsUnix(job.CreatedAt),
		}
	}
	return SearchResult{Hits: docs, Total: total}, nil
}

// ftsSort maps the caller's sort to Postgres ORDER BY. Only the date sorts
// are honoured; anything else keeps the default (rank, then newest).
func ftsSort(sort []string) string {
	for _, s := range sort {
		switch strings.ToLower(strings.TrimSpace(s)) {
		case "posted_ts:desc", "posted_at:desc":
			return "posted_at DESC NULLS LAST, id DESC"
		case "posted_ts:asc", "posted_at:asc":
			return "posted_at ASC NULLS LAST, id ASC"
		case "created_ts:desc", "created_at:desc":
			return "created_at DESC, id DESC"
		case "created_ts:asc", "created_at:asc":
			return "created_at ASC, id ASC"
		}
	}
	return ""
}

func tsUnix(t pgtype.Timestamptz) int64 {
	if !t.Valid {
		return 0
	}
	return t.Time.Unix()
}
