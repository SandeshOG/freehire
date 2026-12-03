package handler

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/strelov1/freehire/internal/identity/auth"
	"github.com/strelov1/freehire/internal/ingest/sources"
	"github.com/strelov1/freehire/internal/job/jobview"
	"github.com/strelov1/freehire/internal/job/outboundurl"
	"github.com/strelov1/freehire/internal/platform/db"
	"github.com/strelov1/freehire/internal/platform/tracerlink"
)

// freeAppliesPerDay is CareerSpark's free apply allowance: 3 direct applies
// per caller per UTC day, then the Pro upsell. Kept in sync with the `< 3`
// in ConsumeAnonApplyQuota (internal/platform/db/queries/careerspark_apply_quota.sql).
const freeAppliesPerDay = 3

// ApplyRedirect is GET /apply/:slug: CareerSpark's free-apply redirect. It
// spends one of the caller's 3 free applies for today and sends them to the
// employer's application page, so the real company link is never in the
// page — the count happens server-side, and refresh / VPN / clear-cache
// alone cannot restore credits. A signed-in Pro caller bypasses the quota
// (unlimited applies); a signed-in free caller spends against their account
// as well as their device fingerprint and IP.
//
// The quota write is atomic (see ConsumeAnonApplyQuota): the row is inserted
// only while today's count for any of the caller's keys is below the cap, so
// two simultaneous clicks cannot overspend it. A spent allowance answers
// 402, the Pro upsell — never a redirect, so the employer URL stays hidden
// once the free applies are gone.
func (h *jobsHandlers) ApplyRedirect(c *fiber.Ctx) error {
	if !h.indiaOnly {
		return fiber.NewError(fiber.StatusNotFound, "not found")
	}
	ctx := c.Context()
	job, err := jobBySlugOrCode(ctx, h.queries, c.Params("slug"))
	if err == nil {
		callerID, signedIn := auth.UserIDFromContext(ctx)
		err = jobVisibleToCaller(job, callerID, signedIn)
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return fiber.NewError(fiber.StatusNotFound, "job not found")
	}
	if err != nil {
		return err
	}
	// CareerSpark serves India postings only; anything else does not exist here.
	if !sources.IsIndiaProvider(job.Source) && !slices.Contains(job.Countries, "in") {
		return fiber.NewError(fiber.StatusNotFound, "job not found")
	}

	dest := outboundurl.Tag(jobview.RowDestination(job))
	if !isWebURL(dest) {
		// Takes applications on CareerSpark itself (or has no link): send the
		// visitor to the posting, where the form lives, without spending quota.
		return c.Redirect("/jobs/"+job.PublicSlug, fiber.StatusFound)
	}

	callerID, signedIn := auth.UserIDFromContext(ctx)
	day, userID, fingerprintHash, ipHash := h.applyCallerKeys(c)

	// Pro applies are unlimited: no quota row, straight to the employer.
	if signedIn && callerIsPro(ctx, h.queries, callerID, true) {
		h.recordApplyClick(c.UserContext(), c, job, fingerprintHash)
		return redirectOut(c, dest)
	}

	if _, err := h.queries.ConsumeAnonApplyQuota(ctx, db.ConsumeAnonApplyQuotaParams{
		Day:             day,
		UserID:          userID,
		FingerprintHash: fingerprintHash,
		IpHash:          ipHash,
		JobID:           job.ID,
	}); errors.Is(err, pgx.ErrNoRows) {
		// No row inserted: today's allowance is spent.
		return fiber.NewError(fiber.StatusPaymentRequired,
			fmt.Sprintf("you have used today's %d free applies — subscribe to CareerSpark Pro for unlimited applies", freeAppliesPerDay))
	} else if err != nil {
		return err
	}

	h.recordApplyClick(c.UserContext(), c, job, fingerprintHash)
	return redirectOut(c, dest)
}

// applyCallerKeys derives the quota identity for this caller — the same
// account, device fingerprint and IP hash the spend (ApplyRedirect) and the
// read (AppliesLeft) both use, so the two can never disagree about who the
// caller is. No raw IP is ever stored: the IP column holds its own hash.
func (h *jobsHandlers) applyCallerKeys(c *fiber.Ctx) (day pgtype.Date, userID pgtype.Int8, fingerprintHash, ipHash string) {
	callerID, signedIn := auth.UserIDFromContext(c.Context())
	ip := c.IP()
	ua := c.Get(fiber.HeaderUserAgent)
	day = pgtype.Date{Time: time.Now().UTC().Truncate(24 * time.Hour), Valid: true}
	userID = pgtype.Int8{Int64: callerID, Valid: signedIn}
	fingerprintHash = applyVisitorHash(h.tracerSalt, ip, ua)
	ipSum := sha256.Sum256([]byte(ip))
	ipHash = hex.EncodeToString(ipSum[:])
	return day, userID, fingerprintHash, ipHash
}

// remainingFreeApplies converts today's spent count into the credits left:
// 3 a day, never below 0 — a caller who overspent reads 0, not a negative.
func remainingFreeApplies(used int64) int {
	if left := freeAppliesPerDay - int(used); left > 0 {
		return left
	}
	return 0
}

// AppliesLeft is GET /api/v1/applies-left: how many of today's 3 free
// applies the caller has left, for the frontend credits pill ("X of 3
// credits left today"). A pure count — it spends nothing. Signed-in Pro
// callers answer unlimited (no applies_left key); everyone else answers
// the count left today, 0 when exhausted.
func (h *jobsHandlers) AppliesLeft(c *fiber.Ctx) error {
	if !h.indiaOnly {
		return fiber.NewError(fiber.StatusNotFound, "not found")
	}
	ctx := c.Context()
	callerID, signedIn := auth.UserIDFromContext(ctx)
	if signedIn && callerIsPro(ctx, h.queries, callerID, true) {
		return c.JSON(fiber.Map{"data": fiber.Map{"limit": freeAppliesPerDay, "unlimited": true}})
	}
	day, userID, fingerprintHash, ipHash := h.applyCallerKeys(c)
	used, err := h.queries.CountAnonAppliesToday(ctx, db.CountAnonAppliesTodayParams{
		Day:             day,
		UserID:          userID,
		FingerprintHash: fingerprintHash,
		IpHash:          ipHash,
	})
	if err != nil {
		return err
	}
	return c.JSON(fiber.Map{"data": fiber.Map{
		"applies_left": remainingFreeApplies(used),
		"limit":        freeAppliesPerDay,
		"unlimited":    false,
	}})
}

// the same record /go/:slug writes: /apply is a second outbound path, and
// without it those applies would vanish from the employer's numbers.
// Best-effort like the /go redirect: a saturated pool delays the record,
// never the redirect.
func (h *jobsHandlers) recordApplyClick(ctx context.Context, c *fiber.Ctx, job db.Job, visitorHash string) {
	ua := c.Get(fiber.HeaderUserAgent)
	client := tracerlink.Classify(c.Method(), ua)
	clickCtx, cancel := context.WithTimeout(ctx, clickTimeout)
	defer cancel()
	_ = h.queries.RecordJobOutboundClick(clickCtx, db.RecordJobOutboundClickParams{
		JobID:        job.ID,
		Src:          string(outboundurl.SrcWeb),
		IsLikelyBot:  client.IsBot,
		DeviceType:   client.DeviceType,
		OsFamily:     client.OSFamily,
		UaFamily:     client.UAFamily,
		ReferrerHost: referrerHost(c.Get(fiber.HeaderReferer)),
		Country:      country(c.Get("CF-IPCountry")),
		VisitorHash:  visitorHash,
	})
}

// applyVisitorHash is the anonymous caller's one-way fingerprint: the HMAC
// tracerlink.VisitorHash when a salt is configured, else a bare SHA-256 of
// the same inputs so the quota still works in a deployment without one. No
// raw IP is ever stored: the IP column holds its own hash (see ApplyRedirect).
func applyVisitorHash(salt, ip, ua string) string {
	if h := tracerlink.VisitorHash(salt, ip, ua); h != "" {
		return h
	}
	sum := sha256.Sum256([]byte(ip + "\n" + ua))
	return hex.EncodeToString(sum[:])
}
