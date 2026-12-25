package msgmate

import (
	tooldefs "backend/api/msgmate/tools"
	"encoding/json"
	"strings"
	"testing"
)

// confirmationStubTool is a minimal Tool whose only interesting behaviour is the
// confirmation resolver (and optional policy); every other method is inert.
// ci#1688.
type confirmationStubTool struct {
	confirmation bool
	resolved     string
	continueExec bool
	blockMessage string
	policy       *tooldefs.ConfirmationPolicy
}

func (t confirmationStubTool) Run(string) (string, error)                 { return "", nil }
func (t confirmationStubTool) RunTool(interface{}) (string, error)        { return "", nil }
func (t confirmationStubTool) ParseArguments(string) (interface{}, error) { return nil, nil }
func (t confirmationStubTool) GetToolFunctionName() string                { return "confirmation_stub" }
func (t confirmationStubTool) GetToolDescription() string                 { return "stub" }
func (t confirmationStubTool) GetToolType() string                        { return "stub" }
func (t confirmationStubTool) GetToolName() string                        { return "confirmation_stub" }
func (t confirmationStubTool) GetToolParameters() map[string]interface{}  { return nil }
func (t confirmationStubTool) GetToolInputSchema() map[string]interface{} { return nil }
func (t confirmationStubTool) GetToolInitSchema() map[string]interface{}  { return nil }
func (t confirmationStubTool) GetAdminOnly() bool                         { return false }
func (t confirmationStubTool) GetRequiresInit() bool                      { return false }
func (t confirmationStubTool) GetRequiresConfirmation() bool              { return t.confirmation }
func (t confirmationStubTool) GetRepeatable() bool                        { return false }
func (t confirmationStubTool) GetStopOnFirstConfirmableToolCall() bool    { return t.continueExec }
func (t confirmationStubTool) GetConfirmationBlockMessage() string        { return t.blockMessage }
func (t confirmationStubTool) ConstructTool() interface{}                 { return nil }
func (t confirmationStubTool) SetInitData(interface{})                    {}
func (t confirmationStubTool) ResolveConfirmation(interface{}) (bool, string) {
	return t.confirmation, t.resolved
}
func (t confirmationStubTool) GetConfirmationPolicy() *tooldefs.ConfirmationPolicy {
	return t.policy
}

func TestResolveToolConfirmationUsesUnifiedContract(t *testing.T) {
	// Plain call: no confirmation, no pause.
	c, resolved := ResolveToolConfirmation(confirmationStubTool{}, nil)
	if c.Outcome != tooldefs.ConfirmationNotRequired || resolved != "" {
		t.Fatalf("plain call: got %+v resolved=%q", c, resolved)
	}
	if c.BlocksExecution() || c.EmitsSeparateMessage() {
		t.Fatalf("plain call must not block or emit a separate message: %+v", c)
	}

	// Confirmable call: pauses, and still never emits a separate message by
	// default.
	c, _ = ResolveToolConfirmation(confirmationStubTool{confirmation: true, continueExec: true}, nil)
	if c.Outcome != tooldefs.ConfirmationRequired || !c.BlocksExecution() {
		t.Fatalf("confirmable call: got %+v", c)
	}
	if !c.ContinueAfterExecute {
		t.Fatalf("continue_after_execute must be carried through the contract: %+v", c)
	}
	if c.EmitsSeparateMessage() {
		t.Fatalf("confirmable call must fold approval into the action payload only")
	}

	// Resolver-provided result but no pause requirement: auto approved.
	c, resolved = ResolveToolConfirmation(confirmationStubTool{resolved: "auto"}, nil)
	if c.Outcome != tooldefs.ConfirmationAutoApproved || resolved != "auto" {
		t.Fatalf("auto approved: got %+v resolved=%q", c, resolved)
	}
	if c.BlocksExecution() {
		t.Fatalf("auto-approved call must execute: %+v", c)
	}
}

// ci#1688: the contract's reason is no longer always empty - a paused call has
// to explain itself, preferring the tool-declared policy, then the tool's block
// message, then derived wording.
func TestResolveToolConfirmationPopulatesReason(t *testing.T) {
	t.Run("declared policy reason wins", func(t *testing.T) {
		tool := confirmationStubTool{
			confirmation: true,
			blockMessage: "ask the user directly",
			policy:       &tooldefs.ConfirmationPolicy{Reason: "  writes outside the workspace  "},
		}
		c, _ := ResolveToolConfirmation(tool, nil)
		if c.Reason != "writes outside the workspace" {
			t.Fatalf("reason = %q, want the trimmed policy reason", c.Reason)
		}
	})

	t.Run("block message is the fallback", func(t *testing.T) {
		c, _ := ResolveToolConfirmation(confirmationStubTool{confirmation: true, blockMessage: "ask the user directly"}, nil)
		if c.Reason != "ask the user directly" {
			t.Fatalf("reason = %q, want the block message", c.Reason)
		}
	})

	t.Run("required call still gets a reason without tool wording", func(t *testing.T) {
		c, _ := ResolveToolConfirmation(confirmationStubTool{confirmation: true}, nil)
		if strings.TrimSpace(c.Reason) == "" {
			t.Fatal("a paused call must carry a reason")
		}
		if !strings.Contains(c.Reason, "confirmation_stub") {
			t.Fatalf("derived reason does not name the tool: %q", c.Reason)
		}
	})

	t.Run("auto-approved call explains itself", func(t *testing.T) {
		c, _ := ResolveToolConfirmation(confirmationStubTool{resolved: "auto"}, nil)
		if strings.TrimSpace(c.Reason) == "" {
			t.Fatal("an auto-approved call must carry a reason")
		}
		if !strings.Contains(c.Reason, "confirmation_stub") {
			t.Fatalf("derived reason does not name the tool: %q", c.Reason)
		}
	})

	t.Run("plain call carries no reason noise", func(t *testing.T) {
		c, _ := ResolveToolConfirmation(confirmationStubTool{}, nil)
		if c.Reason != "" {
			t.Fatalf("plain call reason = %q, want empty", c.Reason)
		}
	})
}

// ci#1688: a tool that declares the policy can opt into the separate-message
// presentation; the default stays false so the uniform inline form is used.
func TestResolveToolConfirmationHonoursSeparateMessagePolicy(t *testing.T) {
	tool := confirmationStubTool{
		confirmation: true,
		policy:       &tooldefs.ConfirmationPolicy{SeparateMessage: true},
	}
	c, _ := ResolveToolConfirmation(tool, nil)
	if !c.EmitsSeparateMessage() {
		t.Fatalf("declared separate-message policy was dropped: %+v", c)
	}

	// An undeclared policy keeps the default even for a confirmable call.
	c, _ = ResolveToolConfirmation(confirmationStubTool{confirmation: true}, nil)
	if c.EmitsSeparateMessage() {
		t.Fatalf("default must stay false: %+v", c)
	}
}

// Admin-password step-up is a hard confirmation gate: a resolver/handler that
// would normally auto-approve (or return an autonomous answer) cannot bypass it.
func TestResolveToolConfirmationAdminPasswordPolicyCannotBeAutoApproved(t *testing.T) {
	tool := confirmationStubTool{
		confirmation: false,
		resolved:     "autonomous answer",
		policy: &tooldefs.ConfirmationPolicy{
			RequireAdminPassword: true,
			AdminPasswordPrompt:  "Confirm with your admin password",
		},
	}
	c, resolved := ResolveToolConfirmation(tool, nil)
	if c.Outcome != tooldefs.ConfirmationRequired || !c.BlocksExecution() {
		t.Fatalf("admin-password policy must force confirmation: %+v", c)
	}
	if resolved != "" {
		t.Fatalf("resolved result %q must not bypass admin-password confirmation", resolved)
	}
	if !c.RequireAdminPassword {
		t.Fatalf("contract lost RequireAdminPassword: %+v", c)
	}
	if c.AdminPasswordPrompt != "Confirm with your admin password" {
		t.Fatalf("contract admin password prompt = %q", c.AdminPasswordPrompt)
	}
	if c.Reason == "" {
		t.Fatalf("admin-password confirmation must carry a reason: %+v", c)
	}
}

// The tool's definition policy reaches the serialized pause payload and the
// confirmable action payload that is persisted on the message metadata.
func TestConfirmationPayloadCarriesAdminPasswordPolicy(t *testing.T) {
	contract := tooldefs.NewConfirmationContract(true, false, "changes server config", false)
	contract.RequireAdminPassword = true
	contract.AdminPasswordPrompt = "Confirm with your admin password"
	raw := buildConfirmationSuggestionWithContract("config_update", map[string]interface{}{"path": "server.yaml"}, contract, "pending")

	var payload map[string]interface{}
	if err := json.Unmarshal([]byte(raw), &payload); err != nil {
		t.Fatalf("payload is not valid json: %v", err)
	}
	if payload["requires_admin_password"] != true {
		t.Fatalf("payload missing requires_admin_password: %v", payload)
	}
	if payload["admin_password_prompt"] != "Confirm with your admin password" {
		t.Fatalf("payload missing admin_password_prompt: %v", payload)
	}
	if got := confirmationContractFromPayload(raw); !got.RequireAdminPassword || got.AdminPasswordPrompt != "Confirm with your admin password" {
		t.Fatalf("confirmationContractFromPayload lost admin policy: %+v", got)
	}

	action := buildConfirmableActionFromToolCall(map[string]interface{}{
		"id":           "call-1",
		"name":         "config_update",
		"confirmation": payload,
	})
	if action == nil {
		t.Fatal("no confirmable action was assembled")
	}
	if action["requires_admin_password"] != true {
		t.Fatalf("action missing requires_admin_password: %v", action)
	}
	if action["admin_password_prompt"] != "Confirm with your admin password" {
		t.Fatalf("action missing admin_password_prompt: %v", action)
	}
	if _, exists := action["admin_password"]; exists {
		t.Fatalf("action payload must never contain a password field: %v", action)
	}
}

// GenericTool.ResolveConfirmation itself must refuse resolver/trust bypass for an
// admin-password tool, before ResolveToolConfirmation is even involved.
func TestGenericToolAdminPasswordPolicyRejectsResolverAutoApproval(t *testing.T) {
	def := tooldefs.ToolDefinition{
		Name:                 "config_update",
		RequiresConfirmation: true,
		InputType:            map[string]interface{}{},
		ConfirmationPolicy: &tooldefs.ConfirmationPolicy{
			RequireAdminPassword: true,
			AdminPasswordPrompt:  "Admin password required",
		},
		ResolveConfirmation: func(input interface{}, init map[string]interface{}) (bool, string) {
			return false, "auto-approved"
		},
		RunFunction: func(input interface{}, init map[string]interface{}) (string, error) {
			return "ran", nil
		},
	}
	tool := NewToolFromDefinition(def)
	requires, resolved := tool.ResolveConfirmation(nil)
	if !requires {
		t.Fatal("admin-password tool must require confirmation even when resolver returns false")
	}
	if resolved != "" {
		t.Fatalf("admin-password tool must not auto-resolve output, got %q", resolved)
	}
}

// A payload written before the contract existed (no contract, no admin fields)
// still behaves exactly as it used to.
func TestConfirmationPayloadLegacyHasNoAdminPasswordRequirement(t *testing.T) {
	legacy := `{"type":"confirm-action","requires_confirmation":true,"tool_name":"coder_write","target_tool_name":"coder_write","tool_input":{"path":"a.go"},"status":"pending_confirmation","continue_after_execute":true}`
	var payload map[string]interface{}
	if err := json.Unmarshal([]byte(legacy), &payload); err != nil {
		t.Fatal(err)
	}
	action := buildConfirmableActionFromToolCall(map[string]interface{}{
		"id":           "call-legacy",
		"name":         "coder_write",
		"confirmation": payload,
	})
	if action == nil {
		t.Fatal("legacy payload did not produce an action")
	}
	if _, exists := action["requires_admin_password"]; exists {
		t.Fatalf("legacy action invented an admin password requirement: %v", action)
	}
	if _, exists := action["admin_password_prompt"]; exists {
		t.Fatalf("legacy action invented an admin password prompt: %v", action)
	}
}

// ci#1688: the pause payload carries the contract and the model-facing pause
// result, and still carries every legacy confirm-action key the confirm/reject
// API and the chat UI read.
func TestConfirmationPausePayloadCarriesContract(t *testing.T) {
	contract := tooldefs.NewConfirmationContract(true, false, "writes a file", true).WithSeparateMessage(true)
	pause := buildConfirmationPauseModelResult("coder_write", "")
	raw := buildConfirmationSuggestionWithContract("coder_write", map[string]interface{}{"path": "a.go"}, contract, pause)

	var payload map[string]interface{}
	if err := json.Unmarshal([]byte(raw), &payload); err != nil {
		t.Fatalf("pause payload is not valid json: %v", err)
	}
	for key, want := range map[string]interface{}{
		"type":                   "confirm-action",
		"requires_confirmation":  true,
		"status":                 "pending_confirmation",
		"tool_name":              "coder_write",
		"target_tool_name":       "coder_write",
		"continue_after_execute": true,
		"pause_result":           pause,
	} {
		if payload[key] != want {
			t.Fatalf("payload[%q] = %v, want %v", key, payload[key], want)
		}
	}

	encodedContract, ok := payload["confirmation_contract"].(map[string]interface{})
	if !ok {
		t.Fatalf("payload carries no confirmation contract: %v", payload)
	}
	roundTripped, err := json.Marshal(encodedContract)
	if err != nil {
		t.Fatal(err)
	}
	if got := tooldefs.ParseConfirmationContract(string(roundTripped)); got != contract {
		t.Fatalf("contract did not round-trip through the payload:\n got %+v\nwant %+v", got, contract)
	}
	if got := confirmationContractFromPayload(raw); got != contract {
		t.Fatalf("confirmationContractFromPayload lost the contract: %+v", got)
	}

	// A payload written before the contract existed (no contract, no model
	// result) still behaves exactly as it used to.
	legacy := `{"type":"confirm-action","requires_confirmation":true,"tool_name":"coder_write","target_tool_name":"coder_write","tool_input":{"path":"a.go"},"status":"pending_confirmation","continue_after_execute":true}`
	if _, exists := confirmationPauseResultFromPayload(legacy); exists {
		t.Fatalf("legacy payload unexpectedly carries a pause result: %s", legacy)
	}
	if got := confirmationContractFromPayload(legacy); got.Outcome != tooldefs.ConfirmationNotRequired {
		t.Fatalf("legacy payload invented a contract: %+v", got)
	}
	if !isConfirmActionPayload(legacy) || !isConfirmActionPayload(raw) {
		t.Fatal("a contract-carrying payload must stay a confirm-action payload")
	}
}

// A paused tool that supplies its own block message replays byte-identically
// (ci#1116 determinism, now enforced through the folded pause result).
func TestConfirmationReplayPrefersFoldedPauseResult(t *testing.T) {
	contract := tooldefs.NewConfirmationContract(true, false, "", false)
	pause := buildConfirmationPauseModelResult("coder_ask", "ask the user directly")
	stored := buildConfirmationSuggestionWithContract("coder_ask", map[string]interface{}{"q": "hi"}, contract, pause)

	if got := confirmationResultForModel("coder_ask", stored); got != "ask the user directly" {
		t.Fatalf("replay did not use the folded pause result: %q", got)
	}
	first := confirmationResultForModel("coder_ask", stored)
	for i := 0; i < 3; i++ {
		if again := confirmationResultForModel("coder_ask", stored); again != first {
			t.Fatalf("replay is not deterministic:\n%q\n%q", first, again)
		}
	}
}

// The confirmable action assembled for the transcript/sidebar keeps its previous
// shape for a legacy payload and gains the contract fields only when present.
func TestBuildConfirmableActionFromToolCallCarriesContract(t *testing.T) {
	contract := tooldefs.NewConfirmationContract(true, false, "writes a file", false).WithSeparateMessage(true)
	payload := buildConfirmationSuggestionWithContract("coder_write", map[string]interface{}{"path": "a.go"}, contract, "")
	parsed, ok := parseConfirmActionPayload(payload)
	if !ok {
		t.Fatal("pause payload was not recognised as a confirm-action payload")
	}
	action := buildConfirmableActionFromToolCall(map[string]interface{}{
		"id":           "call_1",
		"name":         "coder_write",
		"confirmation": parsed,
	})
	if action == nil {
		t.Fatal("no confirmable action was built")
	}
	if action["reason"] != "writes a file" {
		t.Fatalf("action reason = %v", action["reason"])
	}
	if action["separate_message"] != true {
		t.Fatalf("action separate_message = %v", action["separate_message"])
	}
	if !confirmableActionsRequestSeparateMessage([]interface{}{action}) {
		t.Fatal("the pause row did not record the separate-message opt-in")
	}

	// Legacy payload: no contract keys, no opt-in.
	legacy := `{"type":"confirm-action","requires_confirmation":true,"tool_name":"coder_write","target_tool_name":"coder_write","status":"pending_confirmation","continue_after_execute":true}`
	legacyParsed, ok := parseConfirmActionPayload(legacy)
	if !ok {
		t.Fatal("legacy payload was not recognised")
	}
	legacyAction := buildConfirmableActionFromToolCall(map[string]interface{}{
		"id":           "call_2",
		"name":         "coder_write",
		"confirmation": legacyParsed,
	})
	if _, exists := legacyAction["reason"]; exists {
		t.Fatalf("legacy action gained a reason: %v", legacyAction["reason"])
	}
	if _, exists := legacyAction["separate_message"]; exists {
		t.Fatalf("legacy action gained a separate-message flag: %v", legacyAction["separate_message"])
	}
	if confirmableActionsRequestSeparateMessage([]interface{}{legacyAction}) {
		t.Fatal("a legacy payload must not request a separate message")
	}
}
