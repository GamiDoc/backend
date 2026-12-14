package ai

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

// keyProvider answers with the Authorization header and model it received; status != 200
// makes it fail.
func keyProvider(t *testing.T, status int, calls *int32, auth *string, model *string) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(calls, 1)
		*auth = r.Header.Get("Authorization")
		var body map[string]any
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &body)
		*model, _ = body["model"].(string)
		if status != http.StatusOK {
			w.WriteHeader(status)
			_, _ = w.Write([]byte(`{"error":{"message":"nope"}}`))
			return
		}
		_, _ = w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}]}`))
	}))
}

func TestOwnKeyAndModelAreUsed(t *testing.T) {
	var calls int32
	var auth, model string
	server := keyProvider(t, http.StatusOK, &calls, &auth, &model)
	defer server.Close()
	assistant := NewOpenAIAssistant(server.URL, "server-key", "server-model", "none", server.Client())

	if _, err := assistant.Rewrite(context.Background(), "text"); err != nil {
		t.Fatal(err)
	}
	if auth != "Bearer server-key" || model != "server-model" {
		t.Fatalf("without a user key: auth %q model %q", auth, model)
	}

	lookups := 0
	ctx := WithCredentialSource(context.Background(), func(context.Context) (Credentials, bool) {
		lookups++
		return Credentials{APIKey: "user-key", Model: "user-model"}, true
	})
	if _, err := assistant.Rewrite(ctx, "text"); err != nil {
		t.Fatal(err)
	}
	if auth != "Bearer user-key" || model != "user-model" {
		t.Fatalf("with a user key: auth %q model %q", auth, model)
	}
	if lookups != 1 {
		t.Fatalf("the key is looked up once per answer, got %d", lookups)
	}

	// A paused key (source says no) falls back to the server key.
	paused := WithCredentialSource(context.Background(), func(context.Context) (Credentials, bool) { return Credentials{}, false })
	if _, err := assistant.Rewrite(paused, "text"); err != nil {
		t.Fatal(err)
	}
	if auth != "Bearer server-key" {
		t.Fatalf("paused key: auth %q", auth)
	}
}

func TestRefusedOwnKeyIsNotReplacedByServerKey(t *testing.T) {
	var calls int32
	var auth, model string
	server := keyProvider(t, http.StatusUnauthorized, &calls, &auth, &model)
	defer server.Close()
	assistant := NewOpenAIAssistant(server.URL, "server-key", "server-model", "none", server.Client())
	assistant.retryDelays = []time.Duration{0, 0}

	ctx := WithCredentials(context.Background(), Credentials{APIKey: "user-key"})
	_, err := assistant.Rewrite(ctx, "text")
	if !errors.Is(err, ErrUserKeyRejected) || OwnKeyMessage(err) == "" {
		t.Fatalf("expected ErrUserKeyRejected, got %v", err)
	}
	if calls != 1 || auth != "Bearer user-key" {
		t.Fatalf("refused key: %d calls, last auth %q", calls, auth)
	}
}

func TestLimitedOwnKey(t *testing.T) {
	var calls int32
	var auth, model string
	server := keyProvider(t, http.StatusTooManyRequests, &calls, &auth, &model)
	defer server.Close()
	assistant := NewOpenAIAssistant(server.URL, "server-key", "server-model", "none", server.Client())
	assistant.retryDelays = []time.Duration{0, 0}

	_, err := assistant.Rewrite(WithCredentials(context.Background(), Credentials{APIKey: "user-key"}), "text")
	if !errors.Is(err, ErrUserKeyLimited) {
		t.Fatalf("expected ErrUserKeyLimited, got %v", err)
	}
	if calls != 3 {
		t.Fatalf("a rate limit is retried: %d calls", calls)
	}
}
