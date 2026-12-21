package msgmate

import (
	"context"
	"testing"
	"time"

	tooldefs "backend/api/msgmate/tools"
	"backend/suspend"
)

// ci#1688: a confirmable turn still completes end to end with the unified
// contract in the payload. The paused call stores one confirm-action payload
// carrying the contract and the model-facing pause result, the replay path hands
// the model exactly the text it saw when the turn paused, and approving the
// parked call resumes the same turn with the executed result.
func TestConfirmableTurnWithContractStillCompletes(t *testing.T) {
	def := tooldefs.ToolDefinition{
		Name:                           "coder_write",
		RequiresConfirmation:           true,
		StopOnFirstConfirmableToolCall: true,
		InputType:                      map[string]interface{}{},
		ConfirmationPolicy: &tooldefs.ConfirmationPolicy{
			Reason:          "writes a file in the workspace",
			SeparateMessage: true,
		},
		RunFunction: func(input interface{}, init map[string]interface{}) (string, error) {
			t.Fatal("a confirmable tool body must not run while the call is pending")
			return "", nil
		},
	}

	// Round 1: the model emits the confirmable call and it pauses.
	paused := runToolLoopOnce(t, def)
	if paused.status != ToolCallStatusPendingConfirmation {
		t.Fatalf("paused status = %q, want %q", paused.status, ToolCallStatusPendingConfirmation)
	}
	if !paused.stopAfterTool {
		t.Fatal("a stopping confirmable call must end the turn")
	}
	if len(paused.calls) != 1 {
		t.Fatalf("paused round recorded %d calls, want 1", len(paused.calls))
	}
	stored := paused.calls[0].result
	contract := confirmationContractFromPayload(stored)
	if contract.Outcome != tooldefs.ConfirmationRequired {
		t.Fatalf("stored payload contract = %+v, want required", contract)
	}
	if contract.Reason != "writes a file in the workspace" {
		t.Fatalf("stored payload reason = %q", contract.Reason)
	}
	if !contract.EmitsSeparateMessage() {
		t.Fatalf("the declared separate-message policy was lost: %+v", contract)
	}

	// The model saw the pause guidance, not the payload; replaying the stored row
	// must reproduce it byte for byte, or the resumed turn loses its prefix.
	pause := paused.result
	if pause == "" || pause == stored {
		t.Fatalf("model-facing pause result = %q, want guidance distinct from the payload", pause)
	}
	if got := confirmationResultForModel(def.Name, stored); got != pause {
		t.Fatalf("replay changed the paused call's result:\n got %q\nwant %q", got, pause)
	}

	// The transcript action assembled from the same payload carries the contract.
	action := buildConfirmableActionFromToolCall(map[string]interface{}{
		"id":           paused.calls[0].id,
		"name":         def.Name,
		"confirmation": mustParseConfirmAction(t, stored),
	})
	if action == nil {
		t.Fatal("no confirmable action was assembled from the pause payload")
	}
	if action["reason"] != "writes a file in the workspace" || action["separate_message"] != true {
		t.Fatalf("action = %v, want the contract's reason and separate-message flag", action)
	}

	// Round 2: the user approves the parked call and the same turn resumes.
	t.Setenv(suspend.InTurnParkEnvKey, "1")
	const chatUUID = "ci1688-replay-chat"
	registry := suspend.NewWithTTL(time.Minute, nil)
	callID := paused.calls[0].id
	registry.Forget(chatUUID, callID)

	appended := paused.calls
	toolCallDetails := []map[string]interface{}{{"id": callID, "status": ToolCallStatusPendingConfirmation}}
	currentMessages := []map[string]interface{}{
		{"role": "user", "content": "write the file"},
		{"role": "tool", "tool_call_id": callID, "content": pause},
	}

	type roundOutcome struct {
		calls    []executedToolCall
		messages []map[string]interface{}
		decided  bool
	}
	done := make(chan roundOutcome, 1)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	go func() {
		calls, messages, decided := parkAndAwaitConfirmationRound(
			ctx, registry, chatUUID, appended, toolCallDetails, currentMessages, ToolResultLimits{},
		)
		done <- roundOutcome{calls: calls, messages: messages, decided: decided}
	}()

	if !waitForPark(t, registry, chatUUID, callID) {
		t.Fatalf("confirmable call %s was never parked: the turn cannot complete", callID)
	}
	approved, err := registry.ResumeWith(ctx, chatUUID, callID, suspend.Decision{
		Result:   `{"ok":true,"path":"a.go"}`,
		Approved: true,
		ActionID: callID,
	})
	if err != nil || !approved {
		t.Fatalf("approving the park failed (resumed=%v): %v", approved, err)
	}

	outcome := <-done
	if !outcome.decided {
		t.Fatal("the approved round was not reported as decided; the turn would stop at the pause")
	}
	if len(outcome.calls) != 1 || outcome.calls[0].status != ToolCallStatusSucceeded {
		t.Fatalf("resumed calls = %+v, want the call succeeded", outcome.calls)
	}
	executed := `{"ok":true,"path":"a.go"}`
	if outcome.calls[0].result != executed {
		t.Fatalf("resumed call result = %q, want the executed output", outcome.calls[0].result)
	}
	var sawExecuted bool
	for _, message := range outcome.messages {
		if role, _ := message["role"].(string); role != "tool" {
			continue
		}
		if message["tool_call_id"] != callID {
			continue
		}
		sawExecuted = true
		if message["content"] != executed {
			t.Fatalf("resumed transcript content = %v, want the executed result", message["content"])
		}
	}
	if !sawExecuted {
		t.Fatal("the resumed turn carried no tool message for the approved call")
	}
	// A decided call is replayed with its executed output, never the pause
	// guidance.
	if got := confirmationResultForModel(def.Name, executed); got != executed {
		t.Fatalf("executed result was rewritten on replay: %q", got)
	}
}

func mustParseConfirmAction(t *testing.T, raw string) map[string]interface{} {
	t.Helper()
	payload, ok := parseConfirmActionPayload(raw)
	if !ok {
		t.Fatalf("stored pause result is not a confirm-action payload: %s", raw)
	}
	return payload
}
