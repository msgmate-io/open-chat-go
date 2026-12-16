package providerregistry

import (
	"net/http"
	"testing"
)

// ci#1672: only openrouter is enabled for harness attribution for now, and the
// values are the stable public ones OpenRouter uses to identify this harness.
func TestAttributionHeadersOnlyForEnabledProviders(t *testing.T) {
	headers := AttributionHeaders("openrouter")
	if headers == nil {
		t.Fatalf("expected attribution headers for openrouter, got nil")
	}
	if got := headers["HTTP-Referer"]; got != "https://msgmate.io" {
		t.Fatalf("HTTP-Referer = %q, want %q", got, "https://msgmate.io")
	}
	if got := headers["X-OpenRouter-Title"]; got != "Open-Chat-Go (Msgmate.io)" {
		t.Fatalf("X-OpenRouter-Title = %q, want %q", got, "Open-Chat-Go (Msgmate.io)")
	}
	if len(headers) != 2 {
		t.Fatalf("unexpected extra attribution headers: %v", headers)
	}
}

// Backend names are normalized, so a mixed-case registration still attributes.
func TestAttributionHeadersNormalizeBackendName(t *testing.T) {
	headers := AttributionHeaders("  OpenRouter ")
	if headers == nil || headers["X-OpenRouter-Title"] == "" {
		t.Fatalf("expected openrouter attribution for a normalized name, got %v", headers)
	}
}

// Every other backend must keep sending untouched requests.
func TestAttributionHeadersDisabledForOtherBackends(t *testing.T) {
	for _, backend := range []string{"openai", "anthropic", "litellm", "msgmate_cluster", "", "unknown", "openai_fallback"} {
		if headers := AttributionHeaders(backend); headers != nil {
			t.Fatalf("backend %q must not carry attribution headers, got %v", backend, headers)
		}
	}
}

// The documented budget fallback provider (ci#1288) may point at a different
// host, so it is not attributed by identity of its primary.
func TestAttributionHeadersDoNotFollowTheBudgetFallback(t *testing.T) {
	if headers := AttributionHeaders("openrouter" + FallbackBackendSuffix); headers != nil {
		t.Fatalf("openrouter budget fallback must not be attributed blindly, got %v", headers)
	}
}

// The returned map is a copy: callers cannot corrupt the shared table.
func TestAttributionHeadersReturnsACopy(t *testing.T) {
	first := AttributionHeaders("openrouter")
	first["X-OpenRouter-Title"] = "tampered"

	second := AttributionHeaders("openrouter")
	if got := second["X-OpenRouter-Title"]; got != "Open-Chat-Go (Msgmate.io)" {
		t.Fatalf("attribution table was mutated through the returned map: %q", got)
	}
}

func TestApplyAttributionSetsHeadersPerBackend(t *testing.T) {
	openrouterReq, _ := http.NewRequest(http.MethodPost, "https://openrouter.ai/api/v1/chat/completions", nil)
	ApplyAttribution(openrouterReq, "openrouter")
	if got := openrouterReq.Header.Get("HTTP-Referer"); got != "https://msgmate.io" {
		t.Fatalf("openrouter HTTP-Referer = %q", got)
	}
	if got := openrouterReq.Header.Get("X-OpenRouter-Title"); got != "Open-Chat-Go (Msgmate.io)" {
		t.Fatalf("openrouter X-OpenRouter-Title = %q", got)
	}

	openaiReq, _ := http.NewRequest(http.MethodPost, "https://api.openai.com/v1/chat/completions", nil)
	ApplyAttribution(openaiReq, "openai")
	if got := openaiReq.Header.Get("HTTP-Referer"); got != "" {
		t.Fatalf("openai request must not carry HTTP-Referer, got %q", got)
	}
	if got := openaiReq.Header.Get("X-OpenRouter-Title"); got != "" {
		t.Fatalf("openai request must not carry X-OpenRouter-Title, got %q", got)
	}

	// Nil requests are tolerated so the request builders can call this directly.
	ApplyAttribution(nil, "openrouter")
}
