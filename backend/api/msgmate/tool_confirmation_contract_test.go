package msgmate

import (
	tooldefs "backend/api/msgmate/tools"
	"testing"
)

// confirmationStubTool is a minimal Tool whose only interesting behaviour is the
// confirmation resolver; every other method is inert. ci#1688.
type confirmationStubTool struct {
	confirmation bool
	resolved     string
	continueExec bool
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
func (t confirmationStubTool) GetStopOnFirstConfirmableToolCall() bool    { return t.continueExec }
func (t confirmationStubTool) GetConfirmationBlockMessage() string        { return "blocked" }
func (t confirmationStubTool) ConstructTool() interface{}                 { return nil }
func (t confirmationStubTool) SetInitData(interface{})                    {}
func (t confirmationStubTool) ResolveConfirmation(interface{}) (bool, string) {
	return t.confirmation, t.resolved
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

	// Confirmable call: pauses, and still never emits a separate message.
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
