// Package sandboxprovider is the public, core-owned seam for temporary
// per-chat sandbox provisioning (ci#1805). The private msgmate_coder hook and
// the public community_coder/community_sandboxes stack share these types via
// the public coder library; this package gives core code a dependency-free
// registry for the active provider without importing any integration.
package sandboxprovider

import (
	"context"
	"errors"
	"sync"

	"gorm.io/gorm"
)

// Request describes a per-chat temporary sandbox the active provider should
// provision.
type Request struct {
	Name              string
	ChatUUID          string
	Template          string
	Image             string
	Backend           string
	WorkspaceSize     string
	Description       string
	Mode              string
	WorkspaceKey      string
	Sensitive         bool
	SensitivityReason string
}

// Sandbox is the provisioned sandbox view returned to the coder runtime.
type Sandbox struct {
	Name                 string
	SSHServerUUID        string
	SSHHost              string
	SSHPort              int
	BackingSandboxUUID   string
	Shared               bool
	NetEnv               map[string]string
	NetEnvNote           string
	NetEnvSetupScript    string
	WorkspaceUser        string
	WorkspaceUID         int
	WorkspaceHome        string
	IsolationSetupScript string
}

// Provider is implemented by a sandbox integration and registered at init.
type Provider interface {
	ProvisionTemporarySandbox(ctx context.Context, db *gorm.DB, ownerUserID uint, req Request) (Sandbox, error)
	DeleteTemporarySandbox(ctx context.Context, db *gorm.DB, ownerUserID uint, backingSandboxUUID string) error
}

var (
	ErrNoProvider         = errors.New("sandboxprovider: no provider registered")
	ErrProviderRegistered = errors.New("sandboxprovider: a provider is already registered")
	ErrNilProvider        = errors.New("sandboxprovider: nil provider")

	mu       sync.RWMutex
	provider Provider
)

// Register installs the provider. Registering nil or a second provider is
// rejected so two sandbox integrations cannot silently shadow each other.
func Register(p Provider) error {
	if p == nil {
		return ErrNilProvider
	}
	mu.Lock()
	defer mu.Unlock()
	if provider != nil {
		return ErrProviderRegistered
	}
	provider = p
	return nil
}

// Current returns the active provider or ErrNoProvider.
func Current() (Provider, error) {
	mu.RLock()
	active := provider
	mu.RUnlock()
	if active == nil {
		return nil, ErrNoProvider
	}
	return active, nil
}

// Clear removes the active provider (used by tests and by stacks that re-init).
func Clear() {
	mu.Lock()
	provider = nil
	mu.Unlock()
}
