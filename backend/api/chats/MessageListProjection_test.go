package chats

import (
	"strings"
	"testing"

	"backend/database"

	"gorm.io/gorm"
)

// TestListMessagesProjectionSkipsLegacyContent guards ci#1284: the transcript
// list must not select the legacy `content` bytea column.
//
// `messages.content` is legacy payload storage that only the attachment paths
// read; it lives in TOAST next to the equally large `reasoning` jsonb, so
// selecting the full row detoasted a large blob per listed message and made the
// message list one of the slowest read paths on ci.msgmate.io. The list keeps
// `reasoning` (the endpoint returns it) and drops `content`.
func TestListMessagesProjectionSkipsLegacyContent(t *testing.T) {
	DB := setupChatsTestDB(t)
	owner := createUserForChatsTest(t, DB, "projection-owner@example.com", false)
	partner := createUserForChatsTest(t, DB, "projection-partner@example.com", false)
	chat := createChatOfType(t, DB, owner, partner, "conversation")

	text := "hello from the list"
	reasoning := []string{"a thought"}
	legacyPayload := []byte(strings.Repeat("legacy-toast-", 64))
	message := database.Message{
		ChatId:     chat.ID,
		SenderId:   owner.ID,
		ReceiverId: partner.ID,
		DataType:   "text",
		Text:       &text,
		Reasoning:  &reasoning,
		Content:    &legacyPayload,
	}
	if err := DB.Create(&message).Error; err != nil {
		t.Fatalf("failed to create message: %v", err)
	}

	statements := make([]string, 0, 4)
	if err := DB.Callback().Query().After("gorm:query").
		Register("test:capture_message_projection", func(tx *gorm.DB) {
			statements = append(statements, tx.Statement.SQL.String())
		}); err != nil {
		t.Fatalf("failed to register statement capture: %v", err)
	}
	t.Cleanup(func() {
		DB.Callback().Query().Remove("test:capture_message_projection")
	})

	// "GET issues no writes": the list endpoint used to touch rows on read (a
	// DELETE on the streaming GET, marker updates on the status paths). A write
	// here is a regression, so any create/update/delete during the request fails
	// the test instead of only showing up as load in production.
	writes := captureWrites(t, DB)

	page := listMessagesPage(t, DB, owner, chat.UUID, 10, 1)
	if len(*writes) != 0 {
		t.Fatalf("message list GET issued writes (ci#1284): %v", *writes)
	}
	if len(page.Rows) != 1 {
		t.Fatalf("expected 1 listed message, got %d", len(page.Rows))
	}

	// This has to stay a projection and not become data loss: text and
	// reasoning are still part of the response.
	row := page.Rows[0]
	if row.Text != text {
		t.Fatalf("listed text = %q, want %q", row.Text, text)
	}
	if row.Reasoning == nil || len(*row.Reasoning) != 1 || (*row.Reasoning)[0] != reasoning[0] {
		t.Fatalf("listed reasoning = %v, want %v", row.Reasoning, reasoning)
	}

	sawMessageSelect := false
	for _, statement := range statements {
		normalised := strings.ReplaceAll(statement, "`", "")
		if !strings.Contains(normalised, "FROM messages") {
			continue
		}
		// database.Paginate runs its own COUNT query; it selects no columns and
		// is not what this guard is about.
		if strings.Contains(strings.ToLower(normalised), "count(") {
			continue
		}
		sawMessageSelect = true
		if strings.Contains(normalised, "content") {
			t.Fatalf("message list query still selects the legacy content column (ci#1284): %s", statement)
		}
		if !strings.Contains(normalised, "reasoning") {
			t.Fatalf("message list query dropped the reasoning column the response needs: %s", statement)
		}
	}
	if !sawMessageSelect {
		t.Fatalf("captured no message select statement at all: %v", statements)
	}
}
