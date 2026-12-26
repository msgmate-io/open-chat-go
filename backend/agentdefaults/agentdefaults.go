package agentdefaults

import "git.msgmate.io/open-chat/open-chat-go-integration-interface/integrationinterface"

// Agent-default hooks (ci#394): the coder integration owns the config defaults
// that used to be hardcoded in the core, exposed through the integration
// Definition. A build without such an integration (eg the public core-only
// profile) applies none of them.
//
// Look up each hook independently: integrations can declare different subsets
// of the agent hooks, and Definitions are ordered by name. A definition that
// only implements AgentConfig (for example harness_in_harness) must not shadow
// the coder integration's AgentDefaults / AgentInteractionDefaults /
// AgentChatSetup / AgentInteractionTags hooks (ci#1931).

func definitionWith(match func(integrationinterface.Definition) bool) (integrationinterface.Definition, bool) {
	for _, def := range integrationinterface.List() {
		if match(def) {
			return def, true
		}
	}
	return integrationinterface.Definition{}, false
}

// AgentConfig reports whether config declares an integration agent, and whether
// an integration declares the predicate at all.
func AgentConfig(config map[string]interface{}) (bool, bool) {
	declared := false
	for _, def := range integrationinterface.List() {
		if def.AgentConfig == nil {
			continue
		}
		declared = true
		if def.AgentConfig(config) {
			return true, true
		}
	}
	return false, declared
}

// ApplyAgentDefaults merges the integration's bot-level defaults.
func ApplyAgentDefaults(config map[string]interface{}) (map[string]interface{}, bool) {
	def, ok := definitionWith(func(def integrationinterface.Definition) bool {
		return def.AgentDefaults != nil
	})
	if ok {
		return def.AgentDefaults(config), true
	}
	return config, false
}

// ApplyAgentInteractionDefaults merges the integration's interaction-time
// defaults.
func ApplyAgentInteractionDefaults(config map[string]interface{}, tools, tags []string, toolInit, overrides map[string]interface{}) (map[string]interface{}, bool) {
	def, ok := definitionWith(func(def integrationinterface.Definition) bool {
		return def.AgentInteractionDefaults != nil
	})
	if ok {
		merged := def.AgentInteractionDefaults(config, tools, tags, toolInit, overrides)
		return ReconcileTaskRepo(merged, tags, toolInit), true
	}
	return ReconcileTaskRepo(config, tags, toolInit), false
}

// ApplyAgentChatSetup applies the integration's chat-create-time defaults.
func ApplyAgentChatSetup(config map[string]interface{}, tags []string, toolInit map[string]interface{}) (map[string]interface{}, bool) {
	def, ok := definitionWith(func(def integrationinterface.Definition) bool {
		return def.AgentChatSetup != nil
	})
	if ok {
		merged := def.AgentChatSetup(config, tags, toolInit)
		return ReconcileTaskRepo(merged, tags, toolInit), true
	}
	return ReconcileTaskRepo(config, tags, toolInit), false
}

// ApplyAgentInteractionTags returns the tags the integration adds to an
// interaction.
func ApplyAgentInteractionTags(config map[string]interface{}, botName string, explicit []string) ([]string, bool) {
	def, ok := definitionWith(func(def integrationinterface.Definition) bool {
		return def.AgentInteractionTags != nil
	})
	if ok {
		return def.AgentInteractionTags(config, botName, explicit), true
	}
	return explicit, false
}

// ToolsConfigKey is the shared-config key that lists the tools an agent may
// call.
const ToolsConfigKey = "tools"

// DropEmptyTools returns the config with an empty `tools` list removed, so the
// compiled-in integration defaults fill the full tool set instead of being
// suppressed by an editor-written `tools: []` (ci#617). The input is never
// mutated.
func DropEmptyTools(config map[string]interface{}) map[string]interface{} {
	if config == nil {
		return nil
	}
	raw, exists := config[ToolsConfigKey]
	if !exists || !isEmptyToolList(raw) {
		return config
	}
	out := make(map[string]interface{}, len(config))
	for key, value := range config {
		if key == ToolsConfigKey {
			continue
		}
		out[key] = value
	}
	return out
}

func isEmptyToolList(raw interface{}) bool {
	switch typed := raw.(type) {
	case nil:
		return true
	case []interface{}:
		return len(typed) == 0
	case []string:
		return len(typed) == 0
	default:
		return false
	}
}
