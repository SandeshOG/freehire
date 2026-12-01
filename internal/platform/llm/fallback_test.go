package llm

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/tmc/langchaingo/llms"
)

// stubProvider is a fake OpenAI-compatible endpoint: it counts hits, records the
// model each request asked for, and answers every POST with status + body.
type stubProvider struct {
	server    *httptest.Server
	hits      atomic.Int32
	modelSeen atomic.Value // string, the model of the most recent request
	status    int
	body      string
}

func newStubProvider(status int, body string) *stubProvider {
	p := &stubProvider{status: status, body: body}
	p.modelSeen.Store("")
	p.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p.hits.Add(1)
		if raw, err := io.ReadAll(r.Body); err == nil {
			var payload map[string]any
			if json.Unmarshal(raw, &payload) == nil {
				if model, ok := payload["model"].(string); ok {
					p.modelSeen.Store(model)
				}
			}
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = io.WriteString(w, body)
	}))
	return p
}

func (p *stubProvider) close() { p.server.Close() }

// chatCompletion renders a non-streaming chat completion with content.
func chatCompletion(model, content string) string {
	return fmt.Sprintf(`{"id":"chatcmpl-test","object":"chat.completion","created":0,"model":%q,"choices":[{"index":0,"message":{"role":"assistant","content":%q},"finish_reason":"stop"}],"usage":{"prompt_tokens":1,"completion_tokens":1,"total_tokens":2}}`, model, content)
}

// chatStream renders one SSE chunk with content, then [DONE].
func chatStream(model, content string) string {
	return fmt.Sprintf("data: {\"id\":\"chatcmpl-test\",\"object\":\"chat.completion.chunk\",\"created\":0,\"model\":%q,\"choices\":[{\"index\":0,\"delta\":{\"role\":\"assistant\",\"content\":%q},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n", model, content)
}

// providerError renders an OpenAI-shaped error body.
func providerError(message string) string {
	return fmt.Sprintf(`{"error":{"message":%q,"type":"rate_limit","code":"rate_limit_exceeded"}}`, message)
}

func TestRetryableProviderError(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  error
		want bool
	}{
		{"429 bare", errors.New("API returned unexpected status code: 429"), true},
		{"429 with provider message", errors.New("API returned unexpected status code: 429: quota exhausted"), true},
		{"429 wrapped by the caller", fmt.Errorf("llm: generate: %w", errors.New("API returned unexpected status code: 429")), true},
		{"500", errors.New("API returned unexpected status code: 500"), true},
		{"502", errors.New("API returned unexpected status code: 502: bad gateway"), true},
		{"503 overloaded", errors.New("API returned unexpected status code: 503: model overloaded"), true},
		{"400 is a bad request, not a refusal", errors.New("API returned unexpected status code: 400"), false},
		{"401 is an auth failure, not a refusal", errors.New("API returned unexpected status code: 401"), false},
		{"404 is a wrong model, not a refusal", errors.New("API returned unexpected status code: 404"), false},
		{"network error has no status", errors.New("connection refused"), false},
		{"nil", nil, false},
		{"status without digits", errors.New("API returned unexpected status code: "), false},
	} {
		if got := retryableProviderError(tc.err); got != tc.want {
			t.Errorf("%s: retryableProviderError = %v, want %v", tc.name, got, tc.want)
		}
	}
}

// fallbackPair builds a primary + fallback client against two stub providers and
// wires the fallback the way NewClient does.
func fallbackPair(t *testing.T, primary, fallback *stubProvider) *Client {
	t.Helper()
	primaryClient, err := New(primary.server.URL, "primary-key", "primary-model")
	if err != nil {
		t.Fatalf("New(primary): %v", err)
	}
	fallbackClient, err := New(fallback.server.URL, "fallback-key", "fallback-model")
	if err != nil {
		t.Fatalf("New(fallback): %v", err)
	}
	primaryClient.fallback = fallbackClient
	return primaryClient
}

func TestGenerateJSONFallsBackOnRateLimit(t *testing.T) {
	primary := newStubProvider(http.StatusTooManyRequests, providerError("quota exhausted"))
	defer primary.close()
	fallback := newStubProvider(http.StatusOK, chatCompletion("fallback-model", `{"ok":true}`))
	defer fallback.close()

	client := fallbackPair(t, primary, fallback)
	out, err := client.GenerateJSON(context.Background(), "system", "user")
	if err != nil {
		t.Fatalf("GenerateJSON: %v", err)
	}
	if out != `{"ok":true}` {
		t.Errorf("GenerateJSON = %q, want the fallback's content", out)
	}
	if got := primary.hits.Load(); got != 1 {
		t.Errorf("primary hits = %d, want 1", got)
	}
	if got := fallback.hits.Load(); got != 1 {
		t.Errorf("fallback hits = %d, want 1", got)
	}
	if got := fallback.modelSeen.Load().(string); got != "fallback-model" {
		t.Errorf("fallback was asked for model %q, want its own model", got)
	}
}

func TestGenerateJSONDoesNotFallBackOnBadRequest(t *testing.T) {
	primary := newStubProvider(http.StatusBadRequest, providerError("bad request"))
	defer primary.close()
	fallback := newStubProvider(http.StatusOK, chatCompletion("fallback-model", `{"ok":true}`))
	defer fallback.close()

	client := fallbackPair(t, primary, fallback)
	if _, err := client.GenerateJSON(context.Background(), "system", "user"); err == nil {
		t.Fatal("GenerateJSON succeeded, want the primary 400")
	} else if !strings.Contains(err.Error(), "400") {
		t.Errorf("GenerateJSON error = %v, want it to name the 400", err)
	}
	if got := fallback.hits.Load(); got != 0 {
		t.Errorf("fallback hits = %d, want 0: a bad request must not spend the other provider", got)
	}
}

func TestGenerateJSONFallbackFailureReturnsFallbackError(t *testing.T) {
	primary := newStubProvider(http.StatusTooManyRequests, providerError("quota exhausted"))
	defer primary.close()
	fallback := newStubProvider(http.StatusServiceUnavailable, providerError("overloaded"))
	defer fallback.close()

	client := fallbackPair(t, primary, fallback)
	if _, err := client.GenerateJSON(context.Background(), "system", "user"); err == nil {
		t.Fatal("GenerateJSON succeeded, want an error")
	} else if !strings.Contains(err.Error(), "503") {
		t.Errorf("GenerateJSON error = %v, want the fallback's 503 (the last attempt tried)", err)
	}
	if got := primary.hits.Load(); got != 1 {
		t.Errorf("primary hits = %d, want 1", got)
	}
	if got := fallback.hits.Load(); got != 1 {
		t.Errorf("fallback hits = %d, want exactly 1: a retry is one extra attempt, never a chain", got)
	}
}

func TestGenerateJSONStreamFallsBackOnOverload(t *testing.T) {
	primary := newStubProvider(http.StatusServiceUnavailable, providerError("model overloaded"))
	defer primary.close()
	fallback := newStubProvider(http.StatusOK, chatStream("fallback-model", `{"ok":true}`))
	defer fallback.close()

	client := fallbackPair(t, primary, fallback)
	var thinking []string
	out, err := client.GenerateJSONStream(context.Background(), "system", "user", func(s string) { thinking = append(thinking, s) })
	if err != nil {
		t.Fatalf("GenerateJSONStream: %v", err)
	}
	if out != `{"ok":true}` {
		t.Errorf("GenerateJSONStream = %q, want the fallback's content", out)
	}
	if len(thinking) != 0 {
		t.Errorf("thinking = %v, want none: the fallback answered, the primary never streamed", thinking)
	}
	if got := primary.hits.Load(); got != 1 {
		t.Errorf("primary hits = %d, want 1", got)
	}
	if got := fallback.hits.Load(); got != 1 {
		t.Errorf("fallback hits = %d, want 1", got)
	}
}

func TestChatFallsBackOnServerError(t *testing.T) {
	primary := newStubProvider(http.StatusInternalServerError, providerError("boom"))
	defer primary.close()
	fallback := newStubProvider(http.StatusOK, chatStream("fallback-model", "hello"))
	defer fallback.close()

	client := fallbackPair(t, primary, fallback)
	msgs := []llms.MessageContent{llms.TextParts(llms.ChatMessageTypeHuman, "hi")}
	choice, err := client.Chat(context.Background(), msgs, nil, ChatStream{})
	if err != nil {
		t.Fatalf("Chat: %v", err)
	}
	if choice.Content != "hello" {
		t.Errorf("Chat content = %q, want the fallback's answer", choice.Content)
	}
	if got := primary.hits.Load(); got != 1 {
		t.Errorf("primary hits = %d, want 1", got)
	}
	if got := fallback.hits.Load(); got != 1 {
		t.Errorf("fallback hits = %d, want 1", got)
	}
}

func TestNewClientBuildsFallback(t *testing.T) {
	primary := newStubProvider(http.StatusTooManyRequests, providerError("quota exhausted"))
	defer primary.close()
	fallback := newStubProvider(http.StatusOK, chatCompletion("fallback-model", `{"ok":true}`))
	defer fallback.close()

	client, flush, err := NewClient(Settings{
		BaseURL: primary.server.URL,
		APIKey:  "primary-key",
		Model:   "primary-model",
		Fallback: &Settings{
			BaseURL: fallback.server.URL,
			APIKey:  "fallback-key",
			Model:   "fallback-model",
		},
	}, "test")
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	defer flush()
	if client.fallback == nil {
		t.Fatal("NewClient did not attach the fallback")
	}
	out, err := client.GenerateJSON(context.Background(), "system", "user")
	if err != nil {
		t.Fatalf("GenerateJSON: %v", err)
	}
	if out != `{"ok":true}` {
		t.Errorf("GenerateJSON = %q, want the fallback's content", out)
	}
}
