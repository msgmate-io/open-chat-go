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
	if got := headers["X-Title"]; got != "Open-Chat-Go (Msgmate.io)" {
		t.Fatalf("X-Title = %q, want %q", got, "Open-Chat-Go (Msgmate.io)")
	}
	if len(headers) != 3 {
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
	if got := openrouterReq.Header.Get("User-Agent"); got != AttributionTitle {
		t.Fatalf("openrouter User-Agent = %q", got)
	}

	// Every other provider still identifies the harness through User-Agent but
	// carries no OpenRouter-specific attribution headers.
	openaiReq, _ := http.NewRequest(http.MethodPost, "https://api.openai.com/v1/chat/completions", nil)
	ApplyAttribution(openaiReq, "openai")
	if got := openaiReq.Header.Get("HTTP-Referer"); got != "" {
		t.Fatalf("openai request must not carry HTTP-Referer, got %q", got)
	}
	if got := openaiReq.Header.Get("X-OpenRouter-Title"); got != "" {
		t.Fatalf("openai request must not carry X-OpenRouter-Title, got %q", got)
	}
	if got := openaiReq.Header.Get("X-Title"); got != "" {
		t.Fatalf("openai request must not carry X-Title, got %q", got)
	}
	if got := openaiReq.Header.Get("User-Agent"); got != "Open-Chat-Go (Msgmate.io)" {
		t.Fatalf("openai User-Agent = %q, want Open-Chat-Go (Msgmate.io)", got)
	}

	// Nil requests are tolerated so the request builders can call this directly.
	ApplyAttribution(nil, "openrouter")
}

// The attribution follows the resolved endpoint host too: a custom provider,
// an OPENROUTER_API_HOST override or the budget fallback key pointing at
// OpenRouter is attributed even when the backend name is not "openrouter".
func TestApplyAttributionForEndpointDetectsOpenRouterHost(t *testing.T) {
	cases := []struct {
		name        string
		backend     string
		endpoint    string
		wantAppAttr bool
	}{
		{name: "openrouter backend", backend: "openrouter", endpoint: "https://openrouter.ai/api/v1", wantAppAttr: true},
		{name: "custom backend on openrouter.ai", backend: "my_gateway", endpoint: "https://openrouter.ai/api/v1/chat/completions", wantAppAttr: true},
		{name: "regional openrouter host", backend: "my_gateway", endpoint: "https://eu.openrouter.ai/api/v1", wantAppAttr: true},
		{name: "fallback key on openrouter host", backend: "openrouter_fallback", endpoint: "https://openrouter.ai/api/v1", wantAppAttr: true},
		{name: "bare openrouter host", backend: "my_gateway", endpoint: "openrouter.ai/api/v1", wantAppAttr: true},
		{name: "other provider untouched", backend: "openai", endpoint: "https://api.openai.com/v1", wantAppAttr: false},
		{name: "litellm untouched", backend: "litellm", endpoint: "https://litellm.internal/v1", wantAppAttr: false},
		{name: "lookalike host untouched", backend: "custom", endpoint: "https://openrouter.ai.example.com/v1", wantAppAttr: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req, _ := http.NewRequest(http.MethodPost, "https://example.invalid/chat/completions", nil)
			ApplyAttributionForEndpoint(req, tc.backend, tc.endpoint)
			if got := req.Header.Get("User-Agent"); got != AttributionTitle {
				t.Fatalf("User-Agent = %q, want %q", got, AttributionTitle)
			}
			if tc.wantAppAttr {
				if got := req.Header.Get("HTTP-Referer"); got != AttributionReferer {
					t.Fatalf("HTTP-Referer = %q, want %q", got, AttributionReferer)
				}
				if got := req.Header.Get("X-OpenRouter-Title"); got != AttributionTitle {
					t.Fatalf("X-OpenRouter-Title = %q, want %q", got, AttributionTitle)
				}
				if got := req.Header.Get("X-Title"); got != AttributionTitle {
					t.Fatalf("X-Title = %q, want %q", got, AttributionTitle)
				}
			} else {
				for _, h := range []string{"HTTP-Referer", "X-OpenRouter-Title", "X-Title"} {
					if got := req.Header.Get(h); got != "" {
						t.Fatalf("%s request must not carry %s, got %q", tc.backend, h, got)
					}
				}
			}
		})
	}
	ApplyAttributionForEndpoint(nil, "openrouter", "https://openrouter.ai/api/v1")
}

// A caller-set User-Agent is preserved; the harness only fills an empty one.
func TestApplyAttributionPreservesExplicitUserAgent(t *testing.T) {
	req, _ := http.NewRequest(http.MethodPost, "https://example.invalid", nil)
	req.Header.Set("User-Agent", "custom-client/1.0")
	ApplyAttributionForEndpoint(req, "openai", "https://api.openai.com/v1")
	if got := req.Header.Get("User-Agent"); got != "custom-client/1.0" {
		t.Fatalf("User-Agent was overwritten: %q", got)
	}
}
