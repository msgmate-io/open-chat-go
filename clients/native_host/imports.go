package nativehost

import (
	"encoding/json"
	"fmt"
	"net"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// ImportedConfig is the parsed result of a host configuration JSON file. The
// native shells hand the raw file to the host core so the same validation runs
// on every platform.
type ImportedConfig struct {
	HostURL    string            `json:"hostUrl"`
	Label      string            `json:"label,omitempty"`
	RuntimeEnv map[string]string `json:"runtimeEnv,omitempty"`
	ParseError string            `json:"parseError,omitempty"`
	RawContent string            `json:"rawContent,omitempty"`
}

// ParseImportedConfig accepts the configuration documents the server project
// already emits. It looks for a host in this order: upstreamUrl/hostUrl/host/
// baseUrl, then HOST(+PORT), then env/runtimeEnv.OPEN_CHAT_HOST or HOST.
//
// json.Unmarshal rejects the trailing-comma/comment variants the mobile parser
// also rejected, so a malformed document degrades to ParseError rather than a
// panic.
func ParseImportedConfig(raw string) ImportedConfig {
	result := ImportedConfig{RawContent: raw}
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		result.ParseError = "Invalid JSON: empty document"
		return result
	}

	var root map[string]interface{}
	if err := json.Unmarshal([]byte(trimmed), &root); err != nil {
		result.ParseError = err.Error()
		return result
	}

	if label := firstString(root, "label", "name", "serverLabel"); label != "" {
		result.Label = label
	}
	result.RuntimeEnv = runtimeEnvFromImport(root)

	portHint := firstString(root, "PORT", "port")
	for _, key := range []string{"upstreamUrl", "hostUrl", "host", "baseUrl"} {
		if value := firstString(root, key); value != "" {
			result.HostURL = canonicalizeImportedHostURL(normalizeImportedHostURL(value, portHint))
			return result
		}
	}

	if host := firstString(root, "HOST"); host != "" {
		result.HostURL = canonicalizeImportedHostURL(normalizeImportedHostURL(host, portHint))
		return result
	}

	for _, envKey := range []string{"env", "runtimeEnv"} {
		env, ok := root[envKey].(map[string]interface{})
		if !ok {
			continue
		}
		host := firstString(env, "OPEN_CHAT_HOST", "HOST")
		if host == "" {
			continue
		}
		envPort := firstString(env, "OPEN_CHAT_PORT", "PORT")
		result.HostURL = canonicalizeImportedHostURL(normalizeImportedHostURL(host, envPort))
		return result
	}

	result.ParseError = "No supported host key found. Supported keys: upstreamUrl, hostUrl, host, baseUrl, HOST(+PORT), env.OPEN_CHAT_HOST, env.HOST(+PORT), runtimeEnv.OPEN_CHAT_HOST, runtimeEnv.HOST(+PORT)"
	return result
}

func firstString(obj map[string]interface{}, keys ...string) string {
	for _, key := range keys {
		value, ok := obj[key]
		if !ok {
			continue
		}
		switch typed := value.(type) {
		case string:
			if trimmed := strings.TrimSpace(typed); trimmed != "" {
				return trimmed
			}
		case float64:
			return strconv.FormatFloat(typed, 'f', -1, 64)
		case bool:
			return strconv.FormatBool(typed)
		}
	}
	return ""
}

func runtimeEnvFromImport(root map[string]interface{}) map[string]string {
	for _, key := range []string{"runtimeEnv", "env"} {
		env, ok := root[key].(map[string]interface{})
		if !ok || len(env) == 0 {
			continue
		}
		result := make(map[string]string, len(env))
		for rawKey, rawValue := range env {
			normalized := strings.ToUpper(strings.TrimSpace(rawKey))
			if normalized == "" {
				continue
			}
			switch typed := rawValue.(type) {
			case string:
				result[normalized] = strings.TrimSpace(typed)
			case float64:
				result[normalized] = strconv.FormatFloat(typed, 'f', -1, 64)
			case bool:
				result[normalized] = strconv.FormatBool(typed)
			default:
				encoded, err := json.Marshal(typed)
				if err == nil {
					result[normalized] = string(encoded)
				}
			}
		}
		if len(result) > 0 {
			return result
		}
	}
	return nil
}

func normalizeImportedHostURL(raw string, portHint string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	withScheme := trimmed
	if !strings.HasPrefix(trimmed, "http://") && !strings.HasPrefix(trimmed, "https://") {
		lower := strings.ToLower(trimmed)
		isLoopback := strings.HasPrefix(lower, "localhost") ||
			strings.HasPrefix(lower, "127.0.0.1") ||
			strings.HasPrefix(lower, "[::1]") ||
			lower == "::1"
		if isLoopback {
			withScheme = "http://" + trimmed
		} else {
			withScheme = "https://" + trimmed
		}
	}
	port := strings.TrimSpace(portHint)
	if port == "" {
		return withScheme
	}
	parsedPort, err := strconv.Atoi(port)
	if err != nil || parsedPort < 1 || parsedPort > 65535 {
		return withScheme
	}
	parsed, err := url.Parse(withScheme)
	if err != nil || parsed.Host == "" || parsed.Port() != "" {
		return withScheme
	}
	parsed.Host = net.JoinHostPort(parsed.Hostname(), strconv.Itoa(parsedPort))
	return parsed.String()
}

func canonicalizeImportedHostURL(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	parsed, err := url.Parse(trimmed)
	if err != nil {
		return trimmed
	}
	if strings.ToLower(parsed.Scheme) != "http" {
		return trimmed
	}
	host := strings.ToLower(parsed.Hostname())
	if host != "localhost" && host != "127.0.0.1" && host != "::1" {
		return trimmed
	}
	port := parsed.Port()
	if port == "" {
		port = "80"
	}
	if port == "1984" {
		return DefaultLocalServerURL
	}
	return trimmed
}

// PendingSharedItem is one item handed to the app by the operating system
// (Android share sheet, desktop "Open with" or drag and drop). The host core
// stores it in memory only; the web UI reads it on the share page.
type PendingSharedItem struct {
	Index    int    `json:"index"`
	Name     string `json:"name"`
	MimeType string `json:"mimeType"`
	Size     int64  `json:"size"`
	Kind     string `json:"kind"` // file | link | text
	Text     string `json:"text"`
	IsImage  bool   `json:"isImage"`
	Path     string `json:"-"` // local file path, never exposed to the page
}

// PendingSharedFiles holds the most recent OS hand-off. A later hand-off
// replaces the previous one, matching the mobile share-sheet behaviour.
type PendingSharedFiles struct {
	Items     []PendingSharedItem `json:"items"`
	AddedAt   int64               `json:"addedAtUnixMs"`
	maxBytes  int64
	maxCount  int
	contentFn func(item PendingSharedItem, maxBytes int64) (string, error)
}

// NewPendingSharedFiles creates an empty hand-off buffer.
func NewPendingSharedFiles() *PendingSharedFiles {
	return &PendingSharedFiles{maxBytes: 50 << 20, maxCount: 32}
}

// Set replaces the pending items after filtering oversized entries.
func (p *PendingSharedFiles) Set(items []PendingSharedItem) []PendingSharedItem {
	filtered := make([]PendingSharedItem, 0, len(items))
	for index, item := range items {
		if len(filtered) >= p.maxCount {
			break
		}
		if item.Kind == "file" && p.maxBytes > 0 && item.Size > p.maxBytes {
			continue
		}
		item.Index = index
		filtered = append(filtered, item)
	}
	p.Items = filtered
	p.AddedAt = time.Now().UnixMilli()
	return filtered
}

// Clear drops the current hand-off.
func (p *PendingSharedFiles) Clear() {
	p.Items = nil
	p.AddedAt = 0
}

// Items returns a copy of the pending list.
func (p *PendingSharedFiles) Snapshot() []PendingSharedItem {
	out := make([]PendingSharedItem, len(p.Items))
	copy(out, p.Items)
	return out
}

func fmtImportError(err error) string {
	if err == nil {
		return ""
	}
	return fmt.Sprintf("%v", err)
}
