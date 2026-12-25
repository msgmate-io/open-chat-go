package admin

import (
	"backend/integrationsettings"
	"backend/runtimecfg"
	"backend/server/util"
	"backend/servicecontrol"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"git.msgmate.io/open-chat/open-chat-go-integration-interface/integrationinterface"
	"golang.org/x/crypto/bcrypt"
)

// settingsDefinitions returns the registered integration definitions. It uses
// the interface registry directly (rather than backend/integrations) to avoid
// an import cycle with integration packages that import backend/api/user.
func settingsDefinitions() []integrationinterface.Definition {
	return integrationsettings.ConfigDefinitions()
}

type revealIntegrationSettingsRequest struct {
	Password string `json:"password"`
}

type saveIntegrationSettingsRequest struct {
	Values map[string]*string `json:"values"`
}

type saveIntegrationSettingsResponse struct {
	Deployment      integrationsettings.DeploymentInfo      `json:"deployment"`
	Integration     integrationsettings.IntegrationSnapshot `json:"integration"`
	RestartRequired bool                                    `json:"restart_required"`
	Persisted       bool                                    `json:"persisted"`
	PersistError    string                                  `json:"persist_error,omitempty"`
	RemotePersisted bool                                    `json:"remote_persisted"`
	RemoteTarget    string                                  `json:"remote_target,omitempty"`
	RemoteError     string                                  `json:"remote_error,omitempty"`
}

type restartServerResponse struct {
	Status     string                             `json:"status"`
	Deployment integrationsettings.DeploymentInfo `json:"deployment"`
	Message    string                             `json:"message,omitempty"`
}

func requireAdmin(w http.ResponseWriter, r *http.Request) bool {
	_, user, err := util.GetDBAndUser(r)
	if err != nil || user == nil {
		http.Error(w, "Unable to get database or user", http.StatusBadRequest)
		return false
	}
	if !user.IsAdmin {
		http.Error(w, "User is not an admin", http.StatusForbidden)
		return false
	}
	return true
}

// requireAdminPassword enforces an authenticated admin session *and* a fresh
// password confirmation. The request body must be a JSON object with a
// "password" field, matching the reveal/download endpoints.
func requireAdminPassword(w http.ResponseWriter, r *http.Request) bool {
	_, user, err := util.GetDBAndUser(r)
	if err != nil || user == nil {
		http.Error(w, "Unable to get database or user", http.StatusBadRequest)
		return false
	}
	if !user.IsAdmin {
		http.Error(w, "User is not an admin", http.StatusForbidden)
		return false
	}

	payload := revealIntegrationSettingsRequest{}
	if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
		http.Error(w, "Invalid JSON", http.StatusBadRequest)
		return false
	}
	payload.Password = strings.TrimSpace(payload.Password)
	if payload.Password == "" {
		http.Error(w, "password is required", http.StatusBadRequest)
		return false
	}
	// An account provisioned without a local password (identity-provider or
	// bridge sign-in) can never match a password confirmation. Report that
	// state explicitly instead of the misleading "invalid password", so the
	// operator knows to set the bootstrap credentials rather than retry.
	if strings.TrimSpace(user.PasswordHash) == "" {
		http.Error(w, "admin account has no local password set (identity-provider sign-in); set the bootstrap admin credentials to enable password confirmation", http.StatusConflict)
		return false
	}
	if err := bcrypt.CompareHashAndPassword([]byte(user.PasswordHash), []byte(payload.Password)); err != nil {
		http.Error(w, "invalid password", http.StatusUnauthorized)
		return false
	}
	return true
}

func writeJSON(w http.ResponseWriter, status int, payload interface{}) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

// ListIntegrationSettings returns deployment capabilities and masked settings
// for every integration that declares runtime env vars.
//
//	@Summary      List integration settings
//	@Description  Returns deployment capabilities and masked settings for every integration that declares runtime env vars.
//	@Tags         admin
//	@Produce      json
//	@Success      200 {object} integrationsettings.IntegrationSettingsListResponse
//	@Router       /api/v1/admin/integration-settings [get]
func ListIntegrationSettings(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if !requireAdmin(w, r) {
		return
	}
	writeJSON(w, http.StatusOK, integrationsettings.IntegrationSettingsListResponse{
		Deployment:   integrationsettings.BuildDeploymentInfo(),
		Integrations: integrationsettings.ListSnapshots(settingsDefinitions(), runtimecfg.GetAll(), false),
	})
}

// GetIntegrationSettings returns masked settings for one integration.
//
//	@Summary      Get integration settings
//	@Description  Returns masked settings and field descriptors for one integration.
//	@Tags         admin
//	@Produce      json
//	@Success      200 {object} integrationsettings.IntegrationSettingsDetailResponse
//	@Router       /api/v1/admin/integration-settings/{integration_name} [get]
func GetIntegrationSettings(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if !requireAdmin(w, r) {
		return
	}
	def, ok := integrationsettings.FindDefinition(settingsDefinitions(), r.PathValue("integration_name"))
	if !ok || len(def.RuntimeEnvVars) == 0 {
		http.Error(w, "integration not found", http.StatusNotFound)
		return
	}
	writeJSON(w, http.StatusOK, integrationsettings.IntegrationSettingsDetailResponse{
		Deployment:  integrationsettings.BuildDeploymentInfo(),
		Integration: integrationsettings.BuildIntegrationSnapshot(def, runtimecfg.GetAll(), false),
	})
}

// SaveIntegrationSettings validates and applies runtime values for one
// integration, then attempts to persist them to the active config file.
//
//	@Summary      Save integration settings
//	@Description  Validates, applies, and (when possible) persists runtime values for one integration.
//	@Tags         admin
//	@Accept       json
//	@Produce      json
//	@Success      200 {object} saveIntegrationSettingsResponse
//	@Router       /api/v1/admin/integration-settings/{integration_name} [put]
func SaveIntegrationSettings(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPut {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if !requireAdmin(w, r) {
		return
	}
	def, ok := integrationsettings.FindDefinition(settingsDefinitions(), r.PathValue("integration_name"))
	if !ok || len(def.RuntimeEnvVars) == 0 {
		http.Error(w, "integration not found", http.StatusNotFound)
		return
	}

	payload := saveIntegrationSettingsRequest{}
	if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
		http.Error(w, "Invalid JSON", http.StatusBadRequest)
		return
	}
	if payload.Values == nil {
		http.Error(w, "values is required", http.StatusBadRequest)
		return
	}

	normalized, err := integrationsettings.ValidateValues(def, payload.Values)
	if err != nil {
		var validationErr *integrationsettings.ValidationError
		if errors.As(err, &validationErr) {
			http.Error(w, validationErr.Error(), http.StatusBadRequest)
			return
		}
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	integrationsettings.ApplyValues(def, normalized)

	outcome := integrationsettings.PersistValuesWithRemote(def, normalized)

	writeJSON(w, http.StatusOK, saveIntegrationSettingsResponse{
		Deployment:      outcome.Deployment,
		Integration:     integrationsettings.BuildIntegrationSnapshot(def, runtimecfg.GetAll(), false),
		RestartRequired: true,
		Persisted:       outcome.Persisted,
		PersistError:    outcome.PersistError,
		RemotePersisted: outcome.RemotePersisted,
		RemoteTarget:    outcome.RemoteTarget,
		RemoteError:     outcome.RemoteError,
	})
}

// RevealIntegrationSettings returns unmasked values for one integration after
// the admin re-authenticates with their password.
//
//	@Summary      Reveal integration settings
//	@Description  Reveals unmasked runtime values for one integration after password confirmation.
//	@Tags         admin
//	@Accept       json
//	@Produce      json
//	@Success      200 {object} integrationsettings.IntegrationSettingsDetailResponse
//	@Router       /api/v1/admin/integration-settings/{integration_name}/reveal [post]
func RevealIntegrationSettings(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if !requireAdminPassword(w, r) {
		return
	}

	def, ok := integrationsettings.FindDefinition(settingsDefinitions(), r.PathValue("integration_name"))
	if !ok || len(def.RuntimeEnvVars) == 0 {
		http.Error(w, "integration not found", http.StatusNotFound)
		return
	}

	writeJSON(w, http.StatusOK, integrationsettings.IntegrationSettingsDetailResponse{
		Deployment:  integrationsettings.BuildDeploymentInfo(),
		Integration: integrationsettings.BuildIntegrationSnapshot(def, runtimecfg.GetAll(), true),
	})
}

// RestartServer asks the OS service manager to restart the running server so
// persisted environment changes are picked up.
//
//	@Summary      Restart the server
//	@Description  Asks the OS service manager to restart the server when service-managed; otherwise returns 409.
//	@Tags         admin
//	@Produce      json
//	@Success      202 {object} restartServerResponse
//	@Router       /api/v1/admin/integration-settings/restart [post]
func RestartServer(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if !requireAdmin(w, r) {
		return
	}

	deployment := integrationsettings.BuildDeploymentInfo()
	if !deployment.CanRestart {
		writeJSON(w, http.StatusConflict, restartServerResponse{
			Status:     "unsupported",
			Deployment: deployment,
			Message:    "The server is not managed by an OS service manager. Restart it manually to apply the new settings.",
		})
		return
	}

	go func() {
		time.Sleep(500 * time.Millisecond)
		_ = servicecontrol.Restart()
	}()

	writeJSON(w, http.StatusAccepted, restartServerResponse{
		Status:     "restarting",
		Deployment: deployment,
	})
}

type rawConfigResponse struct {
	Deployment integrationsettings.DeploymentInfo `json:"deployment"`
	Format     string                             `json:"format"`
	YAML       string                             `json:"yaml"`
	Redacted   bool                               `json:"redacted"`
	InMemory   bool                               `json:"in_memory"`
}

type rawConfigValidateRequest struct {
	YAML string `json:"yaml"`
}

type rawConfigValidateResponse struct {
	Valid  bool     `json:"valid"`
	Errors []string `json:"errors"`
}

type rawConfigSaveRequest struct {
	YAML string `json:"yaml"`
}

type rawConfigSaveResponse struct {
	Deployment      integrationsettings.DeploymentInfo `json:"deployment"`
	Persisted       bool                               `json:"persisted"`
	PersistError    string                             `json:"persist_error,omitempty"`
	RestartRequired bool                               `json:"restart_required"`
	RemotePersisted bool                               `json:"remote_persisted"`
	RemoteTarget    string                             `json:"remote_target,omitempty"`
	RemoteError     string                             `json:"remote_error,omitempty"`
}

// GetRawIntegrationSettings returns the active config document as YAML with
// sensitive values masked.
//
//	@Summary      Get raw integration settings
//	@Description  Returns the active config document rendered as YAML with sensitive values masked.
//	@Tags         admin
//	@Produce      json
//	@Success      200 {object} rawConfigResponse
//	@Router       /api/v1/admin/integration-settings/raw [get]
func GetRawIntegrationSettings(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if !requireAdmin(w, r) {
		return
	}
	writeRawConfigResponse(w, r)
}

// ViewRawIntegrationSettings returns the redacted raw config after the admin
// re-authenticates with their password. Unlike the legacy GET endpoint the
// document body is only released after password confirmation.
//
//	@Summary      View raw integration settings
//	@Description  Returns the active config document as YAML with sensitive values masked, after password confirmation.
//	@Tags         admin
//	@Accept       json
//	@Produce      json
//	@Success      200 {object} rawConfigResponse
//	@Router       /api/v1/admin/integration-settings/raw/view [post]
func ViewRawIntegrationSettings(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if !requireAdminPassword(w, r) {
		return
	}
	writeRawConfigResponse(w, r)
}

func writeRawConfigResponse(w http.ResponseWriter, _ *http.Request) {
	payload, err := buildRawConfigResponse()
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, http.StatusOK, payload)
}

// buildRawConfigResponse renders the active config document as redacted YAML,
// falling back to a synthesized in-memory document when no writable config
// source is available.
func buildRawConfigResponse() (rawConfigResponse, error) {
	deployment := integrationsettings.BuildDeploymentInfo()
	defs := settingsDefinitions()
	values := runtimecfg.GetAll()

	root, format, err := integrationsettings.LoadConfigDocument(runtimecfg.GetConfigSource())
	inMemory := false
	if err != nil {
		if !errors.Is(err, integrationsettings.ErrNotPersistable) {
			return rawConfigResponse{}, err
		}
		root = integrationsettings.BuildRuntimeConfigDocument(defs, values)
		format = deployment.ConfigFormat
		inMemory = true
	}

	redacted := integrationsettings.RedactConfig(root, values, defs)
	rendered, err := integrationsettings.RenderConfigYAML(redacted)
	if err != nil {
		return rawConfigResponse{}, err
	}

	return rawConfigResponse{
		Deployment: deployment,
		Format:     format,
		YAML:       string(rendered),
		Redacted:   true,
		InMemory:   inMemory,
	}, nil
}

// ValidateRawIntegrationSettings validates a raw config document without
// persisting it.
//
//	@Summary      Validate raw integration settings
//	@Description  Validates a raw config document and returns the list of problems without persisting.
//	@Tags         admin
//	@Accept       json
//	@Produce      json
//	@Success      200 {object} rawConfigValidateResponse
//	@Router       /api/v1/admin/integration-settings/raw/validate [post]
func ValidateRawIntegrationSettings(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if !requireAdmin(w, r) {
		return
	}

	payload := rawConfigValidateRequest{}
	if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
		http.Error(w, "Invalid JSON", http.StatusBadRequest)
		return
	}

	root, err := integrationsettings.ParseConfigDocument(payload.YAML)
	if err != nil {
		writeJSON(w, http.StatusOK, rawConfigValidateResponse{Valid: false, Errors: []string{err.Error()}})
		return
	}
	errs := integrationsettings.ValidateConfigDocument(root, settingsDefinitions())
	writeJSON(w, http.StatusOK, rawConfigValidateResponse{Valid: len(errs) == 0, Errors: errs})
}

// SaveRawIntegrationSettings validates and persists a raw config document,
// preserving values that were sent back as the redaction sentinel.
//
//	@Summary      Save raw integration settings
//	@Description  Validates and persists a raw config document, restoring redacted values from disk.
//	@Tags         admin
//	@Accept       json
//	@Produce      json
//	@Success      200 {object} rawConfigSaveResponse
//	@Router       /api/v1/admin/integration-settings/raw [put]
func SaveRawIntegrationSettings(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPut {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if !requireAdmin(w, r) {
		return
	}

	payload := rawConfigSaveRequest{}
	if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
		http.Error(w, "Invalid JSON", http.StatusBadRequest)
		return
	}

	// Mirror the config into the deployment-host kubernetes Secret when one is
	// configured (decoupling the config from the Helm release). A read-only
	// local config mount makes the file write fail, so a successful remote
	// persist still counts as persisted.
	result, err := integrationsettings.ApplyRawConfigDocument(runtimecfg.GetConfigSource(), payload.YAML)
	if err != nil {
		var validationErr *integrationsettings.ApplyValidationError
		if errors.As(err, &validationErr) {
			writeJSON(w, http.StatusBadRequest, rawConfigValidateResponse{Valid: false, Errors: validationErr.Errors})
			return
		}
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	writeJSON(w, http.StatusOK, rawConfigSaveResponse{
		Deployment:      result.Deployment,
		Persisted:       result.Persisted,
		PersistError:    result.PersistError,
		RestartRequired: result.RestartRequired,
		RemotePersisted: result.RemotePersisted,
		RemoteTarget:    result.RemoteTarget,
		RemoteError:     result.RemoteError,
	})
}

type rawConfigMutateResponse struct {
	Deployment      integrationsettings.DeploymentInfo `json:"deployment"`
	Persisted       bool                               `json:"persisted"`
	PersistError    string                             `json:"persist_error,omitempty"`
	RestartRequired bool                               `json:"restart_required"`
	RemotePersisted bool                               `json:"remote_persisted"`
	RemoteTarget    string                             `json:"remote_target,omitempty"`
	RemoteError     string                             `json:"remote_error,omitempty"`
}

// rawConfigMutateRequest accepts either the full delta (`set`/`upsert`) or, as a
// convenience, a single `path` + `value` pair that is treated as one set op.
type rawConfigMutateRequest struct {
	integrationsettings.ConfigDelta
	Path  string      `json:"path,omitempty"`
	Value interface{} `json:"value,omitempty"`
}

// MutateRawIntegrationSettings applies a small, non-secret config delta (one or
// more `set`/`upsert` operations) onto the active config document and persists
// it. It mirrors the CI config-delta publisher's format so an administrator can
// update a single value (for example a long kubeconfig anchor) from an
// externally authenticated CLI without shipping the whole config.
//
//	@Summary      Mutate raw integration settings
//	@Description  Applies set/upsert operations onto the active config document and persists the result.
//	@Tags         admin
//	@Accept       json
//	@Produce      json
//	@Success      200 {object} rawConfigMutateResponse
//	@Success      400 {object} rawConfigValidateResponse
//	@Router       /api/v1/admin/integration-settings/mutate [post]
func MutateRawIntegrationSettings(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if !requireAdmin(w, r) {
		return
	}

	payload := rawConfigMutateRequest{}
	if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
		http.Error(w, "Invalid JSON", http.StatusBadRequest)
		return
	}
	delta := payload.ConfigDelta
	if delta.Empty() && strings.TrimSpace(payload.Path) != "" {
		delta.Set = []integrationsettings.ConfigSetOp{{Path: strings.TrimSpace(payload.Path), Value: payload.Value}}
	}
	if delta.Empty() {
		http.Error(w, "at least one set or upsert operation (or a path/value pair) is required", http.StatusBadRequest)
		return
	}

	result, err := integrationsettings.SetConfigDelta(runtimecfg.GetConfigSource(), delta)
	if err != nil {
		var validationErr *integrationsettings.ApplyValidationError
		if errors.As(err, &validationErr) {
			writeJSON(w, http.StatusBadRequest, rawConfigValidateResponse{Valid: false, Errors: validationErr.Errors})
			return
		}
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	writeJSON(w, http.StatusOK, rawConfigMutateResponse{
		Deployment:      result.Deployment,
		Persisted:       result.Persisted,
		PersistError:    result.PersistError,
		RestartRequired: result.RestartRequired,
		RemotePersisted: result.RemotePersisted,
		RemoteTarget:    result.RemoteTarget,
		RemoteError:     result.RemoteError,
	})
}

// DownloadRawIntegrationSettings streams the raw config file after the admin
// re-authenticates with their password.
//
//	@Summary      Download raw integration settings
//	@Description  Streams the raw config file after password confirmation.
//	@Tags         admin
//	@Accept       json
//	@Produce      application/octet-stream
//	@Success      200 {file} file
//	@Router       /api/v1/admin/integration-settings/raw/download [post]
func DownloadRawIntegrationSettings(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if !requireAdminPassword(w, r) {
		return
	}

	source := strings.TrimSpace(runtimecfg.GetConfigSource())
	if source == "" || strings.HasPrefix(source, "inline") {
		http.Error(w, "no persistable config file", http.StatusConflict)
		return
	}
	raw, err := os.ReadFile(source)
	if err != nil {
		http.Error(w, "no persistable config file", http.StatusConflict)
		return
	}

	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", filepath.Base(source)))
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "application/octet-stream")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(raw)
}
