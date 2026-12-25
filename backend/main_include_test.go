package backend

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"backend/integrationboot"
)

func writeIncludeTestFile(t *testing.T, dir, rel, content string) {
	t.Helper()
	full := filepath.Join(dir, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", rel, err)
	}
	if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
		t.Fatalf("write %s: %v", rel, err)
	}
}

// TestLoadOpenChatConfigIncludesStructuredNodes covers the three node shapes a
// "$include.<path>" marker can substitute: a mapping (env), a list
// (bootstrap.bots) and a scalar (an env value).
func TestLoadOpenChatConfigIncludesStructuredNodes(t *testing.T) {
	dir := t.TempDir()
	writeIncludeTestFile(t, dir, "env/env.yaml", "NODE_VERSION: \"20\"\nDEBUG: \"false\"\n")
	writeIncludeTestFile(t, dir, "env/scalar.yaml", "scalar-included\n")
	writeIncludeTestFile(t, dir, "bootstrap/bots.yaml", `- primary_owner: admin
  bot:
    username: included-bot
    name: Included Bot
    password: IncludedBotPass1!
  default_shared_config:
    model: test/model
`)
	raw := []byte(`env: $include.env/env.yaml
bootstrap:
  bots: $include.bootstrap/bots.yaml
  users:
    - username: admin
      password: AdminPass1!
      is_admin: true
`)
	cfg, err := loadOpenChatConfig(raw, filepath.Join(dir, "open-chat.yaml"))
	if err != nil {
		t.Fatalf("loadOpenChatConfig rejected structured includes: %v", err)
	}
	if cfg.Env["NODE_VERSION"] != "20" || cfg.Env["DEBUG"] != "false" {
		t.Fatalf("env mapping include not substituted: %#v", cfg.Env)
	}
	if cfg.Bootstrap == nil || len(cfg.Bootstrap.Bots) == 0 || !strings.Contains(string(cfg.Bootstrap.Bots), "included-bot") {
		t.Fatalf("bootstrap.bots list include not substituted: %+v", cfg.Bootstrap)
	}
	if !strings.Contains(string(cfg.Bootstrap.Users), "admin") {
		t.Fatalf("bootstrap.users list not preserved next to bot include: %s", cfg.Bootstrap.Users)
	}

	// scalar include as a map value
	dir2 := t.TempDir()
	writeIncludeTestFile(t, dir2, "scalar.yaml", "from-scalar-include\n")
	cfg, err = loadOpenChatConfig([]byte("env:\n  SCALAR: $include.scalar.yaml\n"), filepath.Join(dir2, "open-chat.yaml"))
	if err != nil {
		t.Fatalf("loadOpenChatConfig rejected scalar include: %v", err)
	}
	if got := cfg.Env["SCALAR"]; got != "from-scalar-include" {
		t.Fatalf("scalar include not substituted: %#v", got)
	}
}

// TestLoadOpenChatConfigIncludeResolvesNestedFileAndAnchorMarkers proves nested
// includes expand recursively and "$file."/"$anchors." markers inside an
// included fragment resolve in the normal later phases relative to the config
// root.
func TestLoadOpenChatConfigIncludeResolvesNestedFileAndAnchorMarkers(t *testing.T) {
	dir := t.TempDir()
	writeIncludeTestFile(t, dir, "prompts/system.md", "system prompt from file\n")
	writeIncludeTestFile(t, dir, "env/outer.yaml", `INNER: $include.env/inner.yaml
PROMPT: $file.prompts/system.md
ANCHORED: $anchors.root_anchor
`)
	writeIncludeTestFile(t, dir, "env/inner.yaml", "VALUE: nested-value\n")
	raw := []byte(`anchors:
  root_anchor: anchored-at-root
env: $include.env/outer.yaml
`)
	cfg, err := loadOpenChatConfig(raw, filepath.Join(dir, "open-chat.yaml"))
	if err != nil {
		t.Fatalf("loadOpenChatConfig rejected nested include with markers: %v", err)
	}
	if cfg.Env["PROMPT"] != "system prompt from file\n" {
		t.Fatalf("$file. inside include did not resolve relative to config root: %#v", cfg.Env["PROMPT"])
	}
	if cfg.Env["ANCHORED"] != "anchored-at-root" {
		t.Fatalf("$anchors. inside include did not resolve: %#v", cfg.Env["ANCHORED"])
	}
	nested, ok := cfg.Env["INNER"].(map[string]interface{})
	if !ok || nested["VALUE"] != "nested-value" {
		t.Fatalf("nested include not expanded: %#v", cfg.Env["INNER"])
	}
}

// TestLoadOpenChatConfigIncludeResolvesTvaultSecretsFragment checks that a
// secrets mapping included from a fragment reaches the strict config schema and
// keeps its "$tvault" markers intact for the normal secret-resolution phase.
func TestLoadOpenChatConfigIncludeResolvesTvaultSecretsFragment(t *testing.T) {
	dir := t.TempDir()
	writeIncludeTestFile(t, dir, "secrets/blocks.yaml", `abcd1234:
  ref: abcd1234
  scope: config
  label: env.API_KEY
  location: env:API_KEY
  algorithm: tvault-argon2id-aes256gcm-aad-v1
  data: AAAA
`)
	raw := []byte(`secrets: $include.secrets/blocks.yaml
env:
  API_KEY:
    $tvault: abcd1234
`)
	cfg, err := loadOpenChatConfig(raw, filepath.Join(dir, "open-chat.yaml"))
	if err != nil {
		t.Fatalf("loadOpenChatConfig rejected included secrets block: %v", err)
	}
	block, ok := cfg.Secrets["abcd1234"]
	if !ok || block.Ref != "abcd1234" {
		t.Fatalf("included secret block missing from decoded config: %#v", cfg.Secrets)
	}
	ref, ok := cfg.Env["API_KEY"].(map[string]interface{})["$tvault"]
	if !ok || ref != "abcd1234" {
		t.Fatalf("$tvault marker was not preserved for later resolution: %#v", cfg.Env["API_KEY"])
	}
}

// TestLoadOpenChatConfigIncludesEncryptedFileViaHook proves "$file." links
// nested in an include fragment are still handed to registered config-file
// resolvers with the root baseDir.
func TestLoadOpenChatConfigIncludesEncryptedFileViaHook(t *testing.T) {
	dir := t.TempDir()
	writeIncludeTestFile(t, dir, "secrets/secret.txt", "ciphertext")
	writeIncludeTestFile(t, dir, "env/env.yaml", "SECRET_VALUE: \"$file.secrets/secret.txt\"\n")
	resolver := &fakeConfigFileResolver{name: "test-include-encrypted-file-resolver"}
	if err := integrationboot.RegisterConfigFileResolver(resolver); err != nil {
		t.Fatalf("register resolver: %v", err)
	}
	raw := []byte("env: $include.env/env.yaml\n")
	cfg, err := loadOpenChatConfigWithBootPassword(raw, filepath.Join(dir, "open-chat.yaml"), func() (string, error) {
		return "boot-pw", nil
	})
	if err != nil {
		t.Fatalf("loadOpenChatConfigWithBootPassword rejected include with encrypted file: %v", err)
	}
	if cfg.Env["SECRET_VALUE"] != "decrypted-secret" {
		t.Fatalf("encrypted $file. inside include did not resolve: %#v", cfg.Env["SECRET_VALUE"])
	}
}

// TestLoadOpenChatConfigJSONIncludeBypassesFastPath guards that a minified JSON
// config carrying "$include." goes through reference/file resolution instead of
// returning the raw marker from the JSON fast path.
func TestLoadOpenChatConfigJSONIncludeBypassesFastPath(t *testing.T) {
	dir := t.TempDir()
	writeIncludeTestFile(t, dir, "env/env.json", `{"NODE_VERSION":"20","FROM":"json-include"}`)
	raw := []byte(`{"env":"$include.env/env.json"}`)
	cfg, err := loadOpenChatConfig(raw, filepath.Join(dir, "open-chat.json"))
	if err != nil {
		t.Fatalf("loadOpenChatConfig rejected JSON include: %v", err)
	}
	if cfg.Env["NODE_VERSION"] != "20" || cfg.Env["FROM"] != "json-include" {
		t.Fatalf("JSON include did not resolve: %#v", cfg.Env)
	}
}

// TestLoadOpenChatConfigIncludeErrors makes sure broken/unsafe/cyclic includes
// fail closed with the offending path named.
func TestLoadOpenChatConfigIncludeErrors(t *testing.T) {
	dir := t.TempDir()
	writeIncludeTestFile(t, dir, "env/keep.yaml", "x: 1\n")
	writeIncludeTestFile(t, dir, "bad.yaml", "foo: [unterminated\n")
	writeIncludeTestFile(t, dir, "binary.yaml", "text\x00binary")
	writeIncludeTestFile(t, dir, "self.yaml", "value: $include.self.yaml\n")
	writeIncludeTestFile(t, dir, "a.yaml", "next: $include.b.yaml\n")
	writeIncludeTestFile(t, dir, "b.yaml", "next: $include.sub/../a.yaml\n")
	writeIncludeTestFile(t, dir, "sub/keep.yaml", "x: 1\n")
	writeIncludeTestFile(t, dir, "deep0.yaml", "next: $include.deep1.yaml\n")
	for i := 1; i <= maxOpenChatIncludeDepth+1; i++ {
		writeIncludeTestFile(t, dir, "deep"+itoaIncludeTest(i)+".yaml", "next: $include.deep"+itoaIncludeTest(i+1)+".yaml\n")
	}
	writeIncludeTestFile(t, dir, "deep"+itoaIncludeTest(maxOpenChatIncludeDepth+2)+".yaml", "value: end\n")
	writeIncludeTestFile(t, dir, "cycles/root.yaml", "value: 1\n")

	parent := t.TempDir()
	outside := filepath.Join(parent, "outside.yaml")
	if err := os.WriteFile(outside, []byte("secret: outside\n"), 0o644); err != nil {
		t.Fatalf("write outside file: %v", err)
	}
	link := filepath.Join(dir, "escape-link.yaml")
	if err := os.Symlink(outside, link); err != nil {
		t.Fatalf("symlink: %v", err)
	}

	cases := []struct {
		name    string
		raw     string
		wantErr string
	}{
		{"missing file", "env: $include.nope.yaml\n", "nope.yaml"},
		{"directory", "env: $include.env\n", "is a directory"},
		{"escapes config dir", "env: $include.../outside.yaml\n", "outside the config directory"},
		{"absolute path", "env: $include./etc/hostname\n", "relative to the config directory"},
		{"embedded marker", "env:\n  SCRIPT: \"echo $include.x.yaml\"\n", "entire config value"},
		{"invalid yaml", "env: $include.bad.yaml\n", "not valid YAML or JSON"},
		{"binary file", "env: $include.binary.yaml\n", "not a YAML or JSON text file"},
		{"direct cycle", "env: $include.self.yaml\n", "cyclic $include reference"},
		{"indirect cycle", "env: $include.a.yaml\n", "cyclic $include reference"},
		{"symlink escape", "env: $include.escape-link.yaml\n", "outside the config directory"},
		{"depth limit", "env: $include.deep0.yaml\n", "maximum include depth"},
		{"non-string mapping key", "env: $include.cycles/bad-key.yaml\n", "non-string mapping key"},
	}
	writeIncludeTestFile(t, dir, "cycles/bad-key.yaml", "1: value\n")
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := loadOpenChatConfig([]byte(tc.raw), filepath.Join(dir, "open-chat.yaml"))
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("expected an error mentioning %q, got %v", tc.wantErr, err)
			}
		})
	}
}

func itoaIncludeTest(n int) string {
	if n == 0 {
		return "0"
	}
	digits := ""
	for n > 0 {
		digits = string(rune('0'+n%10)) + digits
		n /= 10
	}
	return digits
}

// TestLoadOpenChatConfigIncludeKeepsStrictSchema proves resolution happens
// before the strict schema decode: an unknown key introduced via include still
// fails like an inline one.
func TestLoadOpenChatConfigIncludeKeepsStrictSchema(t *testing.T) {
	dir := t.TempDir()
	writeIncludeTestFile(t, dir, "bad-top-level.yaml", "1\n")
	raw := []byte("unknown_top_level_key: $include.bad-top-level.yaml\n")
	_, err := loadOpenChatConfig(raw, filepath.Join(dir, "open-chat.yaml"))
	if err == nil || !strings.Contains(err.Error(), "unknown_top_level_key") {
		t.Fatalf("expected strict schema validation to reject include-introduced unknown field, got %v", err)
	}
}
