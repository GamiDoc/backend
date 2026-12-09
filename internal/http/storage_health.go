package http

import (
	"context"
	"net/http"
	"sync"
	"time"

	"github.com/gamidoc/backend/internal/http/response"
)

// StorageToucher is the object storage seen by the storage health check: it writes and
// reads one small file.
type StorageToucher interface {
	Save(ctx context.Context, key string, data []byte) (string, error)
	Exists(ctx context.Context, key string) (bool, error)
}

// keepAliveKey is the one file the check overwrites.
const keepAliveKey = "health/keepalive.txt"

// storageTouchEvery bounds the real writes: the endpoint is public, so calls in between
// answer with the last result instead of writing again.
const storageTouchEvery = 10 * time.Minute

type storageHealthResponse struct {
	Status    string `json:"status"`
	Storage   string `json:"storage"`
	Postgres  string `json:"postgres"`
	Redis     string `json:"redis"`
	CheckedAt string `json:"checked_at,omitempty"`
}

// StorageKeepAlive writes a small file to the object storage and checks it is there. A
// free Supabase project is paused after a week without activity; an external scheduler
// calling GET /health/storage every day keeps it active (the upload is recorded in the
// Supabase database) and gets a 503 when the storage, Postgres or Redis is down.
type StorageKeepAlive struct {
	store StorageToucher
	now   func() time.Time

	mu        sync.Mutex
	lastTouch time.Time
	lastErr   error
}

func NewStorageKeepAlive(store StorageToucher) *StorageKeepAlive {
	return &StorageKeepAlive{store: store, now: time.Now}
}

// Touch writes and reads the keep-alive file, at most once per storageTouchEvery.
func (k *StorageKeepAlive) Touch(ctx context.Context) (time.Time, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	now := k.now()
	if !k.lastTouch.IsZero() && k.lastErr == nil && now.Sub(k.lastTouch) < storageTouchEvery {
		return k.lastTouch, nil
	}
	err := k.touch(ctx, now)
	k.lastTouch, k.lastErr = now, err
	return now, err
}

func (k *StorageKeepAlive) touch(ctx context.Context, now time.Time) error {
	if _, err := k.store.Save(ctx, keepAliveKey, []byte("GamiDoc keep-alive "+now.UTC().Format(time.RFC3339)+"\n")); err != nil {
		return err
	}
	ok, err := k.store.Exists(ctx, keepAliveKey)
	if err != nil {
		return err
	}
	if !ok {
		return errKeepAliveMissing
	}
	return nil
}

type keepAliveError string

func (e keepAliveError) Error() string { return string(e) }

const errKeepAliveMissing = keepAliveError("keep-alive file not found after writing it")

func storageHealthHandler(deps Dependencies) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
		defer cancel()

		resp := storageHealthResponse{Status: "ok", Storage: "ok", Postgres: "ok", Redis: "ok"}
		if deps.StorageKeepAlive == nil {
			resp.Status, resp.Storage = "error", "not configured"
		} else if checkedAt, err := deps.StorageKeepAlive.Touch(ctx); err != nil {
			if deps.Logger != nil {
				deps.Logger.Error("storage keep-alive failed", "error", err)
			}
			resp.Status, resp.Storage = "error", "error"
		} else {
			resp.CheckedAt = checkedAt.UTC().Format(time.RFC3339)
		}
		if deps.Postgres == nil || deps.Postgres.Ready(ctx) != nil {
			resp.Status, resp.Postgres = "error", "error"
		}
		if deps.Redis == nil || deps.Redis.Ready(ctx) != nil {
			resp.Status, resp.Redis = "error", "error"
		}

		status := http.StatusOK
		if resp.Status != "ok" {
			status = http.StatusServiceUnavailable
		}
		response.WriteJSON(w, status, resp)
	}
}
