package jobview

import "time"

// CareerSpark's free tier sees a posting's full details only once it is no
// longer live: Free shows jobs delayed 15 days, Pro sees them as they land.
// The list and search endpoints mask live postings for free and anonymous
// callers (see MaskLiveForFree); the detail endpoint refuses them outright
// (the handlers' careersparkGate), so the surfaces cannot drift apart.
// FreeDelay is the same 15-day rule as search.FreeOnlyDays; keep the two in
// sync — one is the search filter, the other the projection that hides what
// any filter lets through.
const FreeDelay = 15 * 24 * time.Hour

// Live reports whether the posting is still inside its Pro-only window:
// posted within FreeDelay of now. A posting with no usable timestamp is
// live — fail closed rather than serve full details for an undated row.
func (j *Job) Live(now time.Time) bool {
	posted := j.PostedAt
	if posted == nil {
		posted = j.CreatedAt
	}
	if posted == nil {
		return true
	}
	t, err := time.Parse(time.RFC3339, *posted)
	if err != nil {
		return true
	}
	return now.Sub(t) < FreeDelay
}

// MaskProDetails blanks everything that identifies the employer or the
// offer — title, company, description, pay, and the apply link — leaving
// the role, experience and age a blurred card shows: category, seniority,
// experience, skills, location, work mode, and the posting timestamps.
// It also clears the enrichment mirrors of those fields (the summary and
// requirements are prose off the description; the salary and company
// descriptors name the offer and the employer), so no Pro detail survives
// in a nested field.
func (j *Job) MaskProDetails() {
	j.Title, j.Company, j.CompanySlug, j.Description = "", "", "", ""
	j.URL, j.SourceURL, j.ApplyURL, j.ExternalID = "", "", "", ""
	j.Salary = nil
	j.CompanyWebsite, j.CompanyLogo = "", ""
	e := &j.Enrichment
	e.Summary = ""
	e.Requirements = nil
	e.SalaryMin, e.SalaryMax = nil, nil
	e.SalaryCurrency, e.SalaryPeriod = "", ""
	e.CompanyType, e.CompanySize = "", ""
}

// MaskLiveForFree masks the live postings in views for a caller without Pro.
// A Pro caller sees everything; a free or anonymous caller sees full details
// only for postings past their live window. Callers gate on indiaOnly before
// calling: upstream has no Pro tier, so there is nothing to mask there.
func MaskLiveForFree(views []Job, isPro bool, now time.Time) {
	if isPro {
		return
	}
	for i := range views {
		if views[i].Live(now) {
			views[i].MaskProDetails()
		}
	}
}
