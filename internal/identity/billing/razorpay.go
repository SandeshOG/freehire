package billing

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/strelov1/freehire/internal/platform/db"
	"github.com/strelov1/freehire/internal/platform/safehttp"
)

// Razorpay is CareerSpark's payment provider: ₹79/month Pro via Razorpay
// Subscriptions. It wraps the shared engine, so webhooks follow the same
// verify → record → acknowledge → apply contract as Stripe and RevenueCat,
// and the reconciler (cmd/billing-sync) can re-derive pro_until_razorpay
// from the provider's current state.
//
// Differences from Stripe that matter here:
//   - The webhook has no top-level event id, so the idempotency key is
//     synthesised from event + entity id + created_at.
//   - The signature is HMAC-SHA256 over the RAW BODY ONLY (no timestamp
//     prefix), hex-encoded, in X-Razorpay-Signature. There is no freshness
//     window in the scheme, so a replayed delivery is harmless: Record
//     dedupes on the synthesised id and Apply re-reads the provider.
//   - A subscription has ONE price (the ₹79 plan), so there is no price-list
//     check: an "active" subscription confers Pro until its current_end.
//   - Checkout is a hosted Razorpay payment page (subscription.short_url),
//     not a session: the customer is created first, then the subscription.
type Razorpay struct {
	*engine
	cfg    RazorpayConfig
	client *razorpayClient
}

// NewRazorpay builds the service. A nil queries or an unconfigured config
// still returns a usable value: Enabled() is false and every operation
// answers ErrDisabled, so callers can wire it unconditionally.
func NewRazorpay(cfg RazorpayConfig, q *db.Queries) *Razorpay {
	svc := &Razorpay{cfg: cfg, client: newRazorpayClientWithQueries(cfg, q)}
	svc.engine = &engine{p: &razorpayProvider{cfg: cfg, client: svc.client}, q: q}
	return svc
}

// Enabled reports whether Razorpay billing is configured.
func (r *Razorpay) Enabled() bool { return r.cfg.Enabled() }

// CheckoutURL creates (or reuses) the Razorpay customer for this user, then
// a monthly subscription against the ₹79 plan, and returns the hosted
// payment page the user completes. The subscription is created in
// "created" state; Razorpay flips it to "active" on first payment and the
// webhook (subscription.activated) applies the entitlement.
func (r *Razorpay) CheckoutURL(ctx context.Context, userID int64) (string, error) {
	if !r.Enabled() {
		return "", ErrDisabled
	}
	ctx, cancel := context.WithTimeout(ctx, requestTimeout)
	defer cancel()

	user, err := r.engine.q.GetUserByID(ctx, userID)
	if err != nil {
		return "", fmt.Errorf("billing: razorpay checkout: reading user %d: %w", userID, err)
	}

	customer, err := r.engine.q.GetRazorpayCustomerID(ctx, userID)
	if err != nil {
		return "", fmt.Errorf("billing: razorpay checkout: reading customer for user %d: %w", userID, err)
	}
	customerID := customer.String
	if !customer.Valid || customerID == "" {
		created, err := r.client.createCustomer(ctx, user.Email, strconv.FormatInt(userID, 10))
		if err != nil {
			return "", fmt.Errorf("billing: razorpay checkout: creating customer for user %d: %w", userID, err)
		}
		customerID = created.ID
		if err := r.engine.q.SetRazorpayCustomerID(ctx, db.SetRazorpayCustomerIDParams{
			ID:                 userID,
			RazorpayCustomerID: customerID,
		}); err != nil {
			return "", fmt.Errorf("billing: razorpay checkout: storing customer for user %d: %w", userID, err)
		}
	}

	planID := r.cfg.PlanID
	if planID == "" {
		plan, err := r.client.createPlan(ctx, r.cfg.AmountPaise)
		if err != nil {
			return "", fmt.Errorf("billing: razorpay checkout: creating plan: %w", err)
		}
		planID = plan.ID
		log.Printf("billing: razorpay plan created %s (₹%d/month) — pin it in RAZORPAY_PLAN_ID", planID, r.cfg.AmountPaise/100)
	}

	sub, err := r.client.createSubscription(ctx, planID, customerID, strconv.FormatInt(userID, 10))
	if err != nil {
		return "", fmt.Errorf("billing: razorpay checkout: creating subscription for user %d: %w", userID, err)
	}
	if err := r.engine.q.SetRazorpaySubscriptionID(ctx, db.SetRazorpaySubscriptionIDParams{
		ID:                     userID,
		RazorpaySubscriptionID: sub.ID,
	}); err != nil {
		return "", fmt.Errorf("billing: razorpay checkout: storing subscription for user %d: %w", userID, err)
	}
	if sub.ShortURL == "" {
		return "", errors.New("billing: razorpay checkout: provider returned no payment page")
	}
	return sub.ShortURL, nil
}

// SubscriptionStatus is what the /billing/razorpay/subscription endpoint
// reports: the provider's current state for this user, read live.
type SubscriptionStatus struct {
	Status          string
	CurrentEnd      time.Time
	HasSubscription bool
}

// Subscription reads the provider's current subscription for this user.
// ErrNoSubscription means the account has never transacted with Razorpay.
func (r *Razorpay) Subscription(ctx context.Context, userID int64) (SubscriptionStatus, error) {
	if !r.Enabled() {
		return SubscriptionStatus{}, ErrDisabled
	}
	ctx, cancel := context.WithTimeout(ctx, requestTimeout)
	defer cancel()

	subRow, err := r.engine.q.GetRazorpaySubscriptionID(ctx, userID)
	if err != nil {
		return SubscriptionStatus{}, fmt.Errorf("billing: razorpay subscription: reading subscription for user %d: %w", userID, err)
	}
	if !subRow.Valid || subRow.String == "" {
		return SubscriptionStatus{}, ErrNoSubscription
	}
	sub, err := r.client.getSubscription(ctx, subRow.String)
	if err != nil {
		return SubscriptionStatus{}, fmt.Errorf("billing: razorpay subscription: reading %s: %w", subRow.String, err)
	}
	return SubscriptionStatus{
		Status:          sub.Status,
		CurrentEnd:      time.Unix(sub.CurrentEnd, 0).UTC(),
		HasSubscription: true,
	}, nil
}

// razorpayProvider implements the provider interface for Razorpay.
type razorpayProvider struct {
	cfg    RazorpayConfig
	client *razorpayClient
}

func (p *razorpayProvider) name() string { return "razorpay" }

func (p *razorpayProvider) enabled() bool { return p.cfg.Enabled() }

func (p *razorpayProvider) signatureHeader() string { return "X-Razorpay-Signature" }

// accept verifies the HMAC-SHA256 of the raw body and parses the envelope.
// Razorpay sends no event id, so one is synthesised from the event type,
// the entity id and created_at: redeliveries carry the same triple and
// dedupe in Record.
func (p *razorpayProvider) accept(raw []byte, signature string, _ time.Time) (Event, error) {
	if strings.TrimSpace(signature) == "" {
		return Event{}, fmt.Errorf("%w: delivery carries no signature", ErrBadSignature)
	}
	mac := hmac.New(sha256.New, []byte(p.cfg.WebhookSecret))
	mac.Write(raw)
	expected := mac.Sum(nil)
	got, err := hex.DecodeString(strings.TrimSpace(signature))
	if err != nil || subtle.ConstantTimeCompare(expected, got) != 1 {
		return Event{}, fmt.Errorf("%w: no signature matches the body", ErrBadSignature)
	}

	var envelope struct {
		Event     string `json:"event"`
		CreatedAt int64  `json:"created_at"`
		Payload   struct {
			Subscription struct {
				Entity struct {
					ID         string `json:"id"`
					CustomerID string `json:"customer_id"`
					Notes      struct {
						UserID string `json:"freehire_user_id"`
					} `json:"notes"`
				} `json:"entity"`
			} `json:"subscription"`
			Payment struct {
				Entity struct {
					ID         string `json:"id"`
					CustomerID string `json:"customer_id"`
					Notes      struct {
						UserID string `json:"freehire_user_id"`
					} `json:"notes"`
				} `json:"entity"`
			} `json:"payment"`
		} `json:"payload"`
	}
	if err := json.Unmarshal(raw, &envelope); err != nil {
		return Event{}, err
	}
	if envelope.Event == "" {
		return Event{}, errors.New("billing: razorpay event has no event name")
	}

	ev := Event{Type: envelope.Event, Payload: raw}
	switch {
	case envelope.Payload.Subscription.Entity.ID != "":
		ev.CustomerID = envelope.Payload.Subscription.Entity.CustomerID
		ev.UserRef = envelope.Payload.Subscription.Entity.Notes.UserID
		ev.ID = fmt.Sprintf("razorpay:%s:%s:%d", envelope.Event, envelope.Payload.Subscription.Entity.ID, envelope.CreatedAt)
	case envelope.Payload.Payment.Entity.ID != "":
		ev.CustomerID = envelope.Payload.Payment.Entity.CustomerID
		ev.UserRef = envelope.Payload.Payment.Entity.Notes.UserID
		ev.ID = fmt.Sprintf("razorpay:%s:%s:%d", envelope.Event, envelope.Payload.Payment.Entity.ID, envelope.CreatedAt)
	default:
		// An event about nothing we track (plan, invoice): recorded and
		// stamped, never retried forever.
		ev.ID = fmt.Sprintf("razorpay:%s::%d", envelope.Event, envelope.CreatedAt)
	}
	return ev, nil
}

// account resolves the delivery to one of our users: the customer id bound
// at checkout first, the notes.freehire_user_id the checkout stamped second.
func (p *razorpayProvider) account(ctx context.Context, ev Event) (int64, bool) {
	if ev.CustomerID != "" {
		if userID, err := p.client.q.GetUserIDByRazorpayCustomer(ctx, ev.CustomerID); err == nil && userID != 0 {
			return userID, true
		}
	}
	if ev.UserRef != "" {
		if userID, err := strconv.ParseInt(ev.UserRef, 10, 64); err == nil && userID != 0 {
			return userID, true
		}
	}
	return 0, false
}

// bind remembers the customer and subscription ids the event carries, so a
// scheduled re-check can reach the account from the user alone.
func (p *razorpayProvider) bind(ctx context.Context, userID int64, ev Event) error {
	var envelope struct {
		Payload struct {
			Subscription struct {
				Entity struct {
					ID         string `json:"id"`
					CustomerID string `json:"customer_id"`
				} `json:"entity"`
			} `json:"subscription"`
		} `json:"payload"`
	}
	if err := json.Unmarshal(ev.Payload, &envelope); err != nil {
		return err
	}
	ent := envelope.Payload.Subscription.Entity
	if ent.CustomerID != "" {
		if err := p.client.q.SetRazorpayCustomerID(ctx, db.SetRazorpayCustomerIDParams{
			ID:                 userID,
			RazorpayCustomerID: ent.CustomerID,
		}); err != nil {
			return err
		}
	}
	if ent.ID != "" {
		if err := p.client.q.SetRazorpaySubscriptionID(ctx, db.SetRazorpaySubscriptionIDParams{
			ID:                     userID,
			RazorpaySubscriptionID: ent.ID,
		}); err != nil {
			return err
		}
	}
	return nil
}

// knows reports whether Razorpay has ever been heard from about this account.
func (p *razorpayProvider) knows(ctx context.Context, userID int64) (bool, error) {
	customerID, err := p.client.q.GetRazorpayCustomerID(ctx, userID)
	if err != nil {
		return false, err
	}
	return customerID.Valid && customerID.String != "", nil
}

// reach reads the provider's current subscription for one account. Only an
// "active" subscription confers Pro, until its current_end: "authenticated"
// has not charged yet, "paused"/"cancelled"/"halted" have stopped paying,
// and "created" has not started.
func (p *razorpayProvider) reach(ctx context.Context, userID int64) (entitlement, error) {
	subRow, err := p.client.q.GetRazorpaySubscriptionID(ctx, userID)
	if err != nil {
		return entitlement{}, err
	}
	if !subRow.Valid || subRow.String == "" {
		return entitlement{}, ErrNoSubscription
	}
	sub, err := p.client.getSubscription(ctx, subRow.String)
	if err != nil {
		return entitlement{}, err
	}
	if sub.Status != "active" {
		return entitlement{}, nil
	}
	if sub.CurrentEnd == 0 {
		// An active subscription with no readable end entitles nobody: a
		// sentinel would make the account permanent (see entitlement.go).
		return entitlement{}, nil
	}
	return entitlement{Pro: time.Unix(sub.CurrentEnd, 0).UTC()}, nil
}

// store writes only this provider's source column; the derived pro_until
// follows via the schema.
func (p *razorpayProvider) store(ctx context.Context, userID int64, ent entitlement) error {
	return p.client.q.SetRazorpayEntitlement(ctx, db.SetRazorpayEntitlementParams{
		ID:       userID,
		ProUntil: pgtypeTimestamptz(ent.Pro),
	})
}

// dueSoon lists accounts whose Razorpay entitlement expires inside the
// window, from this provider's own source column.
func (p *razorpayProvider) dueSoon(ctx context.Context, from, to time.Time, max int32) ([]int64, error) {
	rows, err := p.client.q.ListSubscribersNearProExpiryRazorpay(ctx, db.ListSubscribersNearProExpiryRazorpayParams{
		FromTime: pgtypeTimestamptz(from),
		ToTime:   pgtypeTimestamptz(to),
		MaxRows:  max,
	})
	if err != nil {
		return nil, err
	}
	ids := make([]int64, 0, len(rows))
	for _, row := range rows {
		ids = append(ids, row.ID)
	}
	return ids, nil
}

// pgtypeTimestamptz converts a time to the pgtype the sqlc queries take; a
// zero time is NULL, which is how "confers nothing" is stored.
func pgtypeTimestamptz(t time.Time) pgtype.Timestamptz {
	return pgtype.Timestamptz{Time: t, Valid: !t.IsZero()}
}

// --- Razorpay REST client (JSON in, JSON out, basic auth) ---

const razorpayAPIBaseURL = "https://api.razorpay.com/v1"

type razorpayClient struct {
	http      *http.Client
	baseURL   string
	keyID     string
	keySecret string
	q         *db.Queries
}

func newRazorpayClient(cfg RazorpayConfig) *razorpayClient {
	httpc := safehttp.NewClient(requestTimeout)
	httpc.CheckRedirect = refuseRedirect
	return &razorpayClient{http: httpc, baseURL: razorpayAPIBaseURL, keyID: cfg.KeyID, keySecret: cfg.KeySecret}
}

func newRazorpayClientWithQueries(cfg RazorpayConfig, q *db.Queries) *razorpayClient {
	c := newRazorpayClient(cfg)
	c.q = q
	return c
}

type razorpayCustomer struct {
	ID    string `json:"id"`
	Email string `json:"email"`
}

type razorpayPlan struct {
	ID string `json:"id"`
}

type razorpaySubscription struct {
	ID         string `json:"id"`
	Status     string `json:"status"`
	CustomerID string `json:"customer_id"`
	PlanID     string `json:"plan_id"`
	CurrentEnd int64  `json:"current_end"`
	ShortURL   string `json:"short_url"`
}

func (c *razorpayClient) do(ctx context.Context, method, path string, body any, out any) error {
	var rdr io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		rdr = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.baseURL+path, rdr)
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.SetBasicAuth(c.keyID, c.keySecret)
	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, errorBodyLimit))
		return fmt.Errorf("billing: razorpay %s %s: %s: %s", method, path, resp.Status, strings.TrimSpace(string(b)))
	}
	if out == nil {
		return nil
	}
	return json.NewDecoder(resp.Body).Decode(out)
}

func (c *razorpayClient) createCustomer(ctx context.Context, email, userID string) (razorpayCustomer, error) {
	var out razorpayCustomer
	err := c.do(ctx, http.MethodPost, "/customers", map[string]any{
		"email": email,
		"notes": map[string]string{"freehire_user_id": userID},
	}, &out)
	return out, err
}

func (c *razorpayClient) createPlan(ctx context.Context, amountPaise int64) (razorpayPlan, error) {
	var out razorpayPlan
	err := c.do(ctx, http.MethodPost, "/plans", map[string]any{
		"period":   "monthly",
		"interval": 1,
		"item": map[string]any{
			"name":     "CareerSpark Pro",
			"amount":   amountPaise,
			"currency": "INR",
		},
	}, &out)
	return out, err
}

func (c *razorpayClient) createSubscription(ctx context.Context, planID, customerID, userID string) (razorpaySubscription, error) {
	var out razorpaySubscription
	err := c.do(ctx, http.MethodPost, "/subscriptions", map[string]any{
		"plan_id":         planID,
		"customer_id":     customerID,
		"customer_notify": 1,
		"total_count":     120, // 10 years of monthly renewals; Razorpay caps total_count at 120 for monthly
		"notes":           map[string]string{"freehire_user_id": userID},
	}, &out)
	return out, err
}

func (c *razorpayClient) getSubscription(ctx context.Context, id string) (razorpaySubscription, error) {
	var out razorpaySubscription
	err := c.do(ctx, http.MethodGet, "/subscriptions/"+id, nil, &out)
	return out, err
}
