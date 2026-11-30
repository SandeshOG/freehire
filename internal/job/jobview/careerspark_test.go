package jobview_test

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/strelov1/freehire/internal/ai/enrich"
	"github.com/strelov1/freehire/internal/job/jobview"
	"github.com/strelov1/freehire/internal/platform/db"
)

// A logged-out list/search response must carry no Pro details for live jobs:
// no title, company, salary, description or apply link — while the role,
// experience and age stay, and delayed jobs stay fully visible.
func TestMaskLiveForFree(t *testing.T) {
	now := time.Now().UTC()
	ts := func(t time.Time) pgtype.Timestamptz {
		return pgtype.Timestamptz{Time: t, Valid: true}
	}
	row := func(posted time.Time) db.Job {
		return db.Job{
			ID: 1, Source: "greenhouse", ExternalID: "acme:1", URL: "http://x.test",
			Title: "Senior Go Developer", Company: "Acme", CompanySlug: "acme",
			PublicSlug: "senior-go-developer-acme-1", Location: "Bengaluru, India",
			Countries: []string{"IN"}, Skills: []string{"go"},
			Description:        "Build our payments platform in Go.",
			WorkMode:           "onsite",
			Seniority:          "senior",
			Category:           "backend",
			ExperienceYearsMin: pgtype.Int4{Int32: 5, Valid: true},
			Enrichment: json.RawMessage(
				`{"summary":"Great role","salary_min":100000,"salary_currency":"EUR",` +
					`"requirements":[{"text":"Go","priority":"required"}],` +
					`"company_type":"startup","company_size":"11-50"}`),
			PostedAt: ts(posted), CreatedAt: ts(posted),
		}
	}

	live, err := jobview.FromRow(row(now.Add(-time.Hour)))
	if err != nil {
		t.Fatalf("FromRow live: %v", err)
	}
	live.DetailFacts("https://acme.test", "acme.test")
	live.Enrichment.Requirements = []enrich.Requirement{{Text: "Go", Priority: "required"}}
	old, err := jobview.FromRow(row(now.Add(-20 * 24 * time.Hour)))
	if err != nil {
		t.Fatalf("FromRow old: %v", err)
	}
	old.DetailFacts("https://acme.test", "acme.test")

	if !live.Live(now) {
		t.Error("Live: job posted 1h ago is not live")
	}
	if old.Live(now) {
		t.Error("Live: job posted 20d ago is still live")
	}

	views := []jobview.Job{live, old}
	jobview.MaskLiveForFree(views, false, now)
	live, old = views[0], views[1]

	raw, err := json.Marshal(live)
	if err != nil {
		t.Fatalf("marshal live: %v", err)
	}
	for _, leaked := range []string{
		"Senior Go Developer", `"company":"Acme"`, `"company_slug":"acme"`,
		"payments platform", "100000", "EUR", "Great role", `"text":"Go"`, "startup",
		"apply_url", "http://x.test", "acme.test",
	} {
		if strings.Contains(string(raw), leaked) {
			t.Errorf("masked live job still contains %q: %s", leaked, raw)
		}
	}
	// The blurred card keeps role, experience and age.
	for _, kept := range []string{
		`"backend"`, `"senior"`, `"experience_years_min":5`, `"go"`, `"work_mode":"onsite"`,
	} {
		if !strings.Contains(string(raw), kept) {
			t.Errorf("masked live job lost %s: %s", kept, raw)
		}
	}
	if live.PostedAt == nil {
		t.Error("masked live job lost posted_at (age)")
	}

	// The delayed job stays fully visible to a free caller.
	rawOld, err := json.Marshal(old)
	if err != nil {
		t.Fatalf("marshal old: %v", err)
	}
	for _, want := range []string{"Senior Go Developer", "Acme", "100000", "apply_url"} {
		if !strings.Contains(string(rawOld), want) {
			t.Errorf("delayed job lost %q: %s", want, rawOld)
		}
	}

	// A Pro caller sees the live job in full.
	pro, err := jobview.FromRow(row(now.Add(-time.Hour)))
	if err != nil {
		t.Fatalf("FromRow pro: %v", err)
	}
	proViews := []jobview.Job{pro}
	jobview.MaskLiveForFree(proViews, true, now)
	pro = proViews[0]
	if pro.Title == "" || pro.Company == "" || pro.ApplyURL == "" {
		t.Errorf("Pro caller lost live job details: %+v", pro)
	}
}

// A posting with no usable timestamp masks rather than leaking.
func TestLive_NoTimestampIsLive(t *testing.T) {
	var j jobview.Job
	if !j.Live(time.Now()) {
		t.Error("undated job is not live")
	}
}

// The tracking board's card follows the same rule as the list: a live card loses its
// title, company and blurb for a free caller, while the role facets and age stay.
func TestCardLiveAndMask(t *testing.T) {
	now := time.Now().UTC()
	posted := now.Add(-time.Hour)
	old := now.Add(-20 * 24 * time.Hour)
	card := func(posted time.Time) jobview.Card {
		return jobview.NewCard(jobview.CardInput{
			PublicSlug: "go-dev-acme-1", Title: "Go Developer", Company: "Acme",
			Location: "Bengaluru, India", Seniority: "senior",
			Skills: []string{"go"}, Blurb: "Build our payments platform in Go.",
			PostedAt: &posted, CreatedAt: &posted,
		})
	}

	live := card(posted)
	if !live.Live(now) {
		t.Error("Live: card posted 1h ago is not live")
	}
	delayed := card(old)
	if delayed.Live(now) {
		t.Error("Live: card posted 20d ago is still live")
	}

	live.MaskProDetails()
	if live.Title != "" || live.Company != "" || live.Blurb != "" {
		t.Errorf("masked live card still identifies the offer: %+v", live)
	}
	if live.Seniority != "senior" || len(live.Skills) != 1 || live.PostedAt == nil {
		t.Errorf("masked live card lost its facets or age: %+v", live)
	}

	var undated jobview.Card
	if !undated.Live(now) {
		t.Error("undated card is not live")
	}
}
