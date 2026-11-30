package handler

import (
	"context"
	"net/url"
	"time"

	"github.com/strelov1/freehire/internal/application/agentview"
	"github.com/strelov1/freehire/internal/identity/auth"
	"github.com/strelov1/freehire/internal/job/jobview"
	"github.com/strelov1/freehire/internal/job/outboundurl"
	"github.com/strelov1/freehire/internal/platform/db"
	"github.com/strelov1/freehire/internal/search/search"
)

// The two reads every agent surface (ChatGPT app, OJCP, the in-app assistant) makes the same
// way: run a catalogue search, load one posting. Each keeps its own projection and output shape.

// agentCallerIsPro reports whether the caller of an agent surface holds a paid CareerSpark
// tier. Agent surfaces are public and unauthenticated, so the caller is usually anonymous —
// never Pro. A signed-in caller (a cookie on the request) is checked like any other read; a
// plan-lookup failure reads as free, never as Pro.
func agentCallerIsPro(ctx context.Context, queries *db.Queries) bool {
	callerID, signedIn := auth.UserIDFromContext(ctx)
	return callerIsPro(ctx, queries, callerID, signedIn)
}

// runAgentSearch runs the query the public search runs and records the hits as served to an
// agent. The caller supplies the page and projects the result.
//
// There is no sort directive or match vector: a text query gets the index's relevance order,
// an empty one the freshest first (defaultSort).
//
// CareerSpark: when indiaOnly, the hits are masked for a caller without Pro, the same
// projection the public search applies (jobview.MaskLiveForFree) — the index serves the full
// wire shape, so the mask is the only thing between a free caller and a live posting's
// details. A caller that rehydrates descriptions after this call (the assistant's
// markdownJobs) must re-apply the mask once the full text is in.
func runAgentSearch(ctx context.Context, s searcher, values url.Values, limit, offset int, indiaOnly, isPro bool) (search.SearchResult, error) {
	params := search.SearchParams{
		Query:  values.Get("q"),
		Filter: search.FilterFromValues(values),
		Sort:   defaultSort(values.Get("q")),
		Limit:  limit,
		Offset: offset,
	}
	res, err := s.Search(ctx, params)
	if err != nil {
		return search.SearchResult{}, err
	}
	if indiaOnly && len(res.Hits) > 0 {
		views := make([]jobview.Job, len(res.Hits))
		for i := range res.Hits {
			views[i] = res.Hits[i].Job
		}
		jobview.MaskLiveForFree(views, isPro, time.Now())
		for i := range res.Hits {
			res.Hits[i].Job = views[i]
		}
	}
	agentview.Record(ctx, agentview.KindSearch, hitIDs(res.Hits))
	return res, nil
}

// loadAgentJob loads one posting through load (the surface's own visibility rule), projects it
// to the wire shape, attaches the liveness signals when attach is set, and records the read.
// The error is load's untouched: a missing row stays pgx.ErrNoRows.
//
// CareerSpark: when indiaOnly, a live posting is masked for a caller without Pro, the same
// projection the public search applies — the detail read must not hand back what the list
// withholds. A caller that overwrites the description or apply link after this call (the
// assistant's get_job tool) must re-apply the mask once the full text is in.
func loadAgentJob(ctx context.Context, load func(context.Context, string) (db.Job, error), attach func(context.Context, db.Job, *jobview.Job), slug string, indiaOnly, isPro bool) (db.Job, jobview.Job, error) {
	row, err := load(ctx, slug)
	if err != nil {
		return db.Job{}, jobview.Job{}, err
	}
	view, err := jobview.FromRow(row)
	if err != nil {
		return db.Job{}, jobview.Job{}, err
	}
	// Computed on read: the index's reality class is frozen at push time and ghost is never stored.
	if attach != nil {
		attach(ctx, row, &view)
	}
	if indiaOnly && !isPro && view.Live(time.Now()) {
		view.MaskProDetails()
	}
	agentview.Record(ctx, agentview.KindDetail, []int64{row.ID})
	return row, view, nil
}

// markdownJobs renders the hits as the assistant's tools hand them to a model: full
// descriptions from Postgres, as markdown.
func (h *searchHandlers) markdownJobs(ctx context.Context, hits []search.JobDocument) ([]jobview.Job, error) {
	if len(hits) > 0 {
		if err := h.hydrateDescriptions(ctx, hits); err != nil {
			return nil, err
		}
	}
	jobs := make([]jobview.Job, len(hits))
	for i, hit := range hits {
		hit.Description = formatDescription(hit.Description, "markdown")
		hit.ApplyURL = hit.ApplyURLFor(outboundurl.SrcAssistant)
		jobs[i] = hit.Job
	}
	return jobs, nil
}
