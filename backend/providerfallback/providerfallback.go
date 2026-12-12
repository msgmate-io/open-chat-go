// Package providerfallback routes provider turns to a documented budget
// fallback provider when the deployment's primary provider key has exhausted its
// spend limit (ci#1288).
//
// A per-key spend limit on the deployment key takes every agent turn down at
// once (HTTP 403 `key_limit`), and no amount of per-request retrying fixes it:
// the limit only moves when an operator raises or rotates the key. The
// documented way out of that state is a second key registered as an ordinary
// provider (`OPENROUTER_FALLBACK_API_KEY` -> provider `openrouter_fallback`,
// see providerregistry), plus a rule that a `key_limit` failure marks the
// primary as out of budget for a while so new turns are routed to the fallback.
//
// The selector never reads, stores or returns key material beyond passing the
// value the caller resolved for the fallback provider back to the caller, and it
// never logs a key.
package providerfallback

import (
	"strings"
	"sync"
	"time"

	"backend/providerregistry"
)

// DefaultCooldown is how long a primary provider stays marked as out of budget
// after a `key_limit` failure. It is the slow scale of the operator action
// (raise or rotate the key), so a turn does not wait for the same exhausted key
// on every round-trip.
const DefaultCooldown = 30 * time.Minute

// ProviderRegistry is the part of the provider registry the selector needs. It
// is satisfied by *providerregistry.Registry and stubbed in tests.
type ProviderRegistry interface {
	// BudgetFallbackBackend returns the provider that takes over when primary
	// is out of budget, and whether one is configured at all.
	BudgetFallbackBackend(primary string) (string, bool)
	// FallbackEndpoint resolves the endpoint the fallback provider talks to.
	FallbackEndpoint(primary, fallback, primaryEndpoint string) (string, error)
}

// Selection is the outcome of a routing decision.
type Selection struct {
	// Backend is the provider that serves the turn. For a switched turn this is
	// the fallback provider name; the caller keeps using the primary backend
	// name for wire-format decisions, because a fallback is normally a second
	// key for the same provider host.
	Backend string
	// Endpoint and APIKey are the values the turn must use.
	Endpoint string
	APIKey   string
	// Switched reports whether the primary was replaced by the fallback.
	Switched bool
	// Reason is "primary_key_limit" for a switched turn, "" otherwise. It is
	// secret-free and meant for logs and metadata.
	Reason string
	// Since is when the primary was marked out of budget.
	Since time.Time
}

// Selector remembers which primaries are out of budget and resolves the route of
// a turn. The zero value is not usable; construct it with New.
type Selector struct {
	mu        sync.Mutex
	exhausted map[string]time.Time
	cooldown  time.Duration
	now       func() time.Time
	registry  ProviderRegistry
}

var defaultSelector = New()

// Default returns the process-wide selector the turn runtime uses.
func Default() *Selector { return defaultSelector }

// New builds a selector over the runtime provider registry.
func New() *Selector { return NewWithRegistry(providerregistry.Default()) }

// NewWithRegistry builds a selector over an explicit registry (tests).
func NewWithRegistry(registry ProviderRegistry) *Selector {
	return &Selector{
		exhausted: map[string]time.Time{},
		cooldown:  DefaultCooldown,
		now:       time.Now,
		registry:  registry,
	}
}

// SetCooldown overrides how long a primary stays marked out of budget.
func (s *Selector) SetCooldown(d time.Duration) {
	if s == nil || d <= 0 {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.cooldown = d
}

// SetClock overrides the clock (tests).
func (s *Selector) SetClock(now func() time.Time) {
	if s == nil || now == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.now = now
}

// NoteKeyLimit records that the provider key of primary is out of budget, so
// new turns are routed to the documented fallback provider while the flag is
// set. It is a no-op for a nil selector.
func (s *Selector) NoteKeyLimit(primary string) {
	if s == nil {
		return
	}
	primary = providerregistry.NormalizeName(primary)
	if primary == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.exhausted == nil {
		s.exhausted = map[string]time.Time{}
	}
	s.exhausted[primary] = s.clockLocked()()
}

// Clear drops the out-of-budget flag of primary, which re-prefers it for new
// turns. Operators call it (or the cooldown expires) once the key is restored.
func (s *Selector) Clear(primary string) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.exhausted, providerregistry.NormalizeName(primary))
}

// BudgetExhausted reports whether primary is currently marked out of budget.
func (s *Selector) BudgetExhausted(primary string) bool {
	if s == nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	at, ok := s.exhausted[providerregistry.NormalizeName(primary)]
	if !ok {
		return false
	}
	if s.clockLocked()().Sub(at) >= s.cooldown {
		delete(s.exhausted, providerregistry.NormalizeName(primary))
		return false
	}
	return true
}

func (s *Selector) clockLocked() func() time.Time {
	if s.now == nil {
		s.now = time.Now
	}
	return s.now
}

// Select resolves the provider route of a turn.
//
// primary is the provider name the model configuration resolved (wire format),
// primaryEndpoint/primaryKey are the values the turn would use, and keyFor
// resolves the API key of another provider by name (it must never log the
// value). A switched selection is returned when the primary is out of budget and
// a fallback provider is configured; otherwise the primary values are returned
// unchanged.
func (s *Selector) Select(primary, primaryEndpoint, primaryKey string, keyFor func(string) string) Selection {
	selection := Selection{Backend: primary, Endpoint: primaryEndpoint, APIKey: primaryKey}
	if s == nil || s.registry == nil || !s.BudgetExhausted(primary) {
		return selection
	}
	if strings.HasSuffix(providerregistry.NormalizeName(primary), providerregistry.FallbackBackendSuffix) {
		// No chained fallbacks: a fallback provider that runs out of budget
		// fails the turn instead of walking a chain, which could loop.
		return selection
	}
	fallback, ok := s.registry.BudgetFallbackBackend(primary)
	if !ok || strings.TrimSpace(fallback) == "" || keyFor == nil {
		return selection
	}
	fallbackKey := strings.TrimSpace(keyFor(fallback))
	if fallbackKey == "" {
		// Configured but unusable: keep the primary rather than failing the turn
		// with an unknown key.
		return selection
	}
	endpoint, err := s.registry.FallbackEndpoint(primary, fallback, primaryEndpoint)
	if err != nil || strings.TrimSpace(endpoint) == "" {
		return selection
	}
	s.mu.Lock()
	since := s.exhausted[providerregistry.NormalizeName(primary)]
	s.mu.Unlock()
	return Selection{
		Backend:  fallback,
		Endpoint: endpoint,
		APIKey:   fallbackKey,
		Switched: true,
		Reason:   "primary_key_limit",
		Since:    since,
	}
}

// Metadata renders a secret-free description of the selection for logs and
// message metadata. It never contains a key.
func (s Selection) Metadata() map[string]interface{} {
	meta := map[string]interface{}{"backend": s.Backend, "switched": s.Switched}
	if s.Switched {
		meta["reason"] = s.Reason
		meta["since"] = s.Since.UTC().Format(time.RFC3339)
	}
	return meta
}
