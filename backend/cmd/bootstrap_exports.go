package cmd

import (
	extiface "git.msgmate.io/open-chat/open-chat-go-integration-interface/integrationinterface"
	"gorm.io/gorm"
)

func ApplyBotBootstrapConfigFiles(DB *gorm.DB, paths []string, validateStrength bool) error {
	return applyBotBootstrapConfigFiles(DB, paths, validateStrength)
}

// ApplyBotBootstrapConfigFilesWithInheritableBots is ApplyBotBootstrapConfigFiles
// plus the integration-provided bootstrap bots a declared bot may inherit from
// through `implement_from_bot`. Embedders that know their integration bot
// declarations should call this one so a bot can be defined from an integration
// default bot in the same startup pass.
func ApplyBotBootstrapConfigFilesWithInheritableBots(DB *gorm.DB, paths []string, validateStrength bool, integrationBots []InheritableBotConfig) error {
	return applyBotBootstrapConfigFilesWithInheritance(DB, paths, validateStrength, integrationBots)
}

func ApplyIntegrationBotBootstrapConfigs(DB *gorm.DB, sourcePrefix string, configs []extiface.BotBootstrapConfig, validateStrength bool) error {
	return applyIntegrationBotBootstrapConfigs(DB, sourcePrefix, configs, validateStrength)
}

func SyncBotsInheritingDefaultModelAccess(DB *gorm.DB, defaultBotUsername string, configs []extiface.BotBootstrapConfig) error {
	return syncBotsInheritingDefaultModelAccess(DB, defaultBotUsername, configs)
}

func ApplySSHBootstrapSources(DB *gorm.DB, fallbackOwner string, defaultOwners []string, keySpecs []string, serverSpecs []string) error {
	return applySSHBootstrapSources(DB, fallbackOwner, defaultOwners, keySpecs, serverSpecs, nil, nil)
}

func ApplySSHBootstrapSourcesWithGrants(DB *gorm.DB, fallbackOwner string, defaultOwners []string, keySpecs []string, serverSpecs []string, keyGrantSpecs []string, serverGrantSpecs []string) error {
	return applySSHBootstrapSources(DB, fallbackOwner, defaultOwners, keySpecs, serverSpecs, keyGrantSpecs, serverGrantSpecs)
}

func ApplyOpencodeBootstrapSources(DB *gorm.DB, fallbackOwner string, defaultOwners []string, projectSpecs []string) error {
	return applyOpencodeBootstrapSources(DB, fallbackOwner, defaultOwners, projectSpecs)
}

// ApplyGitBootstrapSources exposes the git bootstrap wiring to mobile/other
// embedders that reuse the cmd package helpers.
func ApplyGitBootstrapSources(DB *gorm.DB, fallbackOwner string, defaultOwners []string, tokenSpecs []string, repositorySpecs []string, workspaceSpecs []string, workspaceGrantSpecs []string) error {
	return applyGitBootstrapSources(DB, fallbackOwner, defaultOwners, tokenSpecs, repositorySpecs, workspaceSpecs, workspaceGrantSpecs, nil)
}

// ApplyGitBootstrapSourcesWithTriggers is ApplyGitBootstrapSources plus the
// `bootstrap.git.triggers` section, so embedders can pre-configure
// notification triggers from configuration.
func ApplyGitBootstrapSourcesWithTriggers(DB *gorm.DB, fallbackOwner string, defaultOwners []string, tokenSpecs []string, repositorySpecs []string, workspaceSpecs []string, workspaceGrantSpecs []string, triggerSpecs []string) error {
	return applyGitBootstrapSources(DB, fallbackOwner, defaultOwners, tokenSpecs, repositorySpecs, workspaceSpecs, workspaceGrantSpecs, triggerSpecs)
}
