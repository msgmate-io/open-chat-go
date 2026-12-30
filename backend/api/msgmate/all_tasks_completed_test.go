package msgmate

import "testing"

func TestCollectTaskCompletionReadsTheSuccessfulCall(t *testing.T) {
	calls := []interface{}{
		map[string]interface{}{
			"name":      "all_tasks_completed",
			"status":    ToolCallStatusSucceeded,
			"arguments": `{"summary":"Shipped the tool","blocked":true}`,
		},
	}
	completed, blocked, summary := collectTaskCompletion(calls)
	if !completed || !blocked {
		t.Fatalf("expected completed+blocked, got completed=%v blocked=%v", completed, blocked)
	}
	if summary != "Shipped the tool" {
		t.Fatalf("unexpected summary %q", summary)
	}
}

func TestCollectTaskCompletionIgnoresFailedCalls(t *testing.T) {
	calls := []interface{}{
		map[string]interface{}{
			"name":      "all_tasks_completed",
			"status":    ToolCallStatusFailed,
			"arguments": `{"summary":"should not stop"}`,
		},
	}
	if completed, _, _ := collectTaskCompletion(calls); completed {
		t.Fatal("a failed all_tasks_completed call must not stop the turn")
	}
}

func TestCollectHumanRequestReadsTheSuccessfulCall(t *testing.T) {
	calls := []interface{}{
		map[string]interface{}{
			"name":      "needs_human",
			"status":    ToolCallStatusSucceeded,
			"arguments": `{"summary":"Need a decision","details":"Choose option A or B"}`,
		},
	}
	requested, summary := collectHumanRequest(calls)
	if !requested {
		t.Fatal("expected needs_human call to be detected")
	}
	if summary != "Need a decision\nChoose option A or B" {
		t.Fatalf("unexpected human summary %q", summary)
	}
}

func TestCollectHumanRequestIgnoresFailedCalls(t *testing.T) {
	calls := []interface{}{
		map[string]interface{}{
			"name":      "needs_human",
			"status":    ToolCallStatusFailed,
			"arguments": `{"summary":"should not stop"}`,
		},
	}
	if requested, _ := collectHumanRequest(calls); requested {
		t.Fatal("a failed needs_human call must not stop the turn")
	}
}

func TestCoreDoesNotRegisterTaskLifecycleTools(t *testing.T) {
	for _, name := range []string{"all_tasks_completed", "needs_human"} {
		if tool, found := NewToolByName(name); found && tool != nil {
			t.Fatalf("%s must be registered only by the private coder integration", name)
		}
	}
}
