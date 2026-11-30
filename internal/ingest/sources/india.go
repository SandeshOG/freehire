// CareerSpark: India-only provider allowlist.
//
// Freehire crawls ~437 sources worldwide. CareerSpark keeps only the Indian
// ones: the Indian job boards, plus the ATS platforms crawled India-filtered
// (their boards carry region IN — see cmd/ingest --region=IN and DEPLOY.md).
// Everything else is refused at the ingest entry points when
// CAREERSPARK_INDIA_ONLY=1, and the API only ever serves India jobs
// (see internal/api/handler: India predicate on list/detail/search).
package sources

import (
	"os"
	"strings"
)

// IndiaProviders is the complete set of providers CareerSpark crawls. The
// keys are the registry provider names (see All). 21 core providers: 11
// Indian job boards + 6 Indian ATS platforms (keka/darwinbox are
// per-company boards, counted with the boards) + 4 global ATS platforms
// crawled India-filtered.
var IndiaProviders = map[string]bool{
	// Indian job boards.
	"naukri":    true,
	"hirist":    true,
	"iimjobs":   true,
	"shine":     true,
	"instahyre": true,
	"keka":      true,
	"darwinbox": true,
	"foundit":   true,
	"cutshort":  true,
	"unstop":    true,
	"herkey":    true,
	// Indian ATS platforms, crawled India-filtered only (boards with region IN).
	"zohorecruit": true,
	"freshteam":   true,
	"greythr":     true,
	"pyjamahr":    true,
	// Global ATS platforms, crawled India-filtered only (boards with region IN).
	"greenhouse": true,
	"lever":      true,
	"workday":    true,
	"ashby":      true,
}

// ATSProviders are the India allowlist entries that are multi-region ATS
// platforms: a crawl of one of these without a region filter would pull in
// worldwide postings, so the ingest entry points require --region=IN for them.
var ATSProviders = map[string]bool{
	"greenhouse":  true,
	"lever":       true,
	"workday":     true,
	"ashby":       true,
	"zohorecruit": true,
	"freshteam":   true,
	"greythr":     true,
	"pyjamahr":    true,
}

// IsIndiaProvider reports whether a registry provider name is in the
// CareerSpark India allowlist.
func IsIndiaProvider(name string) bool {
	return IndiaProviders[strings.ToLower(strings.TrimSpace(name))]
}

// IsIndiaATSProvider reports whether a provider is an ATS platform that must
// be crawled with an India region filter.
func IsIndiaATSProvider(name string) bool {
	return ATSProviders[strings.ToLower(strings.TrimSpace(name))]
}

// IndiaOnlyEnabled reports whether the India-only restriction is switched on
// (CAREERSPARK_INDIA_ONLY=1/true). Upstream default is off; the CareerSpark
// deployment sets it.
func IndiaOnlyEnabled() bool {
	v := strings.TrimSpace(os.Getenv("CAREERSPARK_INDIA_ONLY"))
	return v == "1" || strings.EqualFold(v, "true")
}

// IndiaOnlyEnabledFrom reads the flag from a getenv function, for tests and
// callers that do not read the process environment.
func IndiaOnlyEnabledFrom(getenv func(string) string) bool {
	v := strings.TrimSpace(getenv("CAREERSPARK_INDIA_ONLY"))
	return v == "1" || strings.EqualFold(v, "true")
}

// IndiaProviderNames returns the allowlist as a sorted slice, for logs and
// for the scheduler's skip message.
func IndiaProviderNames() []string {
	names := make([]string, 0, len(IndiaProviders))
	for name := range IndiaProviders {
		names = append(names, name)
	}
	// Deterministic order for logs.
	for i := 0; i < len(names); i++ {
		for j := i + 1; j < len(names); j++ {
			if names[j] < names[i] {
				names[i], names[j] = names[j], names[i]
			}
		}
	}
	return names
}
