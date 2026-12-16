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
//     (`X-Title` is the still-supported legacy alias).
//
// This file is the single place that knows which backends get those headers:
// `providerAttribution` lists one entry per provider that supports app
// attribution, and every other backend keeps sending untouched requests. Only
// `openrouter` is enabled for now; adding another provider is one entry here.
package providerregistry

import "net/http"

// Provider identification sent along with attributed requests. These are not
// secrets: they are the same public values any OpenRouter app registration
// carries, and they only ever name this harness.
const (
	// AttributionReferer is the public URL OpenRouter uses as the app's unique
	// identifier. It must be stable, otherwise the usage splits across apps.
	AttributionReferer = "https://msgmate.io"
	// AttributionTitle is the harness display name shown in provider analytics.
	AttributionTitle = "Open-Chat-Go (Msgmate.io)"
)

// providerAttribution maps a normalized backend name to the attribution headers
// that backend understands. A backend that is absent from this table (or maps
// to an empty map) receives no attribution headers at all.
func providerAttribution() map[string]map[string]string {
	return map[string]map[string]string{
		"openrouter": {
			"HTTP-Referer":       AttributionReferer,
			"X-OpenRouter-Title": AttributionTitle,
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
// provider request. It is a no-op for backends without attribution support, so
// the request builders can call it unconditionally.
func ApplyAttribution(req *http.Request, backend string) {
	if req == nil {
		return
	}
	for name, value := range AttributionHeaders(backend) {
		req.Header.Set(name, value)
	}
}
