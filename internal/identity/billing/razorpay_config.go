package billing

import (
	"os"
	"strconv"
	"strings"
)

// RazorpayConfig is everything the environment decides about CareerSpark's
// Razorpay billing. Razorpay is the ONLY payment provider in CareerSpark:
// the Stripe Config above is freehire.me's hosted billing and stays
// unconfigured (its env vars unset), so Stripe's routes answer 404.
//
// One price: ₹79/month (7900 paise), INR, monthly, Pro tier. No annual tier,
// no Ultra, no API product.
type RazorpayConfig struct {
	// KeyID (rzp_test_… / rzp_live_…) is the public key id, used as the HTTP
	// basic-auth username; KeySecret is the secret, the password. Both are
	// server-side only and come from RAZORPAY_KEY_ID / RAZORPAY_KEY_SECRET.
	KeyID     string
	KeySecret string
	// WebhookSecret signs incoming deliveries (RAZORPAY_WEBHOOK_SECRET).
	// Razorpay signs the raw body with HMAC-SHA256 and sends the hex digest
	// in X-Razorpay-Signature.
	WebhookSecret string
	// PlanID is the Razorpay plan (plan_…) the ₹79/month subscription is
	// created against. Empty means the plan is created on first checkout and
	// its id is logged, so the operator can pin it in RAZORPAY_PLAN_ID.
	PlanID string
	// AmountPaise is the monthly price in paise. Default 7900 (₹79).
	AmountPaise int64
}

// RazorpayConfigFromEnv reads the configuration. It never fails: absent
// credentials mean Razorpay billing is switched off.
func RazorpayConfigFromEnv() RazorpayConfig {
	amount := int64(7900)
	if raw := strings.TrimSpace(os.Getenv("RAZORPAY_PLAN_AMOUNT_PAISA")); raw != "" {
		if n, err := strconv.ParseInt(raw, 10, 64); err == nil && n > 0 {
			amount = n
		}
	}
	return RazorpayConfig{
		KeyID:         strings.TrimSpace(os.Getenv("RAZORPAY_KEY_ID")),
		KeySecret:     strings.TrimSpace(os.Getenv("RAZORPAY_KEY_SECRET")),
		WebhookSecret: strings.TrimSpace(os.Getenv("RAZORPAY_WEBHOOK_SECRET")),
		PlanID:        strings.TrimSpace(os.Getenv("RAZORPAY_PLAN_ID")),
		AmountPaise:   amount,
	}
}

// Enabled reports whether Razorpay billing can verify a delivery and read
// subscription state. It needs the key pair and the webhook secret.
func (c RazorpayConfig) Enabled() bool {
	return c.KeyID != "" && c.KeySecret != "" && c.WebhookSecret != ""
}
