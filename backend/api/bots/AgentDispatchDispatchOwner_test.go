package bots

import (
	"backend/database"
	"testing"
)

// ci#1976: an integration/bot session (eg the private code_factory integration)
// dispatches interactions with an automated principal. Because that principal
// owns no bot runtime row itself, resolveActingUser hands it back unchanged and
// the interaction chat used to be created bot-to-bot — leaving no human
// participant, so the started interaction event carried an empty HumanUserIDs
// and the internal-automations `interaction_label` automation never fired. The
// dispatch must therefore be re-homed on the target runtime's owner.
func TestActingUserForDispatchResolvesRuntimeOwnerForAutomatedSession(t *testing.T) {
	DB := setupBotsTestDB(t)

	owner := createUserForBotsTest(t, DB, "runtime-owner", false)
	runtime, botUser := createBotRuntimeForTest(t, DB, owner, "code-factory-runtime")

	// The integration's own automated session user owns no runtime row.
	integrationUser := database.User{
		Name:        "code factory integration",
		Username:    "code_factory_integration",
		Email:       "code_factory_integration@bot.local",
		IsAutomated: true,
	}
	if err := DB.Create(&integrationUser).Error; err != nil {
		t.Fatalf("failed to create integration user: %v", err)
	}

	resolved := actingUserForDispatch(DB, &integrationUser, runtime)
	if resolved == nil {
		t.Fatalf("expected a resolved acting user, got nil")
	}
	if resolved.ID != owner.ID {
		t.Fatalf("expected the dispatch to be re-homed on the runtime owner %d, got %d (%s)", owner.ID, resolved.ID, resolved.Username)
	}
	if resolved.IsAutomated {
		t.Fatalf("expected the resolved acting user to be human, got automated user %s", resolved.Username)
	}

	// Sanity check: the runtime's bot user is automated, so a chat between it and
	// the resolved acting user has exactly one human participant.
	if !botUser.IsAutomated {
		t.Fatalf("fixture invariant broken: bot user %s should be automated", botUser.Username)
	}

	// A human session keeps acting as itself.
	human := createUserForBotsTest(t, DB, "human-dispatcher", false)
	if got := actingUserForDispatch(DB, human, runtime); got == nil || got.ID != human.ID {
		t.Fatalf("expected a human dispatch to keep its own principal, got %+v", got)
	}

	// No fallback loop: the resolved owner is already the human owner, and a
	// runtime without an owner leaves the automated principal untouched.
	unowned := database.BotRuntimeConfig{BotUserId: botUser.ID, Name: "unowned-runtime"}
	if got := actingUserForDispatch(DB, &integrationUser, unowned); got == nil || got.ID != integrationUser.ID {
		t.Fatalf("expected an ownerless runtime to keep the automated principal, got %+v", got)
	}
}
