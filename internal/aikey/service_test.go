package aikey

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

const testSecret = "0123456789abcdef0123456789abcdef-test"
const testKey = "sk-or-v1-abcdefghijklmnopqrstuvwxyz1234"

type memoryRepo struct {
	keys map[string]StoredKey
}

func (m *memoryRepo) Get(_ context.Context, userID string) (StoredKey, error) {
	key, ok := m.keys[userID]
	if !ok {
		return StoredKey{}, ErrNotFound
	}
	return key, nil
}

func (m *memoryRepo) Upsert(_ context.Context, key StoredKey) error {
	key.UpdatedAt = time.Now()
	m.keys[key.UserID] = key
	return nil
}

func (m *memoryRepo) Update(_ context.Context, userID, model string, paused bool) error {
	key, ok := m.keys[userID]
	if !ok {
		return ErrNotFound
	}
	key.Model, key.Paused = model, paused
	m.keys[userID] = key
	return nil
}

func (m *memoryRepo) Delete(_ context.Context, userID string) error {
	delete(m.keys, userID)
	return nil
}

type fakeVerifier struct{ err error }

func (f fakeVerifier) Verify(context.Context, string) (Usage, error) {
	return Usage{FreeRequests: &FreeRequests{Used: 3, Limit: 50, Remaining: 47}}, f.err
}

func newTestService(t *testing.T, verifier Verifier) (*Service, *memoryRepo) {
	t.Helper()
	cipher, err := NewCipher(testSecret)
	if err != nil {
		t.Fatal(err)
	}
	repo := &memoryRepo{keys: map[string]StoredKey{}}
	return NewService(repo, cipher, verifier, []string{"model/a:free", "model/b"}), repo
}

func TestCipherBindsTheKeyToTheUser(t *testing.T) {
	cipher, err := NewCipher(testSecret)
	if err != nil {
		t.Fatal(err)
	}
	ciphertext, nonce, err := cipher.Seal("user-1", testKey)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(ciphertext, []byte("abcdefghijklmnop")) {
		t.Fatal("the key is stored in clear")
	}
	if plain, err := cipher.Open("user-1", ciphertext, nonce); err != nil || plain != testKey {
		t.Fatalf("round trip: %q %v", plain, err)
	}
	if _, err := cipher.Open("user-2", ciphertext, nonce); err == nil {
		t.Fatal("another user's id must not decrypt the key")
	}
	other, _ := NewCipher(testSecret + "-changed")
	if _, err := other.Open("user-1", ciphertext, nonce); err == nil {
		t.Fatal("another secret must not decrypt the key")
	}
	if _, err := NewCipher(""); !errors.Is(err, ErrNoSecret) {
		t.Fatalf("empty secret: %v", err)
	}
	if _, err := NewCipher("short"); err == nil {
		t.Fatal("a short secret must be refused")
	}
}

func TestSaveStatusPauseDelete(t *testing.T) {
	ctx := context.Background()
	service, repo := newTestService(t, fakeVerifier{})

	status, err := service.Save(ctx, "user-1", "  "+testKey+"\n", "")
	if err != nil {
		t.Fatal(err)
	}
	if !status.Configured || status.Paused || status.Unreadable || status.Last4 != "1234" || status.Model != "model/a:free" || !status.Available {
		t.Fatalf("unexpected status %+v", status)
	}
	if strings.Contains(string(repo.keys["user-1"].Ciphertext), testKey) {
		t.Fatal("the key is stored in clear")
	}

	credentials, ok := service.Credentials(ctx, "user-1")
	if !ok || credentials.APIKey != testKey || credentials.Model != "model/a:free" {
		t.Fatalf("credentials %+v %v", credentials, ok)
	}
	if _, ok := service.Credentials(ctx, "user-2"); ok {
		t.Fatal("a user without a key uses the server key")
	}

	paused := true
	if status, err = service.Update(ctx, "user-1", &paused, nil); err != nil || !status.Paused {
		t.Fatalf("pause: %+v %v", status, err)
	}
	if _, ok := service.Credentials(ctx, "user-1"); ok {
		t.Fatal("a paused key must not be used")
	}
	resumed, model := false, "model/b"
	if status, err = service.Update(ctx, "user-1", &resumed, &model); err != nil || status.Paused || status.Model != "model/b" {
		t.Fatalf("resume: %+v %v", status, err)
	}
	unknown := "model/c"
	if _, err := service.Update(ctx, "user-1", nil, &unknown); !errors.Is(err, ErrModelInvalid) {
		t.Fatalf("model outside the list: %v", err)
	}

	if usage, err := service.Usage(ctx, "user-1"); err != nil || usage.FreeRequests.Remaining != 47 {
		t.Fatalf("usage: %+v %v", usage, err)
	}
	if _, err := service.Usage(ctx, "nobody"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("usage without a key: %v", err)
	}

	// A key that cannot be decrypted any more is reported, and not used.
	broken := repo.keys["user-1"]
	broken.Ciphertext = []byte("garbage")
	repo.keys["user-1"] = broken
	if status, _ = service.Status(ctx, "user-1"); !status.Unreadable {
		t.Fatal("an undecryptable key must be reported")
	}
	if _, ok := service.Credentials(ctx, "user-1"); ok {
		t.Fatal("an undecryptable key must not be used")
	}
	if _, err := service.Usage(ctx, "user-1"); !errors.Is(err, ErrUnreadable) {
		t.Fatalf("usage of an undecryptable key: %v", err)
	}

	if err := service.Delete(ctx, "user-1"); err != nil {
		t.Fatal(err)
	}
	if status, _ = service.Status(ctx, "user-1"); status.Configured {
		t.Fatal("the key was not removed")
	}
}

func TestSaveRefusesBadKeys(t *testing.T) {
	ctx := context.Background()
	service, repo := newTestService(t, fakeVerifier{err: ErrInvalidKey})
	if _, err := service.Save(ctx, "user-1", "not-a-key", ""); !errors.Is(err, ErrKeyFormat) {
		t.Fatalf("format: %v", err)
	}
	if _, err := service.Save(ctx, "user-1", testKey, "model/c"); !errors.Is(err, ErrModelInvalid) {
		t.Fatalf("model: %v", err)
	}
	if _, err := service.Save(ctx, "user-1", testKey, ""); !errors.Is(err, ErrInvalidKey) {
		t.Fatalf("refused by the provider: %v", err)
	}
	if len(repo.keys) != 0 {
		t.Fatal("a refused key must not be stored")
	}

	disabled := NewService(repo, nil, fakeVerifier{}, []string{"model/a"})
	if _, err := disabled.Save(ctx, "user-1", testKey, ""); !errors.Is(err, ErrNoSecret) {
		t.Fatalf("without a secret: %v", err)
	}
}

func TestOpenRouterVerifier(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/key" {
			t.Errorf("path %s", r.URL.Path)
		}
		if r.Header.Get("Authorization") != "Bearer "+testKey {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		_, _ = w.Write([]byte(`{"data":{"limit":null,"usage_daily":0.5,"free_model_daily_requests":{"used":12,"limit":50,"remaining":38}}}`))
	}))
	defer server.Close()
	verifier := NewOpenRouterVerifier(server.URL + "/")
	usage, err := verifier.Verify(context.Background(), testKey)
	if err != nil {
		t.Fatal(err)
	}
	if usage.FreeRequests == nil || usage.FreeRequests.Remaining != 38 || usage.CreditLimit != nil || usage.UsageToday != 0.5 {
		t.Fatalf("usage: %+v", usage)
	}
	if _, err := verifier.Verify(context.Background(), "sk-or-wrong"); !errors.Is(err, ErrInvalidKey) {
		t.Fatalf("wrong key: %v", err)
	}
}

type countingVerifier struct{ calls int }

func (c *countingVerifier) Verify(context.Context, string) (Usage, error) {
	c.calls++
	return Usage{FreeRequests: &FreeRequests{Used: 10, Limit: 1000, Remaining: 990}}, nil
}

func TestSharedUsage(t *testing.T) {
	verifier := &countingVerifier{}
	service, _ := newTestService(t, verifier)
	if _, err := service.SharedUsage(context.Background()); !errors.Is(err, ErrNoSharedKey) {
		t.Fatalf("without a shared key: %v", err)
	}
	service.WithSharedKey("sk-or-v1-server")
	for i := 0; i < 3; i++ {
		usage, err := service.SharedUsage(context.Background())
		if err != nil || usage.FreeRequests.Limit != 1000 {
			t.Fatalf("usage: %+v %v", usage, err)
		}
	}
	if verifier.calls != 1 {
		t.Fatalf("the provider was asked %d times, want 1 (cached)", verifier.calls)
	}
}
