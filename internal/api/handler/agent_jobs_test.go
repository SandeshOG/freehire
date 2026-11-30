package handler

import (
	"context"
	"errors"
	"net/url"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/strelov1/freehire/internal/platform/db"
	"github.com/strelov1/freehire/internal/search/search"
)

func TestRunAgentSearch(t *testing.T) {
	fs := &fakeSearcher{res: search.SearchResult{Total: 3}}
	res, err := runAgentSearch(context.Background(), fs, url.Values{"q": {"go"}}, 5, 10, false, true)
	if err != nil || res.Total != 3 {
		t.Fatalf("res=%+v err=%v", res, err)
	}
	if fs.got.Query != "go" || fs.got.Limit != 5 || fs.got.Offset != 10 {
		t.Errorf("params = %+v", fs.got)
	}

	boom := errors.New("boom")
	if _, err := runAgentSearch(context.Background(), &fakeSearcher{err: boom}, url.Values{}, 5, 0, false, true); !errors.Is(err, boom) {
		t.Errorf("err = %v, want boom", err)
	}
}

func TestLoadAgentJob_MissIsErrNoRows(t *testing.T) {
	load := func(context.Context, string) (db.Job, error) { return db.Job{}, pgx.ErrNoRows }
	if _, _, err := loadAgentJob(context.Background(), load, nil, "x", false, true); !errors.Is(err, pgx.ErrNoRows) {
		t.Errorf("err = %v, want pgx.ErrNoRows", err)
	}
}

// A free caller of an agent surface must not read a live posting's details: the shared
// search masks them exactly as the public search does, while a Pro caller and an upstream
// (indiaOnly off) caller see everything.
func TestRunAgentSearch_MasksLiveForFree(t *testing.T) {
	now := time.Now().UTC()
	liveRow := db.Job{
		PublicSlug: "live-role", Title: "Live Role", Company: "Acme",
		Description: "Build our payments platform.",
		PostedAt:    pgtype.Timestamptz{Time: now.Add(-time.Hour), Valid: true},
		CreatedAt:   pgtype.Timestamptz{Time: now.Add(-time.Hour), Valid: true},
	}
	oldRow := db.Job{
		PublicSlug: "old-role", Title: "Old Role", Company: "Acme",
		Description: "Build our payments platform.",
		PostedAt:    pgtype.Timestamptz{Time: now.Add(-20 * 24 * time.Hour), Valid: true},
		CreatedAt:   pgtype.Timestamptz{Time: now.Add(-20 * 24 * time.Hour), Valid: true},
	}
	// Fresh hits per call: the mask writes back into the slice it was given.
	freshHits := func() []search.JobDocument {
		return []search.JobDocument{
			{ID: 1, Job: ojcpJobView(t, liveRow)},
			{ID: 2, Job: ojcpJobView(t, oldRow)},
		}
	}

	res, err := runAgentSearch(context.Background(),
		&fakeSearcher{res: search.SearchResult{Hits: freshHits(), Total: 2}},
		url.Values{}, 10, 0, true, false)
	if err != nil {
		t.Fatal(err)
	}
	if got := res.Hits[0].Job; got.Title != "" || got.Company != "" || got.Description != "" {
		t.Errorf("live hit not masked for a free caller: %+v", got)
	}
	if got := res.Hits[1].Job; got.Title != "Old Role" || got.Company != "Acme" {
		t.Errorf("delayed hit changed for a free caller: %+v", got)
	}

	res, err = runAgentSearch(context.Background(),
		&fakeSearcher{res: search.SearchResult{Hits: freshHits(), Total: 2}},
		url.Values{}, 10, 0, true, true)
	if err != nil {
		t.Fatal(err)
	}
	if got := res.Hits[0].Job; got.Title != "Live Role" || got.Company != "Acme" {
		t.Errorf("live hit masked for a Pro caller: %+v", got)
	}

	res, err = runAgentSearch(context.Background(),
		&fakeSearcher{res: search.SearchResult{Hits: freshHits(), Total: 2}},
		url.Values{}, 10, 0, false, false)
	if err != nil {
		t.Fatal(err)
	}
	if got := res.Hits[0].Job; got.Title != "Live Role" || got.Company != "Acme" {
		t.Errorf("live hit masked upstream (indiaOnly off): %+v", got)
	}
}

// The shared detail loader masks a live posting for a free caller the same way.
func TestLoadAgentJob_MasksLiveForFree(t *testing.T) {
	now := time.Now().UTC()
	row := db.Job{
		PublicSlug: "live-role", Title: "Live Role", Company: "Acme",
		Description: "Build our payments platform.",
		PostedAt:    pgtype.Timestamptz{Time: now.Add(-time.Hour), Valid: true},
		CreatedAt:   pgtype.Timestamptz{Time: now.Add(-time.Hour), Valid: true},
	}
	load := func(context.Context, string) (db.Job, error) { return row, nil }

	_, view, err := loadAgentJob(context.Background(), load, nil, "live-role", true, false)
	if err != nil {
		t.Fatal(err)
	}
	if view.Title != "" || view.Company != "" || view.Description != "" {
		t.Errorf("live posting not masked for a free caller: %+v", view)
	}

	_, view, err = loadAgentJob(context.Background(), load, nil, "live-role", true, true)
	if err != nil {
		t.Fatal(err)
	}
	if view.Title != "Live Role" || view.Company != "Acme" {
		t.Errorf("live posting masked for a Pro caller: %+v", view)
	}
}
