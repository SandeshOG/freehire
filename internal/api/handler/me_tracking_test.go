package handler

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gofiber/fiber/v2"

	"github.com/strelov1/freehire/internal/application/jobtracking"
	"github.com/strelov1/freehire/internal/identity/auth"
	"github.com/strelov1/freehire/internal/job/jobview"
)

// meJobsApp mounts the my-jobs listing behind RequireAuth on a handler with no
// DB. The cases below (auth gate, filter validation) reject before any query
// runs, so the nil queries is never dereferenced; the DB-backed listing contract
// is covered by the integration test.
func meJobsApp(t *testing.T) (*fiber.App, string) {
	t.Helper()
	iss := auth.NewIssuer("test-secret", time.Hour)
	token, err := iss.Issue(1, testTokenVersion)
	if err != nil {
		t.Fatalf("issue token: %v", err)
	}
	h := &trackingHandlers{}
	app := fiber.New(fiber.Config{ErrorHandler: RenderError})
	app.Get("/api/v1/me/tracking", auth.RequireAuth(iss, testVersions), newContract(contractHandlers{trackingHandlers: h}))
	return app, token
}

func getMeTracking(t *testing.T, app *fiber.App, path, token string) int {
	t.Helper()
	req := httptest.NewRequestWithContext(context.Background(), fiber.MethodGet, path, nil)
	if token != "" {
		req.AddCookie(&http.Cookie{Name: auth.CookieName, Value: token})
	}
	resp, err := app.Test(req)
	if err != nil {
		t.Fatalf("Test: %v", err)
	}
	resp.Body.Close()
	return resp.StatusCode
}

func TestListMyJobs_RequiresAuth(t *testing.T) {
	app, _ := meJobsApp(t)
	if got := getMeTracking(t, app, "/api/v1/me/tracking", ""); got != fiber.StatusUnauthorized {
		t.Errorf("status = %d, want 401", got)
	}
}

func TestListMyJobs_UnknownFilter(t *testing.T) {
	app, token := meJobsApp(t)
	if got := getMeTracking(t, app, "/api/v1/me/tracking?filter=bogus", token); got != fiber.StatusBadRequest {
		t.Errorf("status = %d, want 400", got)
	}
}

// CareerSpark: a free caller's board shows the same masked card as the feed — a saved live
// posting loses its title, company and blurb (and the CompanySlug/RoleTitle mirrors beside
// the card), while a delayed posting and a Pro caller's board stay fully visible.
func TestMaskTrackedForFree(t *testing.T) {
	now := time.Now().UTC()
	liveAt := now.Add(-time.Hour).Format(time.RFC3339)
	oldAt := now.Add(-20 * 24 * time.Hour).Format(time.RFC3339)
	board := func() []jobtracking.TrackedJob {
		return []jobtracking.TrackedJob{
			{CompanySlug: "acme", RoleTitle: "Live Role", Job: &jobview.Card{
				PublicSlug: "live-role", Title: "Live Role", Company: "Acme",
				Blurb: "Build our payments platform.", PostedAt: &liveAt,
			}},
			{CompanySlug: "acme", RoleTitle: "Old Role", Job: &jobview.Card{
				PublicSlug: "old-role", Title: "Old Role", Company: "Acme",
				Blurb: "Build our payments platform.", PostedAt: &oldAt,
			}},
			{CompanySlug: "acme", RoleTitle: "Gone Role", Job: nil},
		}
	}

	items := board()
	maskTrackedForFree(items, false, now)
	if live := items[0]; live.Job.Title != "" || live.Job.Company != "" || live.Job.Blurb != "" {
		t.Errorf("live card not masked: %+v", live.Job)
	}
	if live := items[0]; live.CompanySlug != "" || live.RoleTitle != "" {
		t.Errorf("live card's mirrors still identify the offer: slug=%q title=%q", live.CompanySlug, live.RoleTitle)
	}
	if old := items[1]; old.Job.Title != "Old Role" || old.CompanySlug != "acme" || old.RoleTitle != "Old Role" {
		t.Errorf("delayed card changed for a free caller: %+v", old)
	}
	if gone := items[2]; gone.CompanySlug != "acme" || gone.RoleTitle != "Gone Role" {
		t.Errorf("cardless row changed: %+v", gone)
	}

	pro := board()
	maskTrackedForFree(pro, true, now)
	if live := pro[0]; live.Job.Title != "Live Role" || live.CompanySlug != "acme" || live.RoleTitle != "Live Role" {
		t.Errorf("live card masked for a Pro caller: %+v", live)
	}
}

// An unconfigured search dependency (h.search == nil) must leave every card's ghost
// signal untouched rather than panicking — the same "unconfigured deployment" degrade
// every other optional dependency in this package already follows. Needs no database:
// the nil check is the first thing attachGhostToTrackedCards does.
func TestAttachGhostToTrackedCards_NilSearchIsANoOp(t *testing.T) {
	h := &trackingHandlers{search: nil, queries: nil}
	card := &jobview.Card{}
	tracked := []jobtracking.TrackedJob{{
		Interaction: jobtracking.Interaction{JobID: 1},
		Job:         card,
	}}

	h.attachGhostToTrackedCards(context.Background(), tracked)

	if card.Ghost != nil {
		t.Errorf("Ghost = %+v, want nil — no search/queries configured", card.Ghost)
	}
}
