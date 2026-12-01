package llm

import (
	"log"
	"net/http"
	"strings"
)

// statusCodePrefix is the fragment langchaingo's OpenAI client puts in front of the HTTP
// status whenever a provider refuses a call: "API returned unexpected status code: 429:
// quota exhausted". It is the only place the status surfaces — the model interface
// returns a plain error, and the transport that saw the wire has already returned —
// so the retry decision reads it here. The parse is deliberately narrow (digits right
// after the prefix, first occurrence only, which is the one langchaingo wrote) and
// fails closed: anything unparseable is not retryable. fallback_test.go pins the
// wording against the real client, so a langchaingo upgrade that rewords it fails
// loudly there instead of silently dropping the fallback.
const statusCodePrefix = "unexpected status code: "

// retryableProviderError reports whether err is a provider refusal worth re-making on
// the fallback provider: rate-limit/quota (429) or a server-side failure (5xx — an
// overloaded model answers 503 exactly like a down gateway).
//
// A bad request, a wrong model, an auth failure and a network error are NOT retryable:
// re-making them elsewhere spends the other provider's quota hiding a misconfiguration
// (a 404 for a mistyped model name would answer on the fallback and nobody would ever
// notice the primary was misconfigured). A caller-side deadline is not retryable
// either — it carries no status code, so it fails closed here.
func retryableProviderError(err error) bool {
	if err == nil {
		return false
	}
	msg := err.Error()
	i := strings.Index(msg, statusCodePrefix)
	if i < 0 {
		return false
	}
	rest := msg[i+len(statusCodePrefix):]
	digits := 0
	code := 0
	for digits < len(rest) && rest[digits] >= '0' && rest[digits] <= '9' {
		code = code*10 + int(rest[digits]-'0')
		digits++
	}
	if digits == 0 {
		return false
	}
	return code == http.StatusTooManyRequests || (code >= 500 && code <= 599)
}

// fallbackAttempt returns the client a retryable failure should be re-made on: the
// fallback provider, carrying this client's timeout and tracing choice (a WithTimeout
// or WithoutTracing caller expects the retry to honour them too). Nil when no fallback
// is configured. The returned client has no fallback of its own, so a retry is exactly
// one extra attempt, never a chain — and the retry shares the call's timeout budget
// (the fallback call is made on the same derived context, so the whole operation
// stays inside the one per-call bound instead of doubling it).
func (c *Client) fallbackAttempt() *Client {
	if c == nil || c.fallback == nil {
		return nil
	}
	fb := c.fallback
	if c.timeout != fb.timeout {
		fb = fb.WithTimeout(c.timeout)
	}
	if c.tracer == nil {
		fb = fb.WithoutTracing()
	}
	return fb
}

// fallbackOn returns the client to retry err on, or nil when err is not a retryable
// provider refusal or no fallback is configured.
func (c *Client) fallbackOn(err error) *Client {
	if !retryableProviderError(err) {
		return nil
	}
	return c.fallbackAttempt()
}

// logFallback records a provider switch: which model refused, with what, and which
// model is answering instead. The Langfuse observation names the requested model, so
// this log line is the record of which provider actually answered.
func (c *Client) logFallback(err error, fb *Client) {
	log.Printf("llm: primary model=%s refused (%v); retrying on fallback model=%s", c.modelID, err, fb.ModelID())
}
