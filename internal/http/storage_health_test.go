package http

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

type fakeToucher struct {
	saves   int
	saveErr error
	files   map[string][]byte
}

func (f *fakeToucher) Save(ctx context.Context, key string, data []byte) (string, error) {
	f.saves++
	if f.saveErr != nil {
		return "", f.saveErr
	}
	if f.files == nil {
		f.files = map[string][]byte{}
	}
	f.files[key] = data
	return "https://cdn.example.com/" + key, nil
}

func (f *fakeToucher) Exists(ctx context.Context, key string) (bool, error) {
	_, ok := f.files[key]
	return ok, nil
}

func storageHealth(t *testing.T, deps Dependencies) (int, storageHealthResponse) {
	t.Helper()
	deps.Logger = testLogger()
	rec := httptest.NewRecorder()
	NewRouter(deps).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/health/storage", nil))
	var body storageHealthResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode: %v (%s)", err, rec.Body.String())
	}
	return rec.Code, body
}

func TestStorageHealthWritesAndThrottles(t *testing.T) {
	store := &fakeToucher{}
	keepAlive := NewStorageKeepAlive(store)
	now := time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC)
	keepAlive.now = func() time.Time { return now }
	deps := Dependencies{Postgres: &fakePostgres{}, Redis: &fakeRedis{}, StorageKeepAlive: keepAlive}

	code, body := storageHealth(t, deps)
	if code != http.StatusOK || body.Storage != "ok" || body.CheckedAt == "" {
		t.Fatalf("got %d %+v", code, body)
	}
	if store.saves != 1 || store.files[keepAliveKey] == nil {
		t.Fatalf("expected one write of %s, got %d", keepAliveKey, store.saves)
	}

	// A second call within the window does not write again.
	now = now.Add(5 * time.Minute)
	if code, _ := storageHealth(t, deps); code != http.StatusOK || store.saves != 1 {
		t.Fatalf("expected no new write, got code %d saves %d", code, store.saves)
	}
	// After the window it writes again.
	now = now.Add(10 * time.Minute)
	if storageHealth(t, deps); store.saves != 2 {
		t.Fatalf("expected a new write, got %d", store.saves)
	}
}

func TestStorageHealthReportsFailures(t *testing.T) {
	store := &fakeToucher{saveErr: errors.New("project paused")}
	deps := Dependencies{Postgres: &fakePostgres{}, Redis: &fakeRedis{}, StorageKeepAlive: NewStorageKeepAlive(store)}

	code, body := storageHealth(t, deps)
	if code != http.StatusServiceUnavailable || body.Storage != "error" || body.Postgres != "ok" {
		t.Fatalf("got %d %+v", code, body)
	}
	// A failure is retried on the next call, not cached.
	if storageHealth(t, deps); store.saves != 2 {
		t.Fatalf("expected a retry, got %d writes", store.saves)
	}

	code, body = storageHealth(t, Dependencies{})
	if code != http.StatusServiceUnavailable || body.Storage != "not configured" {
		t.Fatalf("without a store: got %d %+v", code, body)
	}
}
