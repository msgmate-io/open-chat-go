package integrationhost

import (
	"context"
	"fmt"
	"strings"

	"backend/secretstore"

	"git.msgmate.io/open-chat/open-chat-go-integration-interface/integrationinterface"
)

// secretsAdapter implements integrationinterface.Secrets on top of the core's
// shared secretstore. Integrations hand over plaintext plus non-secret metadata
// and persist the returned opaque envelope; provider selection (tvault or the
// OPEN_CHAT_SEAL_KEY local-master fallback) stays a core concern.
type secretsAdapter struct{}

func (secretsAdapter) ProviderName() string {
	provider := secretstore.Active()
	if provider == nil {
		return ""
	}
	return provider.Name()
}

func (secretsAdapter) Seal(ctx context.Context, req integrationinterface.SecretSealRequest) (integrationinterface.SecretEnvelope, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	block, err := secretstore.Seal(ctx, secretstore.SealParams{
		OwnerUUID: strings.TrimSpace(req.OwnerUUID),
		Scope:     strings.TrimSpace(req.Scope),
		Label:     strings.TrimSpace(req.Label),
		Location:  strings.TrimSpace(req.Location),
		KeyRef:    strings.TrimSpace(req.KeyRef),
		Algorithm: strings.TrimSpace(req.Algorithm),
		Plaintext: append([]byte(nil), req.Plaintext...),
	})
	if err != nil {
		return integrationinterface.SecretEnvelope{}, fmt.Errorf("secrets: seal: %w", err)
	}
	return secretEnvelopeFromBlock(block), nil
}

func (secretsAdapter) Unseal(ctx context.Context, envelope integrationinterface.SecretEnvelope) ([]byte, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	block := secretBlockFromEnvelope(envelope)
	plaintext, err := secretstore.Unseal(ctx, block)
	if err != nil {
		return nil, fmt.Errorf("secrets: unseal: %w", err)
	}
	return plaintext, nil
}

func (secretsAdapter) ResolveConfigValue(ctx context.Context, value string) (string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	resolved, err := secretstore.ResolveConfigValue(ctx, strings.TrimSpace(value))
	if err != nil {
		return "", fmt.Errorf("secrets: resolve config value: %w", err)
	}
	return resolved, nil
}

func secretEnvelopeFromBlock(block secretstore.Block) integrationinterface.SecretEnvelope {
	return integrationinterface.SecretEnvelope{
		Ref:       block.Ref,
		OwnerUUID: block.OwnerUUID,
		Scope:     block.Scope,
		Label:     block.Label,
		Location:  block.Location,
		KeyRef:    block.KeyRef,
		Algorithm: block.Algorithm,
		Data:      append([]byte(nil), block.Data...),
		CreatedAt: block.CreatedAt,
	}
}

func secretBlockFromEnvelope(envelope integrationinterface.SecretEnvelope) secretstore.Block {
	return secretstore.Block{
		Ref:       envelope.Ref,
		OwnerUUID: envelope.OwnerUUID,
		Scope:     envelope.Scope,
		Label:     envelope.Label,
		Location:  envelope.Location,
		KeyRef:    envelope.KeyRef,
		Algorithm: envelope.Algorithm,
		Data:      append([]byte(nil), envelope.Data...),
		CreatedAt: envelope.CreatedAt,
	}
}
