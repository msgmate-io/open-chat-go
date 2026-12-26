// Harness attribution (ci#1672).
//
// Some LLM providers let a harness/application identify itself on the wire so
// the provider can attribute spend to it instead of bucketing every request as
// "Unknown". OpenRouter is the first provider that documents such a mechanism
// (https://openrouter.ai/docs/app-attribution) and it uses two plain HTTP
// request headers:
//
//   - `HTTP-Referer` (required): the app URL. It is the primary identifier --
//     without it OpenRouter creates no app page and the usage is unattributed.
//   - `X-OpenRouter-Title`: the app display name shown in rankings/analytics
//     (`X-Title` is the still-supported legacy alias; both are sent).
//
// Normal interaction chats, tool requests and every other call this harness
// makes to an LLM provider are identified as "Open-Chat-Go (Msgmate.io)":
//   - every provider request carries `User-Agent: Open-Chat-Go (Msgmate.io)`,
//     so the harness is identifiable regardless of the provider;
//   - OpenRouter additionally receives the app-attribution headers whenever
//     the request goes to an OpenRouter host (`openrouter.ai` or
//     `*.openrouter.ai`), independent of the configured backend name — custom
//     providers, `OPENROUTER_API_HOST` overrides and the budget fallback key
//     that point at OpenRouter are attributed too.
//
// `providerAttribution` lists the providers that have app-attribution headers;
// every other backend only gets the User-Agent and keeps its request
// otherwise untouched.
package providerregistry

import (
	"net/http"
	"net/url"
	"strings"
)

// Provider identification sent along with attributed requests. These are not
// secrets: they are the same public values any OpenRouter app registration
// carries, and they only ever name this harness.
const (
	// AttributionReferer is the public URL OpenRouter uses as the app's unique
	// identifier. It must be stable, otherwise the usage splits across apps.
	AttributionReferer = "https://msgmate.io"
	// AttributionTitle is the harness display name shown in provider analytics.
	AttributionTitle = "Open-Chat-Go (Msgmate.io)"
	// AttributionUserAgent identifies this harness on every outbound provider
	// request, including providers that do not support app-attribution headers.
	AttributionUserAgent = AttributionTitle
)

// providerAttribution maps a normalized backend name to the attribution headers
// that backend understands. A backend that is absent from this table (or maps
// to an empty map) receives no attribution headers at all.
func providerAttribution() map[string]map[string]string {
	return map[string]map[string]string{
		"openrouter": {
			"HTTP-Referer": AttributionReferer,
			// OpenRouter reads X-OpenRouter-Title; X-Title is the still-supported
			// legacy alias and is sent as well so gateways/tooling that only
			// understand the old name still attribute the app.
			"X-OpenRouter-Title": AttributionTitle,
			"X-Title":            AttributionTitle,
		},
	}
}

// AttributionHeaders returns the outbound attribution headers for a backend, or
// nil when the backend does not support (or is not enabled for) harness
// attribution. The returned map is a copy, so callers cannot mutate the table.
func AttributionHeaders(backend string) map[string]string {
	configured, ok := providerAttribution()[NormalizeName(backend)]
	if !ok || len(configured) == 0 {
		return nil
	}
	headers := make(map[string]string, len(configured))
	for name, value := range configured {
		if value == "" {
			continue
		}
		headers[name] = value
	}
	if len(headers) == 0 {
		return nil
	}
	return headers
}

// ApplyAttribution adds the harness identification headers to an outbound
// provider request: a stable User-Agent naming this harness on every provider
// request, plus the provider's app-attribution headers when the backend
// supports them. It is safe to call for every backend (a backend without
// attribution support only gets the User-Agent; its request is otherwise
// untouched).
func ApplyAttribution(req *http.Request, backend string) {
	if req == nil {
		return
	}
	if strings.TrimSpace(req.Header.Get("User-Agent")) == "" {
		req.Header.Set("User-Agent", AttributionUserAgent)
	}
	for name, value := range AttributionHeaders(backend) {
		req.Header.Set(name, value)
	}
}

// IsOpenRouterEndpoint reports whether an outbound provider endpoint is served
// by OpenRouter (openrouter.ai or a regional/custom *.openrouter.ai host, e.g.
// eu.openrouter.ai). Attribution is decided by the resolved endpoint host as
// well as by the backend name so a deployment that configures OpenRouter as a
// custom provider, through OPENROUTER_API_HOST, or through the budget fallback
// provider is still attributed.
func IsOpenRouterEndpoint(endpoint string) bool {
	trimmed := strings.TrimSpace(endpoint)
	if trimmed == "" {
		return false
	}
	host := ""
	if parsed, err := url.Parse(trimmed); err == nil {
		host = parsed.Hostname()
	}
	if host == "" {
		// Tolerate a bare host/path without a scheme, e.g. "openrouter.ai/api/v1".
		bare := trimmed
		if idx := strings.Index(bare, "://"); idx >= 0 {
			bare = bare[idx+3:]
		}
		if slash := strings.Index(bare, "/"); slash >= 0 {
			bare = bare[:slash]
		}
		if at := strings.LastIndex(bare, "@"); at >= 0 {
			bare = bare[at+1:]
		}
		if colon := strings.Index(bare, ":"); colon >= 0 {
			bare = bare[:colon]
		}
		host = bare
	}
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	return host == "openrouter.ai" || strings.HasSuffix(host, ".openrouter.ai")
}

// ApplyAttributionForEndpoint applies the harness identification for a request
// to a resolved provider endpoint. It is ApplyAttribution plus endpoint-based
// detection: a request sent to an OpenRouter host carries the OpenRouter
// app-attribution headers even when the configured backend name is a custom or
// fallback provider (e.g. a deployment that routes a provider through
// OpenRouter, or the openrouter_fallback budget key pointed at the same host).
// Every other provider still receives only the User-Agent.
func ApplyAttributionForEndpoint(req *http.Request, backend, endpoint string) {
	if req == nil {
		return
	}
	ApplyAttribution(req, backend)
	if IsOpenRouterEndpoint(endpoint) {
		for name, value := range providerAttribution()["openrouter"] {
			if value != "" {
				req.Header.Set(name, value)
			}
		}
	}
}
