package workqueue

import (
	"fmt"
	"net/url"
	"strings"
)

// DefaultBackendHost is the backend base URL async bot tasks fall back to when
// the resolved backend host is empty. It is deliberately the *same* constant the
// worker's `--backend-host` flag (OPEN_CHAT_HOST) defaults to, so the flag
// default and the task-level fallback cannot drift apart again — the literal
// used to be duplicated in `cmd/worker.go` and in the bot reply task, which
// meant changing one silently left the other behind.
//
// It is a last-resort guard, not a configuration path: it only applies when an
// operator explicitly sets OPEN_CHAT_HOST to an empty value (or clears the flag
// default), so it never overrides a configured host.
const DefaultBackendHost = "http://127.0.0.1:1984"

// BackendHostOrDefault resolves the backend base URL a task should talk to: the
// configured host when it is a dialable base URL, otherwise DefaultBackendHost.
func BackendHostOrDefault(host string) string {
	if HasDialableHost(host) {
		return host
	}
	return DefaultBackendHost
}

// HasDialableHost reports whether host is a base URL with a non-empty authority.
//
// ci#1234: the guard above used to test `host != ""`, which a *host-less* URL
// passes. `--host ""` (or HOST exported empty) makes the server listen on the
// legal and correct `:1984` while the base URL it derives from the same flag
// becomes `http://:1984` — a URL with no host to dial. Every tool call, the
// typed GitHub tools included, funnels through the integration tool bridge built
// from that string, so a single empty host disables the whole agent tool surface
// and `net/http` reports the empty authority as a deadline exceeded, i.e. it
// presents as "all tools timed out" instead of "the base URL is unusable".
func HasDialableHost(host string) bool {
	trimmed := strings.TrimSpace(host)
	if trimmed == "" {
		return false
	}
	parsed, err := url.Parse(trimmed)
	if err != nil {
		return false
	}
	if parsed.Scheme == "" {
		return false
	}
	// url.Parse("http://:1984") yields Host ":1984" (non-empty) with an EMPTY
	// hostname, which is exactly the ci#1234 value; only Hostname() proves there
	// is an authority to dial.
	return parsed.Hostname() != ""
}

// ValidateAdvertisedBaseURL returns an error when baseURL is not a dialable
// base URL, so a server refuses to start while it would advertise an address no
// client can reach (ci#1234). The message names the flag/env knobs only; it
// never echoes configuration values.
func ValidateAdvertisedBaseURL(baseURL string) error {
	if HasDialableHost(baseURL) {
		return nil
	}
	return fmt.Errorf("advertised backend base URL has no host: set --host (HOST) to a dialable address or set --public-base-url (PUBLIC_BASE_URL) to this instance's origin; a host-less base URL makes every integration tool call fail as a timeout")
}
