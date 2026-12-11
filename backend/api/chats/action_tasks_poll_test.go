package chats

import (
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"gorm.io/gorm"
)

func TestActionTasksPollVerdictCacheSkipsUnchangedChats(t *testing.T) {
	DB := setupChatsTestDB(t)
	resetActionTasksPollCaches()

	owner := createUserForChatsTest(t, DB, "actions-cache-owner@example.com", false)
	bot := createUserForChatsTest(t, DB, "actions-cache-bot@example.com", false)
	quiet := createChatOfType(t, DB, owner, bot, "conversation")
	moving := createChatOfType(t, DB, owner, bot, "conversation")
	createActionTaskMessage(t, DB, quiet, bot, owner, `{"opencode_permission":{"status":"pending"}}`)

	// First poll scans both chats and caches their verdicts.
	first := decodeActionTasks(t, actionTasksRequest(DB, owner, false))
	if first.Count != 1 {
		t.Fatalf("expected 1 pending task on the first poll, got %d", first.Count)
	}

	// Collapse the TTL so the second poll is served from cache unless a chat's
	// high-water mark moved.
	actionTasksPollCaches.verdicts.ttl = time.Hour
	actionTasksPollCaches.verdicts.now = func() time.Time { return time.Now().Add(30 * time.Minute) }
	t.Cleanup(resetActionTasksPollCaches)

	second := decodeActionTasks(t, actionTasksRequest(DB, owner, false))
	if second.Count != 1 {
		t.Fatalf("expected the cached verdict to still report 1 task, got %d", second.Count)
	}

	// A new message bumps the chat's high-water mark, so its verdict must be
	// rescanned even though the cached TTL has not expired.
	createActionTaskMessage(t, DB, moving, bot, owner, `{"opencode_permission":{"status":"pending"}}`)
	third := decodeActionTasks(t, actionTasksRequest(DB, owner, false))
	if third.Count != 2 {
		t.Fatalf("expected the changed chat to be rescanned and report 2 tasks, got %d", third.Count)
	}
}

func TestActionTasksPollCacheBoundAndTTL(t *testing.T) {
	resetActionTasksPollCaches()
	t.Cleanup(resetActionTasksPollCaches)

	now := time.Unix(1700000000, 0)
	cache := newPollCache[int](time.Second, 2)
	cache.now = func() time.Time { return now }

	cache.Set("a", 1)
	cache.Set("b", 2)
	if _, ok := cache.Get("a"); !ok {
		t.Fatalf("expected a cached entry for key a")
	}

	now = now.Add(2 * time.Second)
	if _, ok := cache.Get("a"); ok {
		t.Fatalf("expected the entry to expire after the TTL")
	}

	for i := 0; i < 10; i++ {
		cache.Set(uintToString(uint(i+100)), i)
	}
	if cache.Len() > 2 {
		t.Fatalf("expected the cache to stay bounded at 2 entries, got %d", cache.Len())
	}
}

func TestActionTasksPollCacheIsScopedPerDatabase(t *testing.T) {
	first := setupChatsTestDB(t)
	second := setupChatsTestDB(t)
	if pollDBScope(first) == pollDBScope(second) {
		t.Fatalf("expected distinct cache scopes for distinct databases")
	}
}

func TestDismissalIsHonouredWhileVerdictIsCached(t *testing.T) {
	DB := setupChatsTestDB(t)
	resetActionTasksPollCaches()
	t.Cleanup(resetActionTasksPollCaches)

	owner := createUserForChatsTest(t, DB, "actions-invalidate-owner@example.com", false)
	bot := createUserForChatsTest(t, DB, "actions-invalidate-bot@example.com", false)
	chat := createChatOfType(t, DB, owner, bot, "conversation")
	message := createActionTaskMessage(t, DB, chat, bot, owner, `{"opencode_permission":{"status":"pending"}}`)

	// Prime the verdict cache for this chat.
	if response := decodeActionTasks(t, actionTasksRequest(DB, owner, false)); response.Count != 1 {
		t.Fatalf("expected 1 pending task, got %d", response.Count)
	}

	// Freeze the verdict cache well past its TTL window so only a live read can
	// notice the dismissal; the pending verdict still says "task present".
	actionTasksPollCaches.verdicts.ttl = time.Hour
	frozen := time.Now().Add(30 * time.Minute)
	actionTasksPollCaches.verdicts.now = func() time.Time { return frozen }

	payload := `{"message_uuid":"` + message.UUID + `"}`
	req := httptest.NewRequest("POST", "/api/v1/chats/"+chat.UUID+"/action-tasks/dismiss", strings.NewReader(payload))
	req.SetPathValue("chat_uuid", chat.UUID)
	req = withActionTasksUser(req, DB, owner)
	rec := httptest.NewRecorder()
	h := &ChatsHandler{}
	h.DismissActionTask(rec, req)
	if rec.Code != 200 {
		t.Fatalf("expected dismissal status 200, got %d: %s", rec.Code, rec.Body.String())
	}

	response := decodeActionTasks(t, actionTasksRequest(DB, owner, false))
	if response.Count != 0 {
		t.Fatalf("expected the dismissed task to disappear immediately despite the cached verdict, got count=%d", response.Count)
	}
}

func TestCollectPendingActionTasksDedupedSharesOneScan(t *testing.T) {
	DB := setupChatsTestDB(t)
	resetActionTasksPollCaches()
	t.Cleanup(resetActionTasksPollCaches)

	owner := createUserForChatsTest(t, DB, "actions-dedupe-owner@example.com", false)
	bot := createUserForChatsTest(t, DB, "actions-dedupe-bot@example.com", false)
	chat := createChatOfType(t, DB, owner, bot, "conversation")
	createActionTaskMessage(t, DB, chat, bot, owner, `{"opencode_permission":{"status":"pending"}}`)

	var calls atomic.Int32
	started := make(chan struct{})
	release := make(chan struct{})
	run := func() ([]pendingActionTask, error) {
		calls.Add(1)
		close(started)
		<-release
		return []pendingActionTask{{Chat: chat}}, nil
	}

	type result struct {
		tasks []pendingActionTask
		err   error
	}
	results := make(chan result, 2)
	go func() {
		tasks, err := collectActionTasksOnce("dedupe-key", run)
		results <- result{tasks: tasks, err: err}
	}()
	<-started
	go func() {
		tasks, err := collectActionTasksOnce("dedupe-key", run)
		results <- result{tasks: tasks, err: err}
	}()

	// Give the second caller time to join the in-flight scan.
	time.Sleep(20 * time.Millisecond)
	close(release)

	for i := 0; i < 2; i++ {
		select {
		case r := <-results:
			if r.err != nil {
				t.Fatalf("unexpected error: %v", r.err)
			}
			if len(r.tasks) != 1 {
				t.Fatalf("expected 1 task from the shared scan, got %d", len(r.tasks))
			}
		case <-time.After(2 * time.Second):
			t.Fatalf("timed out waiting for the shared scan")
		}
	}
	if calls.Load() != 1 {
		t.Fatalf("expected concurrent polls to share one scan, got %d scans", calls.Load())
	}
}

func TestChatMessageHighWater(t *testing.T) {
	DB := setupChatsTestDB(t)
	owner := createUserForChatsTest(t, DB, "high-water-owner@example.com", false)
	bot := createUserForChatsTest(t, DB, "high-water-bot@example.com", false)
	empty := createChatOfType(t, DB, owner, bot, "conversation")
	busy := createChatOfType(t, DB, owner, bot, "conversation")

	first := createActionTaskMessage(t, DB, busy, bot, owner, `{"finished":true}`)
	second := createActionTaskMessage(t, DB, busy, bot, owner, `{"finished":true}`)

	high, err := chatMessageHighWater(DB, []uint{empty.ID, busy.ID})
	if err != nil {
		t.Fatalf("unexpected high-water error: %v", err)
	}
	if high[empty.ID] != 0 {
		t.Fatalf("expected no high-water mark for a chat without messages, got %d", high[empty.ID])
	}
	if high[busy.ID] != second.ID || high[busy.ID] <= first.ID {
		t.Fatalf("expected high-water mark %d, got %d", second.ID, high[busy.ID])
	}
}

func TestPendingActionVerdictFromMessagesIgnoresFinishedTranscripts(t *testing.T) {
	if verdict := pendingActionVerdictFromMessages(nil); verdict.Found {
		t.Fatalf("expected an empty transcript to yield no verdict")
	}
	DB := setupChatsTestDB(t)
	owner := createUserForChatsTest(t, DB, "verdict-owner@example.com", false)
	bot := createUserForChatsTest(t, DB, "verdict-bot@example.com", false)
	chat := createChatOfType(t, DB, owner, bot, "conversation")
	createActionTaskMessage(t, DB, chat, bot, owner, `{"finished":true}`)

	messagesByChat, err := recentMessagesByChat(DB, []uint{chat.ID})
	if err != nil {
		t.Fatalf("unexpected transcript read error: %v", err)
	}
	if verdict := pendingActionVerdictFromMessages(messagesByChat[chat.ID]); verdict.Found {
		t.Fatalf("expected a finished tool call to yield no pending verdict")
	}
}

func TestPollDBScopeDistinguishesNilDatabases(t *testing.T) {
	var nilDB *gorm.DB
	if pollDBScope(nilDB) != pollDBScope(nilDB) {
		t.Fatalf("expected a stable scope for a nil database")
	}
}
