package handler

import (
	"github.com/strelov1/freehire/internal/api/atsapply"
	"github.com/strelov1/freehire/internal/platform/db"
	"github.com/strelov1/freehire/internal/search/search"
)

// searchBackends is cfg.Search under each port it serves. Every field stays a nil interface
// when search is unconfigured: a nil *search.Client in an interface is non-nil and defeats
// the handlers' nil checks.
type searchBackends struct {
	jobs      searcher
	facets    facetCounter
	companies companySearcher
	// Both sitemaps page an index, so they are wired here.
	sitemapJobs, sitemapCompanies sitemapLister
	sitemapFreshJobs              freshSitemapLister
}

func newSearchBackends(cfg Config) searchBackends {
	// CareerSpark: no Meilisearch. When the FTS searcher is configured it
	// serves the jobs search, and facets are counted in Postgres (PGFacets)
	// over the same window, so /jobs/facets answers instead of 503ing.
	// Company search and sitemaps stay nil: they page an index this deploy
	// has none of, so their endpoints answer as if search were off.
	if cfg.SearchFTS != nil {
		var facets facetCounter
		if cfg.Pool != nil {
			// Guarded like every other field here: a nil *search.PGFacets
			// in the interface would be non-nil and defeat the handlers'
			// nil checks.
			facets = search.NewPGFacets(cfg.Pool)
		}
		return searchBackends{jobs: cfg.SearchFTS, facets: facets}
	}
	if cfg.Search == nil {
		return searchBackends{}
	}
	return searchBackends{
		jobs:             cfg.Search,
		facets:           cfg.Search,
		companies:        cfg.Search,
		sitemapJobs:      cfg.Search,
		sitemapCompanies: companySitemapIndex{c: cfg.Search},
		sitemapFreshJobs: cfg.Search,
	}
}

// newAgentSurfaces wires the two agent-facing read surfaces over the same search backend
// and store, so an agent's question and a browser's reach the same catalogue: OJCP renders
// a foreign schema for agents that branch on error codes, and the ChatGPT app's MCP server
// renders ours for a model reading prose.
//
// CareerSpark: both surfaces also get the fork flag and the queries the plan lookup needs,
// so a live posting is masked for a caller without Pro exactly as the public search masks
// it — an unauthenticated agent must not read what a free browser cannot.
func newAgentSurfaces(cfg Config, queries *db.Queries, sb searchBackends) (*ojcpHandlers, *mcpappHandlers) {
	ojcpH := newOJCPHandlers(sb.jobs, queries, cfg.FrontendOrigin, atsapply.SubmittableProviders())
	ojcpH.signer = cfg.OJCPSigner
	ojcpH.agentViews = cfg.AgentViews
	ojcpH.indiaOnly = cfg.IndiaOnly
	ojcpH.queries = queries
	mcpappH := newMCPAppHandlers(
		sb.jobs,
		sb.companies,
		queries,
		cfg.FrontendOrigin,
	)
	mcpappH.facets = sb.facets
	mcpappH.cache = cfg.Cache
	mcpappH.agentViews = cfg.AgentViews
	mcpappH.indiaOnly = cfg.IndiaOnly
	mcpappH.queries = queries
	return ojcpH, mcpappH
}

// newSuggestHandlers wires the completion dictionary. Left nil when search is unconfigured: a
// nil *suggest.Service in the interface would pass the handler's "not configured" check and
// then dereference nil.
func newSuggestHandlers(cfg Config) *suggestHandlers {
	h := &suggestHandlers{}
	if cfg.Suggest != nil {
		h.suggest = cfg.Suggest
	}
	return h
}
