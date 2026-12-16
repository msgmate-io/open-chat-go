package nativehost

import (
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
)

// HostAPIPath is the loopback control surface the native shells expose to the
// bundled frontend. It deliberately lives outside /api and /ws so proxy-mode
// servers never forward it to the upstream.
const HostAPIPath = "/__openchat_host/v1"

// hostAPI serves the control surface. Every request must carry the token the
// shell handed to the page at startup; the surface is loopback-only in
// practice, but the token keeps other local processes from driving it.
type hostAPI struct {
	host *Host
}

func (h *Host) hostAPIHandler() http.Handler {
	api := &hostAPI{host: h}
	mux := http.NewServeMux()

	mux.HandleFunc("GET "+HostAPIPath+"/ping", api.ping)
	mux.HandleFunc("GET "+HostAPIPath+"/config", api.getConfig)
	mux.HandleFunc("POST "+HostAPIPath+"/servers", api.addServer)
	mux.HandleFunc("PATCH "+HostAPIPath+"/servers/{id}", api.updateServer)
	mux.HandleFunc("DELETE "+HostAPIPath+"/servers/{id}", api.removeServer)
	mux.HandleFunc("POST "+HostAPIPath+"/servers/{id}/activate", api.activateServer)
	mux.HandleFunc("POST "+HostAPIPath+"/servers/{id}/restart", api.restartServer)
	mux.HandleFunc("GET "+HostAPIPath+"/servers/{id}/logs", api.serverLogs)
	mux.HandleFunc("PUT "+HostAPIPath+"/servers/{id}/runtime-env", api.setRuntimeEnv)
	mux.HandleFunc("GET "+HostAPIPath+"/servers/{id}/opencode-config", api.readOpencodeConfig)
	mux.HandleFunc("PUT "+HostAPIPath+"/servers/{id}/opencode-config", api.setOpencodeConfig)
	mux.HandleFunc("DELETE "+HostAPIPath+"/servers/{id}/opencode-config", api.clearOpencodeConfig)
	mux.HandleFunc("POST "+HostAPIPath+"/servers/{id}/opencode-config/pick", api.pickOpencodeConfig)
	mux.HandleFunc("POST "+HostAPIPath+"/servers/{id}/backup", api.backupServer)
	mux.HandleFunc("POST "+HostAPIPath+"/servers/{id}/reset", api.resetServer)
	mux.HandleFunc("GET "+HostAPIPath+"/runtime-error", api.getRuntimeError)
	mux.HandleFunc("POST "+HostAPIPath+"/runtime-error/clear", api.clearRuntimeError)
	mux.HandleFunc("POST "+HostAPIPath+"/retry", api.retry)
	mux.HandleFunc("GET "+HostAPIPath+"/pending-items", api.pendingItems)
	mux.HandleFunc("POST "+HostAPIPath+"/pending-items", api.setPendingItems)
	mux.HandleFunc("DELETE "+HostAPIPath+"/pending-items", api.clearPendingItems)
	mux.HandleFunc("GET "+HostAPIPath+"/pending-items/{index}/content", api.pendingItemContent)
	mux.HandleFunc("POST "+HostAPIPath+"/imports/parse", api.parseImport)

	return h.authMiddleware(mux)
}

// runAsync acknowledges a mutation that restarts the active runtime and runs
// it after the response is on the wire. Restarting inside the handler would
// deadlock: http.Server.Shutdown waits for the very request that asked for it.
func (h *hostAPI) runAsync(w http.ResponseWriter, serverID string, op func() error) {
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "pending": true})
	go func() {
		if err := op(); err != nil {
			h.host.RecordRuntimeError(serverID, "host-api", err)
		}
	}()
}

// runServerOp keeps non-restarting edits synchronous and defers the ones that
// restart the active server.
func (h *hostAPI) runServerOp(w http.ResponseWriter, serverID string, op func() error) {
	if h.host.ActiveServerID() == serverID {
		h.runAsync(w, serverID, op)
		return
	}
	if err := op(); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (h *Host) authMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		token := r.Header.Get("X-OpenChat-Host-Token")
		if token == "" {
			if auth := r.Header.Get("Authorization"); strings.HasPrefix(auth, "Bearer ") {
				token = strings.TrimPrefix(auth, "Bearer ")
			}
		}
		if subtle.ConstantTimeCompare([]byte(token), []byte(h.token)) != 1 {
			writeJSON(w, http.StatusUnauthorized, map[string]any{
				"ok":      false,
				"message": "invalid host token",
			})
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (h *hostAPI) ping(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":      true,
		"kind":    "nativehost",
		"baseUrl": h.host.BaseURL(),
	})
}

func (h *hostAPI) getConfig(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, h.host.Config())
}

type serverPayload struct {
	URL                  string            `json:"url"`
	Label                string            `json:"label"`
	RouteAPIWSToUpstream bool              `json:"routeApiWsToUpstream"`
	RouteProxy           *bool             `json:"routeProxy,omitempty"`
	RuntimeEnv           map[string]string `json:"runtimeEnv"`
}

func (p serverPayload) routeProxy() bool {
	if p.RouteProxy != nil {
		return *p.RouteProxy
	}
	return p.RouteAPIWSToUpstream
}

func (h *hostAPI) addServer(w http.ResponseWriter, r *http.Request) {
	var payload serverPayload
	if !decodeBody(w, r, &payload) {
		return
	}
	server, err := h.host.AddServer(payload.Label, payload.URL, payload.routeProxy(), payload.RuntimeEnv)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "serverId": server.ID, "server": server})
}

func (h *hostAPI) updateServer(w http.ResponseWriter, r *http.Request) {
	serverID := r.PathValue("id")
	var payload serverPayload
	if !decodeBody(w, r, &payload) {
		return
	}
	h.runServerOp(w, serverID, func() error {
		return h.host.UpdateServer(serverID, payload.Label, payload.URL, payload.routeProxy(), payload.RuntimeEnv)
	})
}

func (h *hostAPI) removeServer(w http.ResponseWriter, r *http.Request) {
	serverID := r.PathValue("id")
	h.runServerOp(w, serverID, func() error {
		return h.host.RemoveServer(serverID)
	})
}

func (h *hostAPI) activateServer(w http.ResponseWriter, r *http.Request) {
	serverID := r.PathValue("id")
	h.runAsync(w, serverID, func() error {
		return h.host.SetActiveServer(serverID)
	})
}

func (h *hostAPI) restartServer(w http.ResponseWriter, r *http.Request) {
	serverID := r.PathValue("id")
	h.runAsync(w, serverID, func() error {
		return h.host.RestartServer(serverID)
	})
}

func (h *hostAPI) serverLogs(w http.ResponseWriter, r *http.Request) {
	maxLines, _ := strconv.Atoi(r.URL.Query().Get("maxLines"))
	result := h.host.Logs(r.PathValue("id"), maxLines)
	writeJSON(w, http.StatusOK, result)
}

func (h *hostAPI) setRuntimeEnv(w http.ResponseWriter, r *http.Request) {
	var wrapper struct {
		RuntimeEnv map[string]string `json:"runtimeEnv"`
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	env := wrapper.RuntimeEnv
	if err := json.Unmarshal(body, &wrapper); err != nil || env == nil {
		env = map[string]string{}
		if err := json.Unmarshal(body, &env); err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
	}
	serverID := r.PathValue("id")
	h.runServerOp(w, serverID, func() error {
		return h.host.SetRuntimeEnv(serverID, env)
	})
}

func (h *hostAPI) pickOpencodeConfig(w http.ResponseWriter, r *http.Request) {
	serverID := r.PathValue("id")
	h.runServerOp(w, serverID, func() error {
		_, err := h.host.PickOpencodeConfig(serverID)
		return err
	})
}

func (h *hostAPI) setOpencodeConfig(w http.ResponseWriter, r *http.Request) {
	var payload struct {
		Path string `json:"path"`
	}
	if !decodeBody(w, r, &payload) {
		return
	}
	serverID := r.PathValue("id")
	h.runServerOp(w, serverID, func() error {
		return h.host.SetOpencodeConfig(serverID, payload.Path)
	})
}

func (h *hostAPI) clearOpencodeConfig(w http.ResponseWriter, r *http.Request) {
	serverID := r.PathValue("id")
	h.runServerOp(w, serverID, func() error {
		return h.host.ClearOpencodeConfig(serverID)
	})
}

func (h *hostAPI) readOpencodeConfig(w http.ResponseWriter, r *http.Request) {
	maxChars, _ := strconv.Atoi(r.URL.Query().Get("maxChars"))
	name, content, truncated, err := h.host.ReadOpencodeConfig(r.PathValue("id"), maxChars)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":        true,
		"fileName":  name,
		"content":   content,
		"truncated": truncated,
	})
}

func (h *hostAPI) backupServer(w http.ResponseWriter, r *http.Request) {
	serverID := r.PathValue("id")
	h.runServerOp(w, serverID, func() error {
		_, err := h.host.BackupServer(serverID)
		return err
	})
}

func (h *hostAPI) resetServer(w http.ResponseWriter, r *http.Request) {
	serverID := r.PathValue("id")
	h.runServerOp(w, serverID, func() error {
		return h.host.ResetServer(serverID)
	})
}

func (h *hostAPI) getRuntimeError(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "error": h.host.RuntimeError()})
}

func (h *hostAPI) clearRuntimeError(w http.ResponseWriter, _ *http.Request) {
	h.host.ClearRuntimeError()
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (h *hostAPI) retry(w http.ResponseWriter, _ *http.Request) {
	serverID := h.host.ActiveServerID()
	h.host.ClearRuntimeError()
	h.runAsync(w, serverID, func() error {
		return h.host.RetryActiveServer()
	})
}

func (h *hostAPI) pendingItems(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "items": h.host.Pending().Snapshot()})
}

func (h *hostAPI) setPendingItems(w http.ResponseWriter, r *http.Request) {
	var payload struct {
		Items []PendingSharedItem `json:"items"`
	}
	if !decodeBody(w, r, &payload) {
		return
	}
	items := h.host.Pending().Set(payload.Items)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "items": items})
}

func (h *hostAPI) clearPendingItems(w http.ResponseWriter, _ *http.Request) {
	h.host.Pending().Clear()
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (h *hostAPI) pendingItemContent(w http.ResponseWriter, r *http.Request) {
	index, err := strconv.Atoi(r.PathValue("index"))
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	maxBytes, _ := strconv.ParseInt(r.URL.Query().Get("maxBytes"), 10, 64)
	items := h.host.Pending().Snapshot()
	if index < 0 || index >= len(items) {
		writeErr(w, http.StatusNotFound, os.ErrNotExist)
		return
	}
	item := items[index]
	if item.Kind != "file" || strings.TrimSpace(item.Path) == "" {
		writeErr(w, http.StatusBadRequest, os.ErrInvalid)
		return
	}
	if maxBytes <= 0 {
		maxBytes = 5 << 20
	}
	raw, err := os.ReadFile(item.Path)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if int64(len(raw)) > maxBytes {
		raw = raw[:maxBytes]
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":       true,
		"data":     base64.StdEncoding.EncodeToString(raw),
		"name":     item.Name,
		"mimeType": item.MimeType,
		"size":     len(raw),
	})
}

func (h *hostAPI) parseImport(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(io.LimitReader(r.Body, 2<<20))
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	content := string(body)
	var wrapper struct {
		Content string `json:"content"`
	}
	if err := json.Unmarshal(body, &wrapper); err == nil && strings.TrimSpace(wrapper.Content) != "" {
		content = wrapper.Content
	}
	result := ParseImportedConfig(content)
	status := http.StatusOK
	ok := true
	if result.ParseError != "" || result.HostURL == "" {
		ok = false
	}
	writeJSON(w, status, map[string]any{"ok": ok, "result": result})
}

func decodeBody(w http.ResponseWriter, r *http.Request, target any) bool {
	decoder := json.NewDecoder(io.LimitReader(r.Body, 1<<20))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return false
	}
	return true
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func writeErr(w http.ResponseWriter, status int, err error) {
	writeJSON(w, status, map[string]any{"ok": false, "message": err.Error()})
}
