package msgmate

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"backend/database"
)

func interactionStartEnsureHooks(run func(ctx context.Context, step InteractionStartStep, input map[string]interface{}) (string, error), recorder *[]string) interactionStartHooks {
	var mu sync.Mutex
	record := func(value string) {
		mu.Lock()
		defer mu.Unlock()
		*recorder = append(*recorder, value)
	}
	return interactionStartHooks{
		RunStep: func(ctx context.Context, step InteractionStartStep, input map[string]interface{}) (string, error) {
			record("run:" + step.ID)
			return run(ctx, step, input)
		},
		PersistToolCall: func(callID string, step InteractionStartStep, input map[string]interface{}) {
			record("call:" + step.ID)
		},
		PersistToolResult: func(callID string, step InteractionStartStep, result string, failed bool) {
			record("result:" + step.ID)
		},
		Logf: func(string, ...interface{}) {},
	}
}

func TestEnsureInteractionStartWaitsForConcurrentWorkerAndRunsOnce(t *testing.T) {
	db := setupStreamingPersistenceTestDB(t)
	previous := database.GetGlobalDB()
	database.SetGlobalDB(db)
	t.Cleanup(func() { database.SetGlobalDB(previous) })
	previousPoll := interactionStartClaimPollDelay
	interactionStartClaimPollDelay = 10 * time.Millisecond
	t.Cleanup(func() { interactionStartClaimPollDelay = previousPoll; resetInteractionStartGuard() })

	chat := database.Chat{Model: database.Model{UUID: "chat-ensure-concurrent"}, ChatType: "interaction"}
	if err := db.Create(&chat).Error; err != nil {
		t.Fatalf("create chat: %v", err)
	}
	cfg := interactionStartTestConfig(t, `{
		"steps": [{"id": "sandbox", "tool": "coder_select_workspace", "input": {}}]
	}`)

	started := make(chan struct{})
	release := make(chan struct{})
	var (
		mu   sync.Mutex
		runs int
	)
	run := func(ctx context.Context, step InteractionStartStep, input map[string]interface{}) (string, error) {
		mu.Lock()
		runs++
		first := runs == 1
		mu.Unlock()
		if first {
			close(started)
			select {
			case <-release:
			case <-ctx.Done():
				return "", ctx.Err()
			}
		}
		return `{"workspace_uuid":"ws-1"}`, nil
	}
	var order []string
	hooks := interactionStartEnsureHooks(run, &order)

	firstDone := make(chan error, 1)
	go func() {
		firstDone <- ensureInteractionStartCompleted(context.Background(), chat.UUID, cfg, hooks)
	}()
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatalf("first startup did not start")
	}

	// A second worker arrives while the first is running the step: it must wait
	// and must not execute the step a second time or return early.
	secondDone := make(chan error, 1)
	go func() {
		secondDone <- ensureInteractionStartCompleted(context.Background(), chat.UUID, cfg, hooks)
	}()
	select {
	case err := <-secondDone:
		t.Fatalf("second worker returned before the first finished: %v", err)
	case <-time.After(50 * time.Millisecond):
	}
	mu.Lock()
	if runs != 1 {
		mu.Unlock()
		t.Fatalf("step ran %d times while first worker still in flight, want 1", runs)
	}
	mu.Unlock()

	close(release)
	if err := <-firstDone; err != nil {
		t.Fatalf("first ensure failed: %v", err)
	}
	if err := <-secondDone; err != nil {
		t.Fatalf("second ensure failed: %v", err)
	}
	mu.Lock()
	if runs != 1 {
		mu.Unlock()
		t.Fatalf("step ran %d times in total, want 1", runs)
	}
	mu.Unlock()
	if _, completed := loadInteractionStartMarkerFromDB(chat.UUID); !completed {
		t.Fatalf("completion marker was not persisted")
	}
	// The durable claim was replaced by the marker.
	var settings database.ChatSettings
	if err := db.Where("chat_id = ?", chat.ID).First(&settings).Error; err != nil {
		t.Fatalf("reload settings: %v", err)
	}
	if strings.Contains(string(settings.ConfigData), interactionStartClaimSettingsKey) {
		t.Fatalf("completed startup left a claim behind: %s", string(settings.ConfigData))
	}
}

func TestEnsureInteractionStartFailureIsVisibleAndNotRetriedByWaitingWorker(t *testing.T) {
	db := setupStreamingPersistenceTestDB(t)
	previous := database.GetGlobalDB()
	database.SetGlobalDB(db)
	t.Cleanup(func() { database.SetGlobalDB(previous) })
	previousPoll := interactionStartClaimPollDelay
	interactionStartClaimPollDelay = 10 * time.Millisecond
	t.Cleanup(func() { interactionStartClaimPollDelay = previousPoll; resetInteractionStartGuard() })

	chat := database.Chat{Model: database.Model{UUID: "chat-ensure-fail"}, ChatType: "interaction"}
	if err := db.Create(&chat).Error; err != nil {
		t.Fatalf("create chat: %v", err)
	}
	cfg := interactionStartTestConfig(t, `{
		"steps": [{"id": "sandbox", "tool": "coder_select_workspace", "input": {}}]
	}`)
	runs := 0
	var order []string
	hooks := interactionStartEnsureHooks(func(ctx context.Context, step InteractionStartStep, input map[string]interface{}) (string, error) {
		runs++
		return "", errors.New("sandbox unavailable")
	}, &order)

	err := ensureInteractionStartCompleted(context.Background(), chat.UUID, cfg, hooks)
	if err == nil || !strings.Contains(err.Error(), "sandbox unavailable") {
		t.Fatalf("expected the failing step error, got %v", err)
	}
	if _, completed := loadInteractionStartMarkerFromDB(chat.UUID); completed {
		t.Fatalf("a failed startup must not persist the completion marker")
	}
	// A later worker observing the failed claim must return the error instead
	// of promoting the pending message.
	err = ensureInteractionStartCompleted(context.Background(), chat.UUID, cfg, hooks)
	if err == nil || !strings.Contains(err.Error(), "sandbox") {
		t.Fatalf("waiting worker must observe the startup failure, got %v", err)
	}
	if runs != 1 {
		t.Fatalf("steps ran %d times after failure, want 1", runs)
	}
}

func TestEnsureInteractionStartCancellationReleasesClaimForRetry(t *testing.T) {
	db := setupStreamingPersistenceTestDB(t)
	previous := database.GetGlobalDB()
	database.SetGlobalDB(db)
	t.Cleanup(func() { database.SetGlobalDB(previous) })
	t.Cleanup(func() { resetInteractionStartGuard() })

	chat := database.Chat{Model: database.Model{UUID: "chat-ensure-cancel"}, ChatType: "interaction"}
	if err := db.Create(&chat).Error; err != nil {
		t.Fatalf("create chat: %v", err)
	}
	cfg := interactionStartTestConfig(t, `{
		"steps": [{"id": "sandbox", "tool": "coder_select_workspace", "input": {}}]
	}`)

	ctx, cancel := context.WithCancel(context.Background())
	var order []string
	hooks := interactionStartEnsureHooks(func(ctx context.Context, step InteractionStartStep, input map[string]interface{}) (string, error) {
		cancel()
		return "", ctx.Err()
	}, &order)
	if err := ensureInteractionStartCompleted(ctx, chat.UUID, cfg, hooks); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled startup error = %v, want context.Canceled", err)
	}
	if _, completed := loadInteractionStartMarkerFromDB(chat.UUID); completed {
		t.Fatalf("cancelled startup must not persist the marker")
	}

	// The claim was released: a retry with a live context runs the step and
	// completes.
	var retryOrder []string
	retryHooks := interactionStartEnsureHooks(func(ctx context.Context, step InteractionStartStep, input map[string]interface{}) (string, error) {
		return `{"workspace_uuid":"ws-retry"}`, nil
	}, &retryOrder)
	if err := ensureInteractionStartCompleted(context.Background(), chat.UUID, cfg, retryHooks); err != nil {
		t.Fatalf("retry after cancellation failed: %v", err)
	}
	if len(retryOrder) == 0 {
		t.Fatalf("retry did not execute the startup step")
	}
	if _, completed := loadInteractionStartMarkerFromDB(chat.UUID); !completed {
		t.Fatalf("retry did not persist the completion marker")
	}
}
