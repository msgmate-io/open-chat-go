package integrationhost

import (
	"bytes"
	"context"
	"errors"
	"testing"

	"backend/runtimecfg"
	"backend/secretstore"

	"git.msgmate.io/open-chat/open-chat-go-integration-interface/integrationinterface"
)

func TestSecretsSealUnsealViaHost(t *testing.T) {
	runtimecfg.SetAll(map[string]runtimecfg.Value{
		"OPEN_CHAT_SEAL_KEY": {Value: "integrationhost-test-master", Sensitive: true},
	})
	t.Cleanup(func() {
		runtimecfg.SetAll(nil)
		secretstore.SetConfigBlocks(nil)
		integrationinterface.SetHost(nil)
	})
	Install()

	secrets := integrationinterface.RequireHost().Secrets()
	if secrets.ProviderName() == "" {
		t.Fatal("expected an active secret provider with OPEN_CHAT_SEAL_KEY set")
	}

	ctx := context.Background()
	plaintext := []byte("synthetic-bot-token-never-plaintext")
	envelope, err := secrets.Seal(ctx, integrationinterface.SecretSealRequest{
		Scope:     "integration:slack",
		Label:     "workspace.bot_token",
		Location:  "slack_workspaces:workspace-uuid:bot_token",
		Plaintext: plaintext,
	})
	if err != nil {
		t.Fatalf("seal: %v", err)
	}
	if envelope.Algorithm == "" || envelope.Ref == "" {
		t.Fatalf("expected algorithm and ref on sealed envelope: %+v", envelope)
	}
	if bytes.Contains(envelope.Data, plaintext) {
		t.Fatal("sealed envelope must not contain plaintext")
	}

	got, err := secrets.Unseal(ctx, envelope)
	if err != nil {
		t.Fatalf("unseal: %v", err)
	}
	if !bytes.Equal(got, plaintext) {
		t.Fatalf("unsealed plaintext mismatch: %q", got)
	}
}

func TestSecretsSealFailsClosedWithoutProvider(t *testing.T) {
	runtimecfg.SetAll(map[string]runtimecfg.Value{})
	t.Cleanup(func() { runtimecfg.SetAll(nil) })
	Install()

	_, err := integrationinterface.RequireHost().Secrets().Seal(context.Background(), integrationinterface.SecretSealRequest{
		Scope:     "integration:slack",
		Plaintext: []byte("value"),
	})
	if err == nil {
		t.Fatal("expected seal to fail when no secret provider is configured")
	}
	if !errors.Is(err, secretstore.ErrNoProvider) {
		t.Fatalf("expected ErrNoProvider, got %v", err)
	}
}

func TestSecretsResolveConfigValue(t *testing.T) {
	runtimecfg.SetAll(map[string]runtimecfg.Value{
		"OPEN_CHAT_SEAL_KEY": {Value: "integrationhost-test-master", Sensitive: true},
	})
	t.Cleanup(func() {
		runtimecfg.SetAll(nil)
		secretstore.SetConfigBlocks(nil)
		integrationinterface.SetHost(nil)
	})
	Install()

	secrets := integrationinterface.RequireHost().Secrets()
	block, err := secretstore.Seal(context.Background(), secretstore.SealParams{
		Scope:     "config",
		Label:     "env.SLACK_BOT_TOKEN",
		Location:  "env:SLACK_BOT_TOKEN",
		Plaintext: []byte("synthetic-config-secret"),
	})
	if err != nil {
		t.Fatalf("seal config block: %v", err)
	}
	secretstore.SetConfigBlocks(map[string]secretstore.Block{block.Ref: block})

	resolved, err := secrets.ResolveConfigValue(context.Background(), secretstore.BlockRefString(block.Ref))
	if err != nil {
		t.Fatalf("resolve config value: %v", err)
	}
	if resolved != "synthetic-config-secret" {
		t.Fatalf("unexpected resolved value %q", resolved)
	}
	plain, err := secrets.ResolveConfigValue(context.Background(), "plain-value")
	if err != nil || plain != "plain-value" {
		t.Fatalf("plain value should pass through unchanged, got %q err=%v", plain, err)
	}
}
