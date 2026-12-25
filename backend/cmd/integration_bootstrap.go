package cmd

import (
	"context"
	"fmt"
	"os"

	"backend/integrations"
	"backend/runtimecfg"

	"git.msgmate.io/open-chat/open-chat-go-integration-interface/integrationinterface"
	"gorm.io/gorm"
)

// applyIntegrationBootstrapHooks invokes the optional startup bootstrap hook
// declared by loaded integrations. Integrations that adopt
// integrationinterface.Definition.Bootstrap own their own bootstrap decoding
// instead of the core server hardcoding per-integration wiring and build tags.
func applyIntegrationBootstrapHooks(ctx context.Context, DB *gorm.DB, adminUsername string) error {
	bootstrap := runtimecfg.GetOpenChatBootstrap()
	for _, decl := range integrations.BootstrapDeclarations() {
		if decl.Bootstrap == nil {
			continue
		}
		var config map[string]interface{}
		if section, ok := bootstrap.IntegrationBootstrap[decl.IntegrationName]; ok {
			config = section
		}
		var integrationConfig map[string]map[string]interface{}
		if bootstrap.IntegrationConfig != nil {
			integrationConfig = map[string]map[string]interface{}{}
			for name, section := range bootstrap.IntegrationConfig {
				if section != nil {
					integrationConfig[name] = section
				}
			}
		}
		sources := integrationinterface.BootstrapSources{
			DB:            DB,
			AdminUsername: adminUsername,
			Config:        config,
			Integrations:  integrationConfig,
			Env:           os.LookupEnv,
		}
		if err := decl.Bootstrap(ctx, sources); err != nil {
			return fmt.Errorf("integration %s bootstrap: %w", decl.IntegrationName, err)
		}
	}
	return nil
}
