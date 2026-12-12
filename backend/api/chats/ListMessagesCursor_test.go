package chats

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"backend/database"

	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// sqlCaptureLog records the SQL of every statement gorm executes. Gorm calls
// Logger.Trace unconditionally and lets the implementation filter by level, so
// this logger sees everything without turning Debug on. It is how the
// "no COUNT on the paged path" acceptance criterion is asserted (ci#1273).
type sqlCaptureLog struct{ capture *sqlCapture }

func (sqlCaptureLog) LogMode(logger.LogLevel) logger.Interface { return sqlCaptureLog{} }

func (sqlCaptureLog) Info(context.Context, string, ...interface{})  {}
func (sqlCaptureLog) Warn(context.Context, string, ...interface{})  {}
func (sqlCaptureLog) Error(context.Context, string, ...interface{}) {}

func (l sqlCaptureLog) Trace(_ context.Context, _ time.Time, fc func() (string, int64), _ error) {
	sql, _ := fc()
	l.capture.add(sql)
}

type sqlCapture struct {
	mu         sync.Mutex
	statements []string
}

func (c *sqlCapture) add(sql string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.statements = append(c.statements, strings.ToUpper(strings.Join(strings.Fields(sql), " ")))
}

// countStatements reports how many captured statements were COUNT queries.
func (c *sqlCapture) countStatements() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	n := 0
	for _, sql := range c.statements {
		if strings.Contains(sql, "COUNT(") {
			n++
		}
	}
	return n
}

// listMessagesCursorQuery runs ListMessages for a raw query string and returns
// the decoded page, the raw body and the number of COUNT statements the call
// issued.
func listMessagesCursorQuery(t *testing.T, DB *gorm.DB, user *database.User, chatUUID, rawQuery string) (ListedMessagesPage, []byte, int) {
	t.Helper()
	capture := &sqlCapture{}
	observed := DB.Session(&gorm.Session{Logger: sqlCaptureLog{capture: capture}})
	target := "/api/v1/chats/" + chatUUID + "/messages/list"
	if rawQuery != "" {
		target += "?" + rawQuery
	}
	req := httptest.NewRequest("GET", target, nil)
	req.SetPathValue("chat_uuid", chatUUID)
	req = withActionTasksUser(req, observed, user)
	rr := httptest.NewRecorder()
	(&ChatsHandler{}).ListMessages(rr, req)
	if rr.Code != 200 {
		t.Fatalf("expected status 200 for %q, got %d: %s", rawQuery, rr.Code, rr.Body.String())
	}
	var page ListedMessagesPage
	if err := json.Unmarshal(rr.Body.Bytes(), &page); err != nil {
		t.Fatalf("failed to decode message list response: %v", err)
	}
	return page, rr.Body.Bytes(), capture.countStatements()
}

func listedUUIDs(page ListedMessagesPage) []string {
	out := make([]string, len(page.Rows))
	for i, row := range page.Rows {
		out[i] = row.UUID
	}
	return out
}

// TestListMessagesCursorPagingIsStable walks a long transcript page by page and
// asserts the cursor path never duplicates or skips a row, that the first paint
// requests a single default window, and that no page runs a COUNT (ci#1273).
func TestListMessagesCursorPagingIsStable(t *testing.T) {
	DB := setupChatsTestDB(t)
	owner := createUserForChatsTest(t, DB, "cursor-owner@example.com", false)
	bot := createUserForChatsTest(t, DB, "cursor-bot@example.com", false)
	chat := createChatOfType(t, DB, owner, bot, "conversation")

	const total = 95
	for i := 0; i < total; i++ {
		createMessageForChatsTest(t, DB, chat, owner, bot, "backlog")
	}

	seen := make(map[string]bool, total)
	seenOrder := make([]string, 0, total)
	cursor := ""
	pages := 0
	for {
		query := "limit=40&fields=compact"
		if cursor != "" {
			query += "&before=" + cursor
		}
		page, _, counts := listMessagesCursorQuery(t, DB, owner, chat.UUID, query)
		pages++

		if counts != 0 {
			t.Fatalf("the cursor path must not COUNT (ci#1273), saw %d COUNT statements on page %d", counts, pages)
		}
		if page.TotalPages != 0 {
			t.Fatalf("the cursor path must not derive total_pages, got %d", page.TotalPages)
		}
		if pages == 1 && len(page.Rows) != DefaultMessageListLimit {
			t.Fatalf("first paint must request one default window (%d rows), got %d", DefaultMessageListLimit, len(page.Rows))
		}
		for _, uuid := range listedUUIDs(page) {
			if seen[uuid] {
				t.Fatalf("row %s was returned twice by cursor paging", uuid)
			}
			seen[uuid] = true
			seenOrder = append(seenOrder, uuid)
		}
		if !page.HasMore {
			if page.NextBefore != "" {
				t.Fatalf("expected no next_before once has_more is false, got %q", page.NextBefore)
			}
			break
		}
		if page.NextBefore == "" {
			t.Fatal("has_more true without a next_before cursor")
		}
		cursor = page.NextBefore
	}

	if len(seen) != total {
		t.Fatalf("expected all %d rows across pages, saw %d", total, len(seen))
	}
	if pages != 3 {
		t.Fatalf("expected 3 pages for %d rows at limit=%d, got %d", total, DefaultMessageListLimit, pages)
	}

	// The order the pages were walked must be strictly newest-first.
	firstPage, _, _ := listMessagesCursorQuery(t, DB, owner, chat.UUID, "limit=1&fields=compact")
	if len(firstPage.Rows) != 1 || len(seenOrder) == 0 || seenOrder[0] != firstPage.Rows[0].UUID {
		t.Fatalf("expected the newest message first, got %v vs %v", firstPage.Rows, seenOrder[:1])
	}
}

// TestListMessagesCursorOrderIsNewestFirst pins the deterministic
// `created_at DESC, id DESC` order the cursor is built on, including the
// tie-break for rows written in the same instant.
func TestListMessagesCursorOrderIsNewestFirst(t *testing.T) {
	DB := setupChatsTestDB(t)
	owner := createUserForChatsTest(t, DB, "order-owner@example.com", false)
	bot := createUserForChatsTest(t, DB, "order-bot@example.com", false)
	chat := createChatOfType(t, DB, owner, bot, "conversation")

	first := createMessageForChatsTest(t, DB, chat, owner, bot, "first")
	second := createMessageForChatsTest(t, DB, chat, owner, bot, "second")
	third := createMessageForChatsTest(t, DB, chat, owner, bot, "third")

	// Force one shared timestamp so the `id DESC` tie-break decides the order.
	stamp := time.Now().Add(-time.Hour).UTC().Truncate(time.Second)
	for _, message := range []database.Message{first, second, third} {
		if err := DB.Model(&database.Message{}).Where("id = ?", message.ID).
			UpdateColumn("created_at", stamp).Error; err != nil {
			t.Fatalf("failed to pin created_at: %v", err)
		}
	}

	page, _, _ := listMessagesCursorQuery(t, DB, owner, chat.UUID, "limit=2")
	got := listedUUIDs(page)
	if len(got) != 2 || got[0] != third.UUID || got[1] != second.UUID {
		t.Fatalf("expected the newest two rows (id DESC tie-break) %v, got %v", []string{third.UUID, second.UUID}, got)
	}

	// The cursor of the second row must continue with the first row only.
	page2, _, _ := listMessagesCursorQuery(t, DB, owner, chat.UUID, "limit=2&before="+page.NextBefore)
	if got2 := listedUUIDs(page2); len(got2) != 1 || got2[0] != first.UUID {
		t.Fatalf("expected the older page to hold only the first row, got %v", got2)
	}
}

// TestListMessagesCursorStableUnderConcurrentInserts inserts a message between
// two page fetches and asserts the older page still starts exactly where the
// previous page ended: no duplicate, no gap (ci#1273).
func TestListMessagesCursorStableUnderConcurrentInserts(t *testing.T) {
	DB := setupChatsTestDB(t)
	owner := createUserForChatsTest(t, DB, "insert-owner@example.com", false)
	bot := createUserForChatsTest(t, DB, "insert-bot@example.com", false)
	chat := createChatOfType(t, DB, owner, bot, "conversation")

	for i := 0; i < 6; i++ {
		createMessageForChatsTest(t, DB, chat, owner, bot, "backlog")
	}

	firstPage, _, _ := listMessagesCursorQuery(t, DB, owner, chat.UUID, "limit=3&fields=compact")
	if len(firstPage.Rows) != 3 || firstPage.NextBefore == "" {
		t.Fatalf("expected a full first page with a cursor, got %d rows cursor=%q", len(firstPage.Rows), firstPage.NextBefore)
	}

	// A message lands between the two requests. It belongs at the newer end of
	// the ordering, so the older page must not shift.
	createMessageForChatsTest(t, DB, chat, owner, bot, "arrived in between")

	secondPage, _, _ := listMessagesCursorQuery(t, DB, owner, chat.UUID, "limit=3&before="+firstPage.NextBefore)
	if len(secondPage.Rows) != 3 {
		t.Fatalf("expected 3 rows on the older page, got %d", len(secondPage.Rows))
	}

	seen := map[string]bool{}
	for _, uuid := range append(listedUUIDs(firstPage), listedUUIDs(secondPage)...) {
		if seen[uuid] {
			t.Fatalf("row %s duplicated across pages after a concurrent insert (ci#1273)", uuid)
		}
		seen[uuid] = true
	}
	if len(seen) != 6 {
		t.Fatalf("expected the 6 pre-existing rows across both pages, got %d", len(seen))
	}

	// The in-between message is the newest row of the refreshed first page.
	refreshed, _, _ := listMessagesCursorQuery(t, DB, owner, chat.UUID, "limit=1")
	if len(refreshed.Rows) != 1 || seen[refreshed.Rows[0].UUID] {
		t.Fatalf("expected the in-between message to own the newest row, got %v", listedUUIDs(refreshed))
	}
}

// TestListMessagesCursorAcceptsMessageUUID keeps the documented alternative
// cursor form working: the UUID of a row the client already holds.
func TestListMessagesCursorAcceptsMessageUUID(t *testing.T) {
	DB := setupChatsTestDB(t)
	owner := createUserForChatsTest(t, DB, "uuid-owner@example.com", false)
	bot := createUserForChatsTest(t, DB, "uuid-bot@example.com", false)
	chat := createChatOfType(t, DB, owner, bot, "conversation")

	createMessageForChatsTest(t, DB, chat, owner, bot, "older")
	anchor := createMessageForChatsTest(t, DB, chat, owner, bot, "anchor")
	createMessageForChatsTest(t, DB, chat, owner, bot, "newer")

	page, _, _ := listMessagesCursorQuery(t, DB, owner, chat.UUID, "limit=10&before="+anchor.UUID)
	if len(page.Rows) != 1 || page.Rows[0].UUID != anchor.UUID && page.Rows[0].UUID == "" {
		t.Fatalf("expected the row older than the anchor UUID, got %v", listedUUIDs(page))
	}
	if page.Rows[0].Text != "older" {
		t.Fatalf("a UUID cursor must address the row before the anchor, got %q", page.Rows[0].Text)
	}
}

// TestListMessagesCursorRejectsUnknownCursor keeps a stale or foreign cursor
// from silently restarting at the newest page.
func TestListMessagesCursorRejectsUnknownCursor(t *testing.T) {
	DB := setupChatsTestDB(t)
	owner := createUserForChatsTest(t, DB, "cursor-bad@example.com", false)
	bot := createUserForChatsTest(t, DB, "cursor-bad-bot@example.com", false)
	chat := createChatOfType(t, DB, owner, bot, "conversation")
	createMessageForChatsTest(t, DB, chat, owner, bot, "only")

	req := httptest.NewRequest("GET", "/api/v1/chats/"+chat.UUID+"/messages/list?before=nonsense", nil)
	req.SetPathValue("chat_uuid", chat.UUID)
	req = withActionTasksUser(req, DB, owner)
	rr := httptest.NewRecorder()
	(&ChatsHandler{}).ListMessages(rr, req)
	if rr.Code != 400 {
		t.Fatalf("expected 400 for an unparsable cursor, got %d: %s", rr.Code, rr.Body.String())
	}
}

// heavyMessageForCompactTest writes one message carrying a long body, a long
// reasoning trace and oversized tool-call arguments - the payload shape a coder
// chat produces and the compact projection exists for.
func heavyMessageForCompactTest(t *testing.T, DB *gorm.DB, chat database.Chat, sender, receiver *database.User) database.Message {
	t.Helper()
	body := strings.Repeat("x", compactTextMaxBytes*4)
	reasoning := []string{
		strings.Repeat("r", compactReasoningMaxBytes*2),
		"second", "third", "fourth", "fifth", "sixth",
	}
	calls := make([]json.RawMessage, 6)
	for i := range calls {
		calls[i] = json.RawMessage(`{"id":"call-` + string(rune('a'+i)) + `","function":{"name":"bash","arguments":"` +
			strings.Repeat("a", compactToolCallMaxBytes*3) + `"}}`)
	}
	message := database.Message{
		ChatId:     chat.ID,
		SenderId:   sender.ID,
		ReceiverId: receiver.ID,
		DataType:   "text",
		Text:       &body,
		Reasoning:  &reasoning,
		ToolCalls:  &calls,
	}
	if err := DB.Create(&message).Error; err != nil {
		t.Fatalf("failed to create heavy message: %v", err)
	}
	return message
}

// TestListMessagesCompactProjectionCapsPayloads asserts the compact list
// projection truncates the heavy optional fields and flags them, while the
// default projection keeps the full row shape (ci#1273).
func TestListMessagesCompactProjectionCapsPayloads(t *testing.T) {
	DB := setupChatsTestDB(t)
	owner := createUserForChatsTest(t, DB, "compact-owner@example.com", false)
	bot := createUserForChatsTest(t, DB, "compact-bot@example.com", false)
	chat := createChatOfType(t, DB, owner, bot, "conversation")
	message := heavyMessageForCompactTest(t, DB, chat, owner, bot)

	compact, body, _ := listMessagesCursorQuery(t, DB, owner, chat.UUID, "limit=10&fields=compact")
	if len(compact.Rows) != 1 {
		t.Fatalf("expected 1 compact row, got %d", len(compact.Rows))
	}
	row := compact.Rows[0]
	if len(row.Text) > compactTextMaxBytes {
		t.Fatalf("compact text must be capped at %d bytes, got %d", compactTextMaxBytes, len(row.Text))
	}
	if !row.TextTruncated {
		t.Fatal("compact projection must flag truncated text")
	}
	if row.Reasoning == nil || len(*row.Reasoning) > compactReasoningMaxEntries || !row.ReasoningTruncated {
		t.Fatalf("compact reasoning must be capped and flagged, got %+v", row.Reasoning)
	}
	for _, entry := range *row.Reasoning {
		if len(entry) > compactReasoningMaxBytes {
			t.Fatalf("compact reasoning entry must be capped at %d bytes, got %d", compactReasoningMaxBytes, len(entry))
		}
	}
	if row.ToolCalls == nil || len(*row.ToolCalls) > compactToolCallMaxEntries || !row.ToolCallsTruncated {
		t.Fatalf("compact tool_calls must be capped and flagged")
	}
	// Identity and rendering fields stay untouched: the client can key the row
	// and label it without a second request.
	if row.UUID != message.UUID || row.DataType != "text" || row.SenderUUID == "" || row.SenderID != owner.ID {
		t.Fatalf("compact projection must keep row identity, got %+v", row)
	}

	full, _, _ := listMessagesCursorQuery(t, DB, owner, chat.UUID, "limit=10")
	if len(full.Rows) != 1 {
		t.Fatalf("expected 1 default row, got %d", len(full.Rows))
	}
	if len(full.Rows[0].Text) <= compactTextMaxBytes || full.Rows[0].TextTruncated {
		t.Fatalf("the default projection must keep the full text, got %d bytes (truncated=%v)",
			len(full.Rows[0].Text), full.Rows[0].TextTruncated)
	}
	if len(compact.Rows[0].Text) >= len(full.Rows[0].Text) {
		t.Fatalf("expected the compact body to be shorter than the default one (%d vs %d bytes)",
			len(compact.Rows[0].Text), len(full.Rows[0].Text))
	}
	if len(body) == 0 {
		t.Fatal("expected a response body")
	}
}

// TestListMessagesCompactKeepsFirstPaintBudget asserts the acceptance budget:
// a window of heavy coder rows stays well under 250 KB when the compact
// projection is requested, and exceeds it without (ci#1273).
func TestListMessagesCompactKeepsFirstPaintBudget(t *testing.T) {
	DB := setupChatsTestDB(t)
	owner := createUserForChatsTest(t, DB, "budget-owner@example.com", false)
	bot := createUserForChatsTest(t, DB, "budget-bot@example.com", false)
	chat := createChatOfType(t, DB, owner, bot, "conversation")
	for i := 0; i < DefaultMessageListLimit+20; i++ {
		heavyMessageForCompactTest(t, DB, chat, owner, bot)
	}

	const budget = 250 * 1024
	compact, compactBody, _ := listMessagesCursorQuery(t, DB, owner, chat.UUID,
		"limit=40&fields=compact")
	if len(compact.Rows) != DefaultMessageListLimit {
		t.Fatalf("expected the full first window, got %d rows", len(compact.Rows))
	}
	if len(compactBody) > budget {
		t.Fatalf("compact first paint must stay under %d bytes, got %d", budget, len(compactBody))
	}
	if compact.NextBefore == "" {
		t.Fatal("expected a cursor for the older window")
	}

	_, fullBody, _ := listMessagesCursorQuery(t, DB, owner, chat.UUID, "limit=40")
	if len(fullBody) <= len(compactBody) {
		t.Fatalf("expected the default projection to be larger than the compact one (%d vs %d bytes)",
			len(fullBody), len(compactBody))
	}
}

// TestListMessagesLegacyPageParamStillCounted guards the one-release offset
// path: supplying `page=` keeps answering total_pages.
func TestListMessagesLegacyPageParamStillCounted(t *testing.T) {
	DB := setupChatsTestDB(t)
	owner := createUserForChatsTest(t, DB, "legacy-owner@example.com", false)
	bot := createUserForChatsTest(t, DB, "legacy-bot@example.com", false)
	chat := createChatOfType(t, DB, owner, bot, "conversation")
	for i := 0; i < 4; i++ {
		createMessageForChatsTest(t, DB, chat, owner, bot, "legacy")
	}

	page, _, counts := listMessagesCursorQuery(t, DB, owner, chat.UUID, "limit=2&page=1")
	if page.TotalPages != 2 {
		t.Fatalf("expected the legacy offset path to answer total_pages=2, got %d", page.TotalPages)
	}
	if counts == 0 {
		t.Fatal("the legacy offset path is expected to COUNT")
	}
	if page.NextBefore != "" {
		t.Fatalf("the offset path must not emit a cursor, got %q", page.NextBefore)
	}
	if page.HasMore {
		t.Fatal("the offset path must not advertise cursor paging")
	}
}
