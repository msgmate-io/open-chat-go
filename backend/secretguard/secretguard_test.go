package secretguard

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// repoRoot walks up from the package directory until it finds the directory
// that holds development/README.md and the backend module.
func repoRoot(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatalf("getwd: %v", err)
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "development", "README.md")); err == nil {
			if _, err := os.Stat(filepath.Join(dir, "backend", "go.mod")); err == nil {
				return dir
			}
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatal("could not locate the repository root")
		}
		dir = parent
	}
}

// TestNoPlaintextCredentialsCommitted is the ci#1862 guard: a credential value
// must not be committed in plaintext to this public repository. Fix a failure
// by rotating the credential at the provider and referencing it as
// env:<NAME> (or $file.<path>) instead of pasting the literal.
func TestNoPlaintextCredentialsCommitted(t *testing.T) {
	root := repoRoot(t)
	findings, err := ScanTree(root)
	if err != nil {
		t.Fatalf("scan %s: %v", root, err)
	}
	if len(findings) == 0 {
		return
	}
	var b strings.Builder
	b.WriteString("plaintext credentials found in the repository (ci#1862):\n")
	for _, f := range findings {
		b.WriteString("  " + f.String())
		if hint := f.Hint(); hint != "" {
			b.WriteString(" — " + hint)
		}
		b.WriteString("\n")
	}
	t.Fatal(b.String())
}

// TestScanTextDetectsCredentialShapes pins the individual rules so a
// regression in one signature is caught even when no file in the tree happens
// to contain that shape.
func TestScanTextDetectsCredentialShapes(t *testing.T) {
	cases := []struct {
		name    string
		content string
		rule    string
	}{
		{
			name:    "github token",
			content: "token: " + "gh" + "p_" + strings.Repeat("A1b2C3d4E5", 4) + "\n",
			rule:    "github-token",
		},
		{
			name:    "fine grained github token",
			content: "token: github" + "_pat_" + strings.Repeat("A1b2C3d4E5", 4) + "\n",
			rule:    "github-fine-grained-pat",
		},
		{
			name:    "gitlab token",
			content: "token: " + "glpat" + "-" + strings.Repeat("a1B2c3D4e5", 4) + "\n",
			rule:    "gitlab-token",
		},
		{
			name:    "slack token",
			content: "token: " + "xo" + "xb-" + strings.Repeat("1234567890", 3) + "\n",
			rule:    "slack-token",
		},
		{
			name:    "aws access key id",
			content: "aws_access_key_id: " + "AK" + "IA" + strings.Repeat("Z7Q2", 4) + "\n",
			rule:    "aws-access-key-id",
		},
		{
			name:    "google api key",
			content: "key: " + "AI" + "za" + strings.Repeat("SyA1b2C3d4E5f6G7h8I9j0", 2) + "\n",
			rule:    "google-api-key",
		},
		{
			name:    "provider api key",
			content: "key: " + "sk-" + strings.Repeat("a1B2c3D4e5", 5) + "\n",
			rule:    "provider-api-key",
		},
		{
			name:    "jwt",
			content: "auth: eyJ" + strings.Repeat("hbGciOiJIUzI1N", 2) + ".eyJ" + strings.Repeat("zdWIiOiIxMjM0", 2) + "." + strings.Repeat("SflKxwRJSMeK", 2) + "\n",
			rule:    "jwt",
		},
		{
			name:    "private key block",
			content: "-----BEGIN " + "OPENSSH PRIVATE KEY" + "-----\nbody\n-----END OPENSSH PRIVATE KEY-----\n",
			rule:    "private-key-block",
		},
		{
			name:    "basic auth credential",
			content: "Authorization: Basic " + strings.Repeat("QWxhZGRpbjpvcGVu", 3) + "\n",
			rule:    "basic-auth-credential",
		},
		{
			name:    "kubeconfig payload",
			content: "    client-key-data: " + strings.Repeat("QUJDREVGR0hJSktMTU5PUA", 4) + "\n",
			rule:    "kubeconfig-payload",
		},
		{
			name:    "literal secret assignment",
			content: "openrouter_api_key: " + strings.Repeat("a1B2c3D4e5", 5) + "\n",
			rule:    "secret-literal-assignment",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			findings := ScanText("test", []byte(tc.content))
			for _, f := range findings {
				if f.Rule == tc.rule {
					if f.Line != 1 {
						t.Fatalf("want line 1, got %d", f.Line)
					}
					if f.Hint() == "" {
						t.Fatalf("rule %s has no remediation hint", tc.rule)
					}
					return
				}
			}
			t.Fatalf("rule %s did not match %q; findings: %v", tc.rule, tc.content, findings)
		})
	}
}

// TestScanTextAllowsSecretReferences makes sure the documented secret
// envelopes and ordinary placeholders are never flagged, so the guard does not
// push people toward leaving the value in place.
func TestScanTextAllowsSecretReferences(t *testing.T) {
	clean := []string{
		"openrouter_api_key: env:OPENROUTER_API_KEY\n",
		"deepinfra_api_key: $file./run/secrets/deepinfra_api_key\n",
		"litellm_api_key: ${LITELLM_API_KEY}\n",
		"password: changeme\n",
		"api_key: your-api-key-here\n",
		"Authorization: Bearer <token>\n",
		"secret: " + strings.Repeat("x", 12) + "\n",
		"# never commit a ghp_ token; rotate it first\n",
		"token_type: bearer\n",
	}
	for _, content := range clean {
		if findings := ScanText("test", []byte(content)); len(findings) != 0 {
			t.Fatalf("expected no findings for %q, got %v", content, findings)
		}
	}
}

// TestScanTreeSkipsSeparateRepositoriesAndBinaries proves the walker ignores
// the private integration checkouts, dependency trees and binary blobs, so the
// guard stays fast and does not police other repositories.
func TestScanTreeSkipsSeparateRepositoriesAndBinaries(t *testing.T) {
	root := t.TempDir()
	write := func(rel string, content []byte) {
		t.Helper()
		path := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatalf("mkdir: %v", err)
		}
		if err := os.WriteFile(path, content, 0o644); err != nil {
			t.Fatalf("write %s: %v", rel, err)
		}
	}
	token := "gh" + "p_" + strings.Repeat("A1b2C3d4E5", 4)
	write("clients/integrations/private/notes.md", []byte("token: "+token+"\n"))
	write("development/ci/check.py", []byte("token: "+token+"\n"))
	write("node_modules/pkg/README.md", []byte("token: "+token+"\n"))
	write("backend/blob.bin", append([]byte(token), 0))
	write("backend/sharecensor/sharecensor_test.go", []byte("token: "+token+"\n"))
	// A real source file that must still be caught.
	write("backend/config.yaml", []byte("openrouter_api_key: "+strings.Repeat("a1B2c3D4e5", 5)+"\n"))

	findings, err := ScanTree(root)
	if err != nil {
		t.Fatalf("scan: %v", err)
	}
	if len(findings) != 1 {
		t.Fatalf("want exactly 1 finding, got %v", findings)
	}
	if findings[0].Path != "backend/config.yaml" || findings[0].Line != 1 {
		t.Fatalf("want backend/config.yaml:1, got %s", findings[0].String())
	}
	if findings[0].Rule != "secret-literal-assignment" {
		t.Fatalf("want secret-literal-assignment, got %s", findings[0].Rule)
	}
}

// TestAllowlistEntriesAreJustified keeps the exemption list honest: every
// entry must exist in the tree and carry a non-empty reason.
func TestAllowlistEntriesAreJustified(t *testing.T) {
	root := repoRoot(t)
	for path, reason := range Allowlist() {
		if strings.TrimSpace(reason) == "" {
			t.Fatalf("allowlist entry %s has no reason", path)
		}
		if _, err := os.Stat(filepath.Join(root, filepath.FromSlash(path))); err != nil {
			t.Fatalf("allowlist entry %s is not in the tree: %v", path, err)
		}
	}
}
