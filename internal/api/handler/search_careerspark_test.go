package handler

import (
	"testing"
	"time"

	"github.com/gofiber/fiber/v2"

	"github.com/strelov1/freehire/internal/ai/enrich"
	"github.com/strelov1/freehire/internal/job/jobview"
	"github.com/strelov1/freehire/internal/search/search"
)

// A logged-out /jobs/search response must carry no Pro details for live
// jobs — no title, company, salary, description or apply link — while the
// role, experience and age stay, and delayed jobs stay fully visible.
func TestSearchJobs_CareerSparkMasksLiveForAnonymous(t *testing.T) {
	now := time.Now().UTC()
	posted := func(d time.Duration) *string {
		s := now.Add(d).Format(time.RFC3339)
		return &s
	}
	min := 100000
	exp := 5
	hit := func(slug string, at *string) search.JobDocument {
		return search.JobDocument{ID: 1, Job: jobview.Job{
			PublicSlug:  slug,
			Source:      "greenhouse",
			Title:       "Senior Go Developer",
			Company:     "Acme",
			CompanySlug: "acme",
			Location:    "Bengaluru, India",
			Description: "Build our payments platform in Go.",
			ApplyURL:    "https://freehire.me/api/v1/go/" + slug + "?src=web",
			Skills:      []string{"go"},
			Enrichment: enrich.Enrichment{
				Summary: "Great role", SalaryMin: &min, SalaryCurrency: "EUR",
				Seniority: "senior", ExperienceYearsMin: &exp, Category: "backend",
			},
			Salary:   &jobview.Salary{Min: &min, Currency: "EUR"},
			PostedAt: at,
		}}
	}
	fake := &fakeSearcher{res: search.SearchResult{
		Hits: []search.JobDocument{
			hit("senior-go-developer-acme-live", posted(-time.Hour)),
			hit("senior-go-developer-acme-old", posted(-20*24*time.Hour)),
		},
		Total: 2,
	}}
	h := &searchHandlers{search: fake, indiaOnly: true}
	app := fiber.New(fiber.Config{ErrorHandler: RenderError})
	app.Get("/api/v1/jobs/search", newContract(contractHandlers{searchHandlers: h}))

	status, body := doGet(t, app, "/api/v1/jobs/search?q=golang")
	if status != fiber.StatusOK {
		t.Fatalf("status = %d, want 200", status)
	}
	data, _ := body["data"].([]any)
	if len(data) != 2 {
		t.Fatalf("data len = %d, want 2", len(data))
	}
	live, _ := data[0].(map[string]any)
	for key, want := range map[string]any{
		"title": "", "company": "", "company_slug": "", "description": "",
	} {
		if live[key] != want {
			t.Errorf("live job %s = %v, want %q", key, live[key], want)
		}
	}
	for _, key := range []string{"salary", "apply_url"} {
		if _, ok := live[key]; ok {
			t.Errorf("live job still carries %s: %v", key, live[key])
		}
	}
	if got := live["enrichment"].(map[string]any); got["summary"] != nil || got["salary_min"] != nil {
		t.Errorf("live job enrichment still carries Pro details: %v", got)
	}
	// The blurred card keeps role, experience and age.
	if live["public_slug"] == nil || live["posted_at"] == nil {
		t.Errorf("live job lost slug/age: %v", live)
	}
	if got := live["enrichment"].(map[string]any); got["category"] != "backend" || got["seniority"] != "senior" {
		t.Errorf("live job lost role/experience: %v", got)
	}

	// The delayed job stays fully visible to a free caller.
	old, _ := data[1].(map[string]any)
	if old["title"] != "Senior Go Developer" || old["company"] != "Acme" {
		t.Errorf("delayed job lost details: %v", old)
	}
	if _, ok := old["apply_url"]; !ok {
		t.Errorf("delayed job lost apply_url: %v", old)
	}
}

// The Pro tab asks for live rows even for a free caller (masked by the
// projection above); the Free tab — the default — keeps the 15-day delay.
func TestSearchJobs_CareerSparkFeedParam(t *testing.T) {
	fake := &fakeSearcher{res: search.SearchResult{}}
	h := &searchHandlers{search: fake, indiaOnly: true}
	app := fiber.New(fiber.Config{ErrorHandler: RenderError})
	app.Get("/api/v1/jobs/search", newContract(contractHandlers{searchHandlers: h}))

	if status, _ := doGet(t, app, "/api/v1/jobs/search?q=golang"); status != fiber.StatusOK {
		t.Fatalf("default feed: status = %d, want 200", status)
	}
	if !fake.got.FreeOnly {
		t.Errorf("default feed: FreeOnly = false, want true (delayed Free feed)")
	}
	if status, _ := doGet(t, app, "/api/v1/jobs/search?q=golang&feed=pro"); status != fiber.StatusOK {
		t.Fatalf("pro feed: status = %d, want 200", status)
	}
	if fake.got.FreeOnly {
		t.Errorf("pro feed: FreeOnly = true, want false (live Pro feed)")
	}
	if status, _ := doGet(t, app, "/api/v1/jobs/search?q=golang&feed=free"); status != fiber.StatusOK {
		t.Fatalf("free feed: status = %d, want 200", status)
	}
	if !fake.got.FreeOnly {
		t.Errorf("free feed: FreeOnly = false, want true (delayed Free feed)")
	}
}
