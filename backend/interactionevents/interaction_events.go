package interactionevents

import (
	"context"
	"time"

	"backend/database"
	"backend/logging"

	"git.msgmate.io/open-chat/open-chat-go-integration-interface/integrationinterface"
	"gorm.io/gorm"
)

// EmitInteractionEvent fans an interaction lifecycle event out to every
// integration that registered an InteractionEventSink. It is called off the
// request path: each sink runs in its own goroutine and its error is only
// logged, so a slow or failing integration can never delay or fail the chat.
func EmitInteractionEvent(ctx context.Context, event integrationinterface.InteractionEvent) {
	sinks := integrationinterface.InteractionEventSinks()
	if len(sinks) == 0 {
		return
	}
	if event.OccurredAt.IsZero() {
		event.OccurredAt = time.Now().UTC()
	}
	for _, ref := range sinks {
		sink := ref.Sink
		name := ref.IntegrationName
		go func() {
			defer func() {
				if recovered := recover(); recovered != nil {
					logging.Errorf("interaction event sink %q panicked: %v", name, recovered)
				}
			}()
			if err := sink(context.WithoutCancel(ctx), event); err != nil {
				logging.Errorf("interaction event sink %q failed (%s chat %s): %v", name, event.Kind, event.ChatUUID, err)
			}
		}()
	}
}

// BuildInteractionEvent assembles the participant lists for a chat so the core
// never re-implements the automated/human split per call site.
func BuildInteractionEvent(db *gorm.DB, chat database.Chat, kind, messageUUID string) integrationinterface.InteractionEvent {
	event := integrationinterface.InteractionEvent{
		DB:          db,
		Kind:        kind,
		ChatUUID:    chat.UUID,
		ChatType:    chat.ChatType,
		MessageUUID: messageUUID,
		OccurredAt:  time.Now().UTC(),
	}
	participants := []struct {
		id   uint
		user database.User
	}{{chat.User1Id, chat.User1}, {chat.User2Id, chat.User2}}
	for _, participant := range participants {
		if participant.id == 0 {
			continue
		}
		event.UserIDs = append(event.UserIDs, participant.id)
		if participant.user.IsAutomated {
			event.AutomatedUserIDs = append(event.AutomatedUserIDs, participant.id)
		} else {
			event.HumanUserIDs = append(event.HumanUserIDs, participant.id)
		}
	}
	return event
}

// EmitChatInteractionStarted emits the "started" event for a freshly created
// chat that involves an automated participant. Chats without an agent are not
// interactions and are ignored.
func EmitChatInteractionStarted(ctx context.Context, db *gorm.DB, chat database.Chat) {
	event := BuildInteractionEvent(db, chat, integrationinterface.InteractionEventStarted, "")
	if len(event.AutomatedUserIDs) == 0 || len(event.HumanUserIDs) == 0 {
		return
	}
	EmitInteractionEvent(ctx, event)
}
