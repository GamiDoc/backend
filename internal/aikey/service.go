package aikey

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/gamidoc/backend/internal/ai"
)

var (
	ErrInvalidKey   = errors.New("the key was refused by the provider")
	ErrKeyFormat    = errors.New("the key does not look like an OpenRouter key")
	ErrModelInvalid = errors.New("model not available")
	ErrCheckFailed  = errors.New("the key could not be checked")
	ErrUnreadable   = errors.New("the stored key cannot be decrypted")
	ErrNoSharedKey  = errors.New("the server key cannot be checked")
)

// Usage is what the provider reports about a key: its free-model requests of the current
// UTC day and its credit spending. Nil fields were not reported.
type Usage struct {
	FreeRequests    *FreeRequests `json:"freeRequests"`
	CreditLimit     *float64      `json:"creditLimit"`
	CreditRemaining *float64      `json:"creditRemaining"`
	UsageToday      float64       `json:"usageToday"`
}

type FreeRequests struct {
	Used      int `json:"used"`
	Limit     int `json:"limit"`
	Remaining int `json:"remaining"`
}

// Verifier checks a key with the provider (before it is stored, and to show its usage).
type Verifier interface {
	Verify(ctx context.Context, apiKey string) (Usage, error)
}

type Service struct {
	repo     Repository
	cipher   *Cipher // nil: user keys disabled
	verifier Verifier
	models   []string
	shared   *sharedKey
	logger   *slog.Logger
}

// NewService: cipher may be nil (no encryption secret), then keys cannot be saved and
// stored ones are ignored. models are the models a user may choose, the first the default.
func NewService(repo Repository, cipher *Cipher, verifier Verifier, models []string) *Service {
	var clean []string
	for _, model := range models {
		if model = strings.TrimSpace(model); model != "" {
			clean = append(clean, model)
		}
	}
	return &Service{repo: repo, cipher: cipher, verifier: verifier, models: clean, logger: slog.Default()}
}

func (s *Service) available() bool {
	return s.cipher != nil && len(s.models) > 0
}

func (s *Service) modelAllowed(model string) bool {
	for _, candidate := range s.models {
		if candidate == model {
			return true
		}
	}
	return false
}

func (s *Service) Status(ctx context.Context, userID string) (Status, error) {
	status := Status{Models: append([]string{}, s.models...), Available: s.available()}
	if status.Models == nil {
		status.Models = []string{}
	}
	stored, err := s.repo.Get(ctx, userID)
	if errors.Is(err, ErrNotFound) {
		return status, nil
	}
	if err != nil {
		return Status{}, err
	}
	updated := stored.UpdatedAt
	status.Configured = true
	status.Provider = stored.Provider
	status.Model = stored.Model
	status.Last4 = stored.Last4
	status.Paused = stored.Paused
	status.UpdatedAt = &updated
	if s.cipher == nil {
		status.Unreadable = true
	} else if _, err := s.cipher.Open(userID, stored.Ciphertext, stored.Nonce); err != nil {
		status.Unreadable = true
	}
	return status, nil
}

// Save checks the key with the provider, then stores it encrypted (active).
func (s *Service) Save(ctx context.Context, userID, apiKey, model string) (Status, error) {
	if !s.available() {
		return Status{}, ErrNoSecret
	}
	apiKey = strings.TrimSpace(apiKey)
	if !strings.HasPrefix(apiKey, "sk-or-") || len(apiKey) < 20 || strings.ContainsAny(apiKey, " \t\r\n") {
		return Status{}, ErrKeyFormat
	}
	if model == "" {
		model = s.models[0]
	}
	if !s.modelAllowed(model) {
		return Status{}, ErrModelInvalid
	}
	if _, err := s.verifier.Verify(ctx, apiKey); err != nil {
		return Status{}, err
	}
	ciphertext, nonce, err := s.cipher.Seal(userID, apiKey)
	if err != nil {
		return Status{}, err
	}
	if err := s.repo.Upsert(ctx, StoredKey{
		UserID:     userID,
		Provider:   ProviderOpenRouter,
		Model:      model,
		Ciphertext: ciphertext,
		Nonce:      nonce,
		Last4:      apiKey[len(apiKey)-4:],
	}); err != nil {
		return Status{}, err
	}
	return s.Status(ctx, userID)
}

// Update pauses or resumes the key, or changes its model (nil: unchanged).
func (s *Service) Update(ctx context.Context, userID string, paused *bool, model *string) (Status, error) {
	stored, err := s.repo.Get(ctx, userID)
	if err != nil {
		return Status{}, err
	}
	nextModel, nextPaused := stored.Model, stored.Paused
	if model != nil {
		if !s.modelAllowed(*model) {
			return Status{}, ErrModelInvalid
		}
		nextModel = *model
	}
	if paused != nil {
		nextPaused = *paused
	}
	if err := s.repo.Update(ctx, userID, nextModel, nextPaused); err != nil {
		return Status{}, err
	}
	return s.Status(ctx, userID)
}

func (s *Service) Delete(ctx context.Context, userID string) error {
	return s.repo.Delete(ctx, userID)
}

// sharedUsageTTL: the server key usage is asked to the provider at most once a minute,
// whatever the number of users looking at it.
const sharedUsageTTL = time.Minute

// sharedKey is the server's own key, whose usage every user may see.
type sharedKey struct {
	apiKey  string
	mu      sync.Mutex
	usage   Usage
	checked time.Time
}

// WithSharedKey lets Service report the usage of the server's own OpenRouter key.
func (s *Service) WithSharedKey(apiKey string) *Service {
	if apiKey = strings.TrimSpace(apiKey); apiKey != "" {
		s.shared = &sharedKey{apiKey: apiKey}
	}
	return s
}

// SharedUsage is the usage of the server key, shared by the users without their own key.
func (s *Service) SharedUsage(ctx context.Context) (Usage, error) {
	if s.shared == nil || len(s.models) == 0 {
		return Usage{}, ErrNoSharedKey
	}
	s.shared.mu.Lock()
	defer s.shared.mu.Unlock()
	if !s.shared.checked.IsZero() && time.Since(s.shared.checked) < sharedUsageTTL {
		return s.shared.usage, nil
	}
	usage, err := s.verifier.Verify(ctx, s.shared.apiKey)
	if err != nil {
		return Usage{}, err
	}
	s.shared.usage, s.shared.checked = usage, time.Now()
	return usage, nil
}

// Usage asks the provider about the user's saved key (also when paused).
func (s *Service) Usage(ctx context.Context, userID string) (Usage, error) {
	if !s.available() {
		return Usage{}, ErrNoSecret
	}
	stored, err := s.repo.Get(ctx, userID)
	if err != nil {
		return Usage{}, err
	}
	apiKey, err := s.cipher.Open(userID, stored.Ciphertext, stored.Nonce)
	if err != nil {
		return Usage{}, ErrUnreadable
	}
	return s.verifier.Verify(ctx, apiKey)
}

// Credentials returns the user's active key for the AI calls; ok is false when the server
// key is to be used (no key, paused, model no longer offered, or keys disabled).
func (s *Service) Credentials(ctx context.Context, userID string) (ai.Credentials, bool) {
	if !s.available() || userID == "" {
		return ai.Credentials{}, false
	}
	stored, err := s.repo.Get(ctx, userID)
	if err != nil {
		if !errors.Is(err, ErrNotFound) {
			s.logger.Error("ai key lookup failed", "user_id", userID, "error", err)
		}
		return ai.Credentials{}, false
	}
	if stored.Paused {
		return ai.Credentials{}, false
	}
	apiKey, err := s.cipher.Open(userID, stored.Ciphertext, stored.Nonce)
	if err != nil {
		// e.g. the encryption secret was changed: the key must be entered again.
		s.logger.Error("ai key cannot be decrypted", "user_id", userID)
		return ai.Credentials{}, false
	}
	model := stored.Model
	if !s.modelAllowed(model) {
		model = s.models[0]
	}
	return ai.Credentials{APIKey: apiKey, Model: model}, true
}

// OpenRouterVerifier asks OpenRouter about the key (GET /key), which costs no credit.
type OpenRouterVerifier struct {
	BaseURL string
	Client  *http.Client
}

func NewOpenRouterVerifier(baseURL string) *OpenRouterVerifier {
	return &OpenRouterVerifier{
		BaseURL: strings.TrimRight(baseURL, "/"),
		Client:  &http.Client{Timeout: 10 * time.Second},
	}
}

func (v *OpenRouterVerifier) Verify(ctx context.Context, apiKey string) (Usage, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, v.BaseURL+"/key", nil)
	if err != nil {
		return Usage{}, err
	}
	req.Header.Set("Authorization", "Bearer "+apiKey)
	resp, err := v.Client.Do(req)
	if err != nil {
		return Usage{}, fmt.Errorf("%w: %v", ErrCheckFailed, err)
	}
	defer resp.Body.Close()
	switch {
	case resp.StatusCode == http.StatusOK:
	case resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden:
		return Usage{}, ErrInvalidKey
	default:
		return Usage{}, fmt.Errorf("%w: status %d", ErrCheckFailed, resp.StatusCode)
	}
	var body struct {
		Data struct {
			Limit          *float64      `json:"limit"`
			LimitRemaining *float64      `json:"limit_remaining"`
			UsageDaily     float64       `json:"usage_daily"`
			FreeRequests   *FreeRequests `json:"free_model_daily_requests"`
		} `json:"data"`
	}
	// The key is valid: a body that cannot be read only leaves the usage empty.
	_ = json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&body)
	return Usage{
		FreeRequests:    body.Data.FreeRequests,
		CreditLimit:     body.Data.Limit,
		CreditRemaining: body.Data.LimitRemaining,
		UsageToday:      body.Data.UsageDaily,
	}, nil
}
