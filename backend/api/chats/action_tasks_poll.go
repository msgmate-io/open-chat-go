package chats

import (
	"fmt"
	"strings"
	"sync"
	"time"

	"backend/database"

	"gorm.io/gorm"
)

// actionTasksPollTTL is how long a pending-action verdict may be reused.
//
// The client polls action-tasks every 5 s and the poll used to rescan up to 300
// chats x 5 messages on every single call, which is what put the live p95 at
// 4-9 s (ci#1270). The scan is read-only and entirely derived from message
// metadata, so a verdict can be reused for a fraction of the poll interval: it
// still refreshes faster than any client asks, while repeated polls (several
// open tabs, retries, the second request of a page) no longer re-read the
// heaviest columns in the database.
const actionTasksPollTTL = 3 * time.Second

// actionTasksVerdictCacheCapacity bounds the per-chat verdict cache so a
// long-lived process does not remember every chat it ever scanned.
const actionTasksVerdictCacheCapacity = 20000

// chatPendingVerdict is the cached outcome of scanning one chat's transcript
// tail for a pending action.
type chatPendingVerdict struct {
	Found   bool
	Message database.Message
	Actions []ActionTaskAction
}

// actionTasksPollCaches holds the process-wide caches backing the action-tasks
// poll. The caches are swapped out by resetActionTasksPollCaches so tests start
// from a clean slate.
var actionTasksPollCaches = struct {
	verdicts *pollCache[chatPendingVerdict]
}{}

func init() {
	resetActionTasksPollCaches()
}

// resetActionTasksPollCaches (re)creates the global poll caches.
func resetActionTasksPollCaches() {
	actionTasksPollCaches.verdicts = newPollCache[chatPendingVerdict](actionTasksPollTTL, actionTasksVerdictCacheCapacity)
}

// pendingActionVerdictFromMessages folds a chat's newest-first transcript tail
// into the chat's pending-action verdict.
func pendingActionVerdictFromMessages(messages []database.Message) chatPendingVerdict {
	message, actions, ok := latestPendingActionFrom(messages)
	if !ok {
		return chatPendingVerdict{}
	}
	return chatPendingVerdict{Found: true, Message: message, Actions: actions}
}

// chatVerdictKey scopes a cached verdict to the chat state it was derived from.
//
// `high` is the newest message id of the chat at scan time. A chat can only
// gain a pending action through a new message (or by rewriting its newest
// message), so a bumped high-water mark invalidates the entry immediately -
// which keeps an in-flight stream, whose message grows, always freshly scanned
// - while a quiet chat keeps hitting the cache. In-place rewrites of an
// already-newest message are covered by the TTL.
func chatVerdictKey(dbScope string, chatID uint, high uint) string {
	return dbScope + ":v:" + uintToString(chatID) + ":" + uintToString(high)
}

// pollDBScope namespaces every poll cache entry by the database connection the
// verdict was derived from. Production has a single database, but the test
// suite builds a fresh SQLite database per test whose chat/message ids restart
// at 1; without the scope a verdict cached for chat 1 of one test would be
// served for chat 1 of the next (ci#1270).
func pollDBScope(DB *gorm.DB) string {
	if DB == nil {
		return "nil"
	}
	pool := "default"
	if DB.Config != nil && DB.Config.ConnPool != nil {
		pool = fmt.Sprintf("%p", DB.Config.ConnPool)
	}
	return fmt.Sprintf("%p/%s", DB, pool)
}

func uintToString(value uint) string {
	if value == 0 {
		return "0"
	}
	var buf [20]byte
	pos := len(buf)
	for value > 0 {
		pos--
		buf[pos] = byte('0' + value%10)
		value /= 10
	}
	return string(buf[pos:])
}

// messageHighWater is the newest message id per chat, as observed by one poll.
type messageHighWater map[uint]uint

// chatMessageHighWater reads the newest message id of every chat in one cheap
// aggregate. It only touches the chat_id index (no TOASTed column), so it can
// be run on every poll to decide which chats actually need a re-scan.
func chatMessageHighWater(DB *gorm.DB, chatIDs []uint) (messageHighWater, error) {
	high := make(messageHighWater, len(chatIDs))
	if len(chatIDs) == 0 {
		return high, nil
	}
	type row struct {
		ChatId uint
		High   uint
	}
	var rows []row
	query := "SELECT chat_id, MAX(id) AS high FROM messages WHERE deleted_at IS NULL AND chat_id IN (" +
		strings.TrimSuffix(strings.Repeat("?,", len(chatIDs)), ",") + ") GROUP BY chat_id"
	args := make([]interface{}, 0, len(chatIDs))
	for _, id := range chatIDs {
		args = append(args, id)
	}
	if err := DB.Raw(query, args...).Scan(&rows).Error; err != nil {
		return nil, err
	}
	for _, r := range rows {
		high[r.ChatId] = r.High
	}
	return high, nil
}

// actionTasksCollectCall lets concurrent polls of the same user share one scan.
// Several open tabs of the same user fire their 5 s poll at almost the same
// instant; without de-duplication they all miss the cache together and all run
// the full scan, which is exactly the pile-up ci#1270 measured.
type actionTasksCollectCall struct {
	done  chan struct{}
	tasks []pendingActionTask
	err   error
}

// actionTasksCollectInflight is the set of scans currently running, keyed by
// acting user + scope so two users never share a scan.
var actionTasksCollectInflight = struct {
	mu    sync.Mutex
	calls map[string]*actionTasksCollectCall
}{calls: map[string]*actionTasksCollectCall{}}

// collectPendingActionTasksDeduped runs (or joins) exactly one scan for the
// given acting user/scope and returns its pending task list.
func collectPendingActionTasksDeduped(DB *gorm.DB, user *database.User, adminScope bool, browserToken bool) ([]pendingActionTask, error) {
	key := strings.Join([]string{
		uintToString(user.ID),
		boolKey(adminScope),
		boolKey(browserToken),
	}, ":")
	return collectActionTasksOnce(key, func() ([]pendingActionTask, error) {
		return collectPendingActionTasks(DB, user, adminScope, browserToken)
	})
}

func boolKey(value bool) string {
	if value {
		return "1"
	}
	return "0"
}

func collectActionTasksOnce(key string, run func() ([]pendingActionTask, error)) ([]pendingActionTask, error) {
	actionTasksCollectInflight.mu.Lock()
	if existing, ok := actionTasksCollectInflight.calls[key]; ok {
		actionTasksCollectInflight.mu.Unlock()
		<-existing.done
		return existing.tasks, existing.err
	}
	call := &actionTasksCollectCall{done: make(chan struct{})}
	actionTasksCollectInflight.calls[key] = call
	actionTasksCollectInflight.mu.Unlock()

	defer func() {
		actionTasksCollectInflight.mu.Lock()
		delete(actionTasksCollectInflight.calls, key)
		actionTasksCollectInflight.mu.Unlock()
		close(call.done)
	}()

	call.tasks, call.err = run()
	return call.tasks, call.err
}

// cachedChatVerdicts resolves the pending-action verdict of every chat in
// `chats`, reusing cached verdicts and scanning only the chats whose newest
// message id changed (or that have no cached verdict yet).
func cachedChatVerdicts(DB *gorm.DB, chats []database.Chat) (map[uint]chatPendingVerdict, error) {
	verdicts := make(map[uint]chatPendingVerdict, len(chats))
	if len(chats) == 0 {
		return verdicts, nil
	}
	chatIDs := make([]uint, 0, len(chats))
	for _, chat := range chats {
		chatIDs = append(chatIDs, chat.ID)
	}
	high, err := chatMessageHighWater(DB, chatIDs)
	if err != nil {
		return nil, err
	}

	scope := pollDBScope(DB)
	missing := make([]uint, 0, len(chatIDs))
	for _, chatID := range chatIDs {
		if cached, ok := actionTasksPollCaches.verdicts.Get(chatVerdictKey(scope, chatID, high[chatID])); ok {
			verdicts[chatID] = cached
			continue
		}
		missing = append(missing, chatID)
	}

	if len(missing) > 0 {
		messagesByChat, err := recentMessagesByChat(DB, missing)
		if err != nil {
			return nil, err
		}
		for _, chatID := range missing {
			verdict := pendingActionVerdictFromMessages(messagesByChat[chatID])
			actionTasksPollCaches.verdicts.Set(chatVerdictKey(scope, chatID, high[chatID]), verdict)
			verdicts[chatID] = verdict
		}
	}
	return verdicts, nil
}
