package backend

import (
	"bytes"
	"context"
	"testing"

	"backend/integrationboot"
	"backend/secretstore"
)

func TestConfigSecretResolution(t *testing.T) {
	t.Setenv("OPEN_CHAT_SEAL_KEY", "test-master-key")
	provider := secretstore.Active()
	if provider == nil {
		t.Skip("no secret provider is active in this build")
	}

	password := ""
	if secretstore.ProviderRequiresPassword(provider) {
		password = "test-secret-password"
	}

	ctx := context.Background()
	if _, err := provider.Authorize(ctx, secretstore.AuthParams{
		SessionKey: secretstore.BootSessionKey,
		Password:   password,
	}); err != nil {
		t.Fatalf("authorize: %v", err)
	}
	block, err := provider.Seal(ctx, secretstore.SealParams{
		Scope:     "config",
		Label:     "OPENAI_API_KEY",
		Plaintext: []byte("sk-test-value"),
	})
	if err != nil {
		t.Fatalf("seal: %v", err)
	}

	cfg := openChatConfig{
		Env: map[string]interface{}{
			"OPENAI_API_KEY": map[string]interface{}{tvaultRefKey: block.Ref},
			"PLAIN_VALUE":    "plain",
		},
		Secrets: map[string]secretstore.Block{block.Ref: block},
	}

	args := []string{"open-chat", "server"}
	if password != "" {
		args = append(args, "--secret-password", password)
	}
	secretValues, err := resolveConfigSecretValues(cfg, args)
	if err != nil {
		t.Fatalf("resolve config secrets: %v", err)
	}
	updates, err := flattenConfigEnv(cfg, secretValues)
	if err != nil {
		t.Fatalf("flatten: %v", err)
	}
	if updates["OPENAI_API_KEY"] != "sk-test-value" {
		t.Fatalf("expected decrypted value, got %q", updates["OPENAI_API_KEY"])
	}
	if updates["PLAIN_VALUE"] != "plain" {
		t.Fatalf("expected plain value, got %q", updates["PLAIN_VALUE"])
	}
}

func TestFlattenConfigEnvRejectsDanglingRef(t *testing.T) {
	cfg := openChatConfig{
		Env: map[string]interface{}{
			"OPENAI_API_KEY": map[string]interface{}{tvaultRefKey: "missing-ref"},
		},
	}
	if _, err := flattenConfigEnv(cfg, nil); err == nil {
		t.Fatalf("expected a dangling $tvault reference to fail")
	}
}

func TestExtractSecretRef(t *testing.T) {
	if ref, ok := extractSecretRef(map[string]interface{}{tvaultRefKey: "abc"}); !ok || ref != "abc" {
		t.Fatalf("expected marker map to resolve, got %q ok=%v", ref, ok)
	}
	if ref, ok := extractSecretRef("tvault://abc"); !ok || ref != "abc" {
		t.Fatalf("expected tvault:// string to resolve, got %q ok=%v", ref, ok)
	}
	if _, ok := extractSecretRef(map[string]interface{}{tvaultRefKey: "abc", "extra": "x"}); ok {
		t.Fatalf("expected multi-key map to be ignored")
	}
	if _, ok := extractSecretRef("plain"); ok {
		t.Fatalf("expected plain string to be ignored")
	}
}

func TestConfigSecretResolutionOnlyDecryptsReferencedBlocks(t *testing.T) {
	t.Setenv("OPEN_CHAT_SEAL_KEY", "test-master-key")
	provider := secretstore.Active()
	if provider == nil {
		t.Skip("no secret provider is active in this build")
	}
	ctx := context.Background()
	password := "test-secret-password"
	if secretstore.ProviderRequiresPassword(provider) {
		if _, err := provider.Authorize(ctx, secretstore.AuthParams{SessionKey: secretstore.BootSessionKey, Password: password}); err != nil {
			t.Fatalf("authorize: %v", err)
		}
	} else {
		password = ""
	}
	referenced, err := provider.Seal(ctx, secretstore.SealParams{Scope: "config", Plaintext: []byte("needed-value")})
	if err != nil {
		t.Fatalf("seal referenced: %v", err)
	}
	unreferenced, err := provider.Seal(ctx, secretstore.SealParams{Scope: "config", Plaintext: []byte("dynamic-value")})
	if err != nil {
		t.Fatalf("seal unreferenced: %v", err)
	}
	// Corrupt the unreferenced block: it must never be touched at boot.
	unreferenced.Data = []byte("not-a-valid-ciphertext")

	cfg := openChatConfig{
		Env: map[string]interface{}{
			"NEEDED": map[string]interface{}{tvaultRefKey: referenced.Ref},
		},
		Secrets: map[string]secretstore.Block{
			referenced.Ref:   referenced,
			unreferenced.Ref: unreferenced,
		},
	}
	values, err := resolveConfigSecretValuesWithPassword(cfg, func() (string, error) {
		return password, nil
	})
	if err != nil {
		t.Fatalf("resolve referenced block: %v", err)
	}
	if len(values) != 1 || values[referenced.Ref] != "needed-value" {
		t.Fatalf("expected only the referenced block to be decrypted, got %#v", values)
	}
	if _, ok := values[unreferenced.Ref]; ok {
		t.Fatalf("unreferenced block was decrypted eagerly")
	}
}

func TestDeclaredIntegrationKeyReceivesDeferredRef(t *testing.T) {
	integrationboot.ClearEncryptedConfigSupportForTests()
	t.Cleanup(integrationboot.ClearEncryptedConfigSupportForTests)
	integrationboot.RegisterEncryptedConfigSupport("example", "kubeconfig")

	block := secretstore.Block{Ref: "ref-dynamic", KeyRef: "archive-key", Scope: "config", Algorithm: secretstore.AlgoTVaultV3, Data: []byte("ciphertext")}
	blocks := map[string]secretstore.Block{block.Ref: block}
	value := map[string]interface{}{tvaultRefKey: block.Ref}

	got, err := resolveIntegrationSecretValueFor("example", "kubeconfig", value, blocks, nil)
	if err != nil {
		t.Fatalf("declared integration key should not need eager decrypt: %v", err)
	}
	if got != "tvault://ref-dynamic" {
		t.Fatalf("expected deferred tvault:// reference, got %q", got)
	}
	// Undeclared integration key still resolves eagerly and fails closed when
	// the ref is missing from secretValues.
	if _, err := resolveIntegrationSecretValueFor("example", "other_key", value, blocks, nil); err == nil {
		t.Fatalf("expected undeclared key with missing eager secret to fail")
	}
	// A declared key still refuses a dangling reference.
	if _, err := resolveIntegrationSecretValueFor("example", "kubeconfig", map[string]interface{}{tvaultRefKey: "missing"}, blocks, nil); err == nil {
		t.Fatalf("expected dangling $tvault ref to fail")
	}
}

func TestBootstrapSecretRefsResolveAndCollect(t *testing.T) {
	rawUsers := []byte(`{"username":"admin","password":"x"}`)
	rawKeys := []byte(`[{"name":"k1","private_key":{"$tvault":"ref-key"}}]`)
	cfg := openChatConfig{
		Secrets: map[string]secretstore.Block{
			"ref-key": {Ref: "ref-key", Algorithm: secretstore.AlgoTVaultV3, Data: []byte("x")},
		},
		Bootstrap: &openChatBootstrapConfig{
			Users: rawUsers,
			SSH:   &openChatSSHBootstrapConfig{Keys: rawKeys},
		},
	}
	refs := collectNeededConfigSecretRefs(cfg)
	if len(refs) != 1 || refs[0] != "ref-key" {
		t.Fatalf("expected bootstrap ref collection, got %v", refs)
	}
	if err := resolveBootstrapSecretRefs(cfg.Bootstrap, map[string]string{"ref-key": "PRIVATE-KEY-PLAINTEXT"}); err != nil {
		t.Fatalf("resolve bootstrap refs: %v", err)
	}
	if !bytes.Contains(cfg.Bootstrap.SSH.Keys, []byte("PRIVATE-KEY-PLAINTEXT")) {
		t.Fatalf("bootstrap ssh key spec was not resolved: %s", cfg.Bootstrap.SSH.Keys)
	}
	if bytes.Contains(cfg.Bootstrap.SSH.Keys, []byte("$tvault")) {
		t.Fatalf("bootstrap spec still carries a $tvault marker: %s", cfg.Bootstrap.SSH.Keys)
	}
}

func TestConfigBlocksRegistryExposesMetadataWithoutCiphertext(t *testing.T) {
	secretstore.SetConfigBlocks(map[string]secretstore.Block{
		"ref-a": {
			Ref:       "ref-a",
			Scope:     "config",
			Label:     "kubeconfig",
			Location:  "config:kubeconfigs/msgmate_sandboxes.yaml",
			KeyRef:    "archive-key",
			Algorithm: secretstore.AlgoTVaultV3,
			Data:      []byte("ciphertext"),
		},
	})
	t.Cleanup(func() { secretstore.SetConfigBlocks(nil) })
	meta := secretstore.ConfigBlockMetadata()
	if len(meta) != 1 || meta["ref-a"].KeyRef != "archive-key" || len(meta["ref-a"].Data) != 0 {
		t.Fatalf("unexpected metadata: %#v", meta)
	}
	if block, ok := secretstore.LookupConfigBlock("ref-a"); !ok || string(block.Data) != "ciphertext" {
		t.Fatalf("lookup did not return the ciphertext block: %#v ok=%v", block, ok)
	}
}

func TestNestedIntegrationSecretRefsResolve(t *testing.T) {
	blocks := map[string]secretstore.Block{
		"ref-nested": {Ref: "ref-nested", Algorithm: secretstore.AlgoTVaultV3, Data: []byte("x")},
	}
	value := []interface{}{
		map[string]interface{}{
			"name":       "cluster",
			"kubeconfig": map[string]interface{}{tvaultRefKey: "ref-nested"},
		},
	}
	secrets := map[string]string{"ref-nested": "apiVersion: v1\nkind: Config\n"}
	refs := collectNeededConfigSecretRefs(openChatConfig{
		Integrations: map[string]map[string]interface{}{
			"kubernetes": {"bootstrap_clusters": value},
		},
	})
	if len(refs) != 1 || refs[0] != "ref-nested" {
		t.Fatalf("expected nested ref to be collected, got %v", refs)
	}
	got, err := resolveIntegrationSecretValueFor("kubernetes", "bootstrap_clusters", value, blocks, secrets)
	if err != nil {
		t.Fatalf("resolve nested integration value: %v", err)
	}
	if bytes.Contains([]byte(got), []byte("$tvault")) || bytes.Contains([]byte(got), []byte("tvault://")) {
		t.Fatalf("nested marker remained in integration value: %s", got)
	}
	if !bytes.Contains([]byte(got), []byte("apiVersion: v1")) {
		t.Fatalf("nested kubeconfig was not resolved: %s", got)
	}
}

func TestConfigSecretRefSourcesTagStartupReferences(t *testing.T) {
	integrationboot.ClearEncryptedConfigSupportForTests()
	t.Cleanup(integrationboot.ClearEncryptedConfigSupportForTests)
	integrationboot.RegisterEncryptedConfigSupport("docker", "kubeconfig")

	cfg := openChatConfig{
		Env: map[string]interface{}{
			"STARTUP_ENV": map[string]interface{}{tvaultRefKey: "ref-env"},
		},
		Integrations: map[string]map[string]interface{}{
			"docker":     {"kubeconfig": map[string]interface{}{tvaultRefKey: "ref-dynamic"}},
			"kubernetes": {"bootstrap_clusters": []interface{}{map[string]interface{}{"kubeconfig": map[string]interface{}{tvaultRefKey: "ref-integration"}}}},
		},
		Bootstrap: &openChatBootstrapConfig{
			SSH: &openChatSSHBootstrapConfig{Keys: []byte(`[{"name":"k1","private_key":{"$tvault":"ref-bootstrap"}}]`)},
		},
	}
	refs, sources := collectNeededConfigSecretRefsWithSources(cfg)
	want := map[string]string{
		"ref-env":         "env",
		"ref-bootstrap":   "bootstrap",
		"ref-integration": "integration",
	}
	if len(refs) != len(want) {
		t.Fatalf("refs = %v, want %v", refs, want)
	}
	for ref, source := range want {
		if sources[ref] != source {
			t.Fatalf("source[%s] = %q, want %q (all=%v)", ref, sources[ref], source, sources)
		}
	}
	if _, ok := sources["ref-dynamic"]; ok {
		t.Fatalf("declared integration block must be deferred, not boot-decrypted: %v", sources)
	}
}

func TestResolveConfigSecretValuesRecordsBootPlaintext(t *testing.T) {
	t.Setenv("OPEN_CHAT_SEAL_KEY", "test-master-key")
	provider := secretstore.Active()
	if provider == nil {
		t.Skip("no secret provider is active in this build")
	}
	password := ""
	if secretstore.ProviderRequiresPassword(provider) {
		password = "test-secret-password"
	}
	ctx := context.Background()
	if _, err := provider.Authorize(ctx, secretstore.AuthParams{SessionKey: secretstore.BootSessionKey, Password: password}); err != nil {
		t.Fatalf("authorize: %v", err)
	}
	block, err := provider.Seal(ctx, secretstore.SealParams{Scope: "config", Label: "STARTUP_ENV", Plaintext: []byte("boot-plaintext")})
	if err != nil {
		t.Fatalf("seal: %v", err)
	}
	cfg := openChatConfig{
		Env:     map[string]interface{}{"STARTUP_ENV": map[string]interface{}{tvaultRefKey: block.Ref}},
		Secrets: map[string]secretstore.Block{block.Ref: block},
	}
	if _, err := resolveConfigSecretValuesWithPassword(cfg, func() (string, error) { return password, nil }); err != nil {
		t.Fatalf("resolve: %v", err)
	}
	value, ok := secretstore.BootDecryptedConfigValue(block.Ref)
	if !ok || value.Value != "boot-plaintext" || value.Source != "env" {
		t.Fatalf("unexpected boot value %+v ok=%v", value, ok)
	}
	secretstore.SetBootDecryptedConfigValues(nil)
}
