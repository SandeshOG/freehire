package billing

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"testing"
	"time"
)

func razorpaySign(t *testing.T, secret string, body []byte) string {
	t.Helper()
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write(body)
	return hex.EncodeToString(mac.Sum(nil))
}

func TestRazorpayAcceptVerifiesAndParses(t *testing.T) {
	p := &razorpayProvider{cfg: RazorpayConfig{KeyID: "rzp_test_x", KeySecret: "secret", WebhookSecret: "whsec"}}
	body := []byte(`{"entity":"event","event":"subscription.activated","created_at":1700000000,"payload":{"subscription":{"entity":{"id":"sub_123","customer_id":"cust_456","notes":{"freehire_user_id":"42"}}}}}`)
	sig := razorpaySign(t, "whsec", body)

	ev, err := p.accept(body, sig, time.Now())
	if err != nil {
		t.Fatalf("accept: %v", err)
	}
	if ev.ID != "razorpay:subscription.activated:sub_123:1700000000" {
		t.Errorf("ID = %q", ev.ID)
	}
	if ev.Type != "subscription.activated" {
		t.Errorf("Type = %q", ev.Type)
	}
	if ev.CustomerID != "cust_456" {
		t.Errorf("CustomerID = %q", ev.CustomerID)
	}
	if ev.UserRef != "42" {
		t.Errorf("UserRef = %q", ev.UserRef)
	}
}

func TestRazorpayAcceptRejectsBadSignature(t *testing.T) {
	p := &razorpayProvider{cfg: RazorpayConfig{WebhookSecret: "whsec"}}
	body := []byte(`{"event":"subscription.activated"}`)
	if _, err := p.accept(body, "deadbeef", time.Now()); err == nil {
		t.Error("accept with a wrong signature must fail")
	}
	if _, err := p.accept(body, "", time.Now()); err == nil {
		t.Error("accept with no signature must fail")
	}
}

func TestRazorpayAcceptPaymentEvent(t *testing.T) {
	p := &razorpayProvider{cfg: RazorpayConfig{WebhookSecret: "whsec"}}
	body := []byte(`{"entity":"event","event":"payment.captured","created_at":1700000001,"payload":{"payment":{"entity":{"id":"pay_1","customer_id":"cust_9","notes":{"freehire_user_id":"7"}}}}}`)
	ev, err := p.accept(body, razorpaySign(t, "whsec", body), time.Now())
	if err != nil {
		t.Fatalf("accept: %v", err)
	}
	if ev.ID != "razorpay:payment.captured:pay_1:1700000001" {
		t.Errorf("ID = %q", ev.ID)
	}
	if ev.UserRef != "7" {
		t.Errorf("UserRef = %q", ev.UserRef)
	}
}
