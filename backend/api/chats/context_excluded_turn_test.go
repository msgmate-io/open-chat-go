package chats

import (
	"testing"

	"backend/database"
)

// TestIsContextExcludedTurnRow pins the ci#1760 contract used by the chat-send
// path: an interaction_start audit row is persisted as a bot message but is not
// a turn boundary, so it must not drive auto-continue, post-interaction actions
// or completion notifications.
func TestIsContextExcludedTurnRow(t *testing.T) {
	tests := []struct {
		name string
		meta string
		want bool
	}{
		{
			name: "startup row",
			meta: `{"context":{"exclude":true},"interaction_start":{"step":"checkout","tool":"git_clone"}}`,
			want: true,
		},
		{
			name: "context excluded as a bare flag",
			meta: `{"context":true}`,
			want: true,
		},
		{
			name: "exclude false is a normal row",
			meta: `{"context":{"exclude":false}}`,
			want: false,
		},
		{
			name: "finished turn",
			meta: `{"finished":true,"total_time":"1s"}`,
			want: false,
		},
		{
			name: "unrelated context key",
			meta: `{"context_summary":"none"}`,
			want: false,
		},
		{
			name: "no metadata",
			meta: ``,
			want: false,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			message := database.Message{}
			if tc.meta != "" {
				message.MetaData = database.JSONRaw(tc.meta)
			}
			if got := isContextExcludedTurnRow(message); got != tc.want {
				t.Fatalf("isContextExcludedTurnRow = %v, want %v", got, tc.want)
			}
		})
	}
}
