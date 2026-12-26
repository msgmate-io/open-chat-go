package agentdefaults

import (
	"testing"

	"git.msgmate.io/open-chat/open-chat-go-integration-interface/integrationinterface"
)

// Test fixtures: a definition that only implements AgentConfig sorts before the
// definition that owns the agent-default hooks, exactly like harness_in_harness
// before msgmate_coder in the full private profile (ci#1931).
func init() {
	integrationinterface.MustRegister(integrationinterface.Definition{
		Name: "aa_test_config_only_shadow",
		AgentConfig: func(config map[string]interface{}) bool {
			shadow, _ := config["shadow_agent"].(bool)
			return shadow
		},
	})
	integrationinterface.MustRegister(integrationinterface.Definition{
		Name: "ab_test_agent_defaults",
		AgentConfig: func(config map[string]interface{}) bool {
			agent, _ := config["test_agent"].(bool)
			return agent
		},
		AgentDefaults: func(config map[string]interface{}) map[string]interface{} {
			out := make(map[string]interface{}, len(config)+1)
			for key, value := range config {
				out[key] = value
			}
			out["test_bot_default"] = true
			return out
		},
		AgentInteractionDefaults: func(config map[string]interface{}, tools, tags []string, toolInit, overrides map[string]interface{}) map[string]interface{} {
			out := make(map[string]interface{}, len(config)+1)
			for key, value := range config {
				out[key] = value
			}
			out["test_interaction_default"] = true
			return out
		},
		AgentChatSetup: func(config map[string]interface{}, tags []string, toolInit map[string]interface{}) map[string]interface{} {
			out := make(map[string]interface{}, len(config)+1)
			for key, value := range config {
				out[key] = value
			}
			out["test_chat_setup"] = true
			return out
		},
		AgentInteractionTags: func(config map[string]interface{}, botName string, explicit []string) []string {
			return append(append([]string{}, explicit...), "test-agent-tag")
		},
	})
}

func TestConfigOnlyDefinitionDoesNotShadowAgentDefaults(t *testing.T) {
	applied, ok := ApplyAgentDefaults(map[string]interface{}{"test_agent": true})
	if !ok {
		t.Fatal("expected an AgentDefaults hook to be found")
	}
	if applied["test_bot_default"] != true {
		t.Fatalf("AgentDefaults was shadowed by an AgentConfig-only definition: %#v", applied)
	}

	interaction, ok := ApplyAgentInteractionDefaults(map[string]interface{}{"test_agent": true}, nil, nil, nil, nil)
	if !ok {
		t.Fatal("expected an AgentInteractionDefaults hook to be found")
	}
	if interaction["test_interaction_default"] != true {
		t.Fatalf("AgentInteractionDefaults was shadowed: %#v", interaction)
	}

	setup, ok := ApplyAgentChatSetup(map[string]interface{}{"test_agent": true}, nil, nil)
	if !ok {
		t.Fatal("expected an AgentChatSetup hook to be found")
	}
	if setup["test_chat_setup"] != true {
		t.Fatalf("AgentChatSetup was shadowed: %#v", setup)
	}

	tags, ok := ApplyAgentInteractionTags(map[string]interface{}{"test_agent": true}, "bot", []string{"explicit"})
	if !ok {
		t.Fatal("expected an AgentInteractionTags hook to be found")
	}
	if len(tags) != 2 || tags[0] != "explicit" || tags[1] != "test-agent-tag" {
		t.Fatalf("AgentInteractionTags was shadowed: %#v", tags)
	}
}

func TestAgentConfigChecksEveryDeclaringDefinition(t *testing.T) {
	if matched, declared := AgentConfig(map[string]interface{}{"test_agent": true}); !matched || !declared {
		t.Fatalf("expected the later AgentConfig predicate to match, got matched=%v declared=%v", matched, declared)
	}
	if matched, declared := AgentConfig(map[string]interface{}{"shadow_agent": true}); !matched || !declared {
		t.Fatalf("expected the earlier AgentConfig predicate to match, got matched=%v declared=%v", matched, declared)
	}
	if matched, declared := AgentConfig(map[string]interface{}{"plain": true}); matched || !declared {
		t.Fatalf("expected declared=true and matched=false for an unknown config, got matched=%v declared=%v", matched, declared)
	}
}
