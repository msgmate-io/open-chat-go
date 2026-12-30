// Package secretguard is the repository-level guard for ci#1862: this tree is
// public, so a credential must never be committed to it in plaintext.
//
// Background: the deployment configuration that lives in the server-config
// repository had credential values committed in plaintext (server-config PR
// #20 and the earlier `$file.` envelopes). Those values are rotated at the
// provider and re-sealed as `env:<NAME>` / `$file.<path>` references instead of
// literals. The server-config repository now carries its own pre-merge check
// for that file; this package is the matching guard for the code, docs and
// compose files of this repository, so plaintext credentials cannot land here
// either.
//
// The rules are deliberately high-signal: only credential formats with a
// distinctive literal prefix, or a line that assigns a long opaque literal to a
// secret-named key, are reported. Placeholders such as `env:OPENAI_API_KEY`,
// `$file./run/secrets/...`, `${VAR}` or `changeme` never match, so ordinary
// documentation and test fixtures keep working.
package secretguard

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// Rule is one plaintext-credential signature.
//
// Name is reported in findings; Hint explains how to replace the literal.
type Rule struct {
	Name    string
	Pattern *regexp.Regexp
	Hint    string
}

// Rules is the set of credential shapes that must never be committed.
var Rules = []Rule{
	{
		Name:    "private-key-block",
		Pattern: regexp.MustCompile(`-----BEGIN [A-Z ]*PRIVATE KEY-----`),
		Hint:    "store the key outside the repository and reference it as $file.<path>",
	},
	{
		Name:    "github-token",
		Pattern: regexp.MustCompile(`\bgh[pousr]_[A-Za-z0-9]{20,}`),
		Hint:    "reference the token as env:<NAME> and read it from the deployment secret store",
	},
	{
		Name:    "github-fine-grained-pat",
		Pattern: regexp.MustCompile(`\bgithub_pat_[A-Za-z0-9_]{20,}`),
		Hint:    "reference the token as env:<NAME> and read it from the deployment secret store",
	},
	{
		Name:    "gitlab-token",
		Pattern: regexp.MustCompile(`\bglpat-[A-Za-z0-9_\-]{20,}`),
		Hint:    "reference the token as env:<NAME> and read it from the deployment secret store",
	},
	{
		Name:    "slack-token",
		Pattern: regexp.MustCompile(`\bxox[baprs]-[A-Za-z0-9\-]{10,}`),
		Hint:    "reference the token as env:<NAME> and read it from the deployment secret store",
	},
	{
		Name:    "aws-access-key-id",
		Pattern: regexp.MustCompile(`\bAKIA[0-9A-Z]{16}\b`),
		Hint:    "reference the credential as env:<NAME> and read it from the deployment secret store",
	},
	{
		Name:    "google-api-key",
		Pattern: regexp.MustCompile(`\bAIza[0-9A-Za-z_\-]{30,}`),
		Hint:    "reference the key as env:<NAME> and read it from the deployment secret store",
	},
	{
		Name:    "provider-api-key",
		Pattern: regexp.MustCompile(`\bsk-[A-Za-z0-9_\-]{32,}`),
		Hint:    "reference the key as env:<NAME> and read it from the deployment secret store",
	},
	{
		Name:    "jwt",
		Pattern: regexp.MustCompile(`\beyJ[A-Za-z0-9_\-]{10,}\.[A-Za-z0-9_\-]{10,}\.[A-Za-z0-9_\-]{10,}`),
		Hint:    "reference the token as env:<NAME> and read it from the deployment secret store",
	},
	{
		Name:    "basic-auth-credential",
		Pattern: regexp.MustCompile(`(?i)\bbasic\s+[A-Za-z0-9+/]{24,}={0,2}`),
		Hint:    "read the credential from the secret store at runtime",
	},
	{
		Name:    "kubeconfig-payload",
		Pattern: regexp.MustCompile(`(?im)^[ \t]*(?:client-key-data|client-certificate-data|certificate-authority-data)[ \t]*:[ \t]*[A-Za-z0-9+/=]{40,}[ \t]*$`),
		Hint:    "reference the kubeconfig as $file.<path> instead of embedding the payload",
	},
	{
		Name:    "secret-literal-assignment",
		Pattern: regexp.MustCompile(`(?im)^[ \t]*[A-Za-z0-9_.\-]{0,40}(?:api[_-]?key|secret|password|passwd|token)[A-Za-z0-9_.\-]{0,20}[ \t]*[:=][ \t]*["']?[A-Za-z0-9/+\-_]{32,}["']?[ \t]*$`),
		Hint:    "replace the value with env:<NAME> or $file.<path>",
	},
}

// Finding is one plaintext credential located in the tree.
type Finding struct {
	Rule string
	Path string // repository-relative, slash-separated
	Line int    // 1-based
}

// String renders a finding the way it should appear in a test failure.
func (f Finding) String() string {
	return fmt.Sprintf("%s:%d: %s", f.Path, f.Line, f.Rule)
}

// Hint returns the remediation advice for the finding's rule.
func (f Finding) Hint() string {
	for _, r := range Rules {
		if r.Name == f.Rule {
			return r.Hint
		}
	}
	return ""
}

// skipDirs are never walked: VCS metadata, dependency and build output, and the
// private checkouts that are separate repositories (clients/integrations/*,
// development/ci, .integrations, .ticket).
var skipDirs = map[string]bool{
	".git": true, "node_modules": true, "vendor": true, "dist": true,
	"build": true, ".next": true, ".venv": true, "__pycache__": true,
	".ticket": true, ".integrations": true,
}

// skipTopLevel are directories at the repository root that hold separate
// repositories or generated artifacts rather than this repository's sources.
var skipTopLevel = map[string]bool{
	"clients":         true, // integration modules, each its own git repository
	"development":     true, // private CI checkout (development/ci) and local scratch
	"frontend_assets": true,
	"nix":             false,
}

// allowlist records files that intentionally contain credential-shaped strings
// as redaction fixtures for the censor that protects shared chat output. Any
// new entry needs a reason: the list is a promise that the value is fake.
var allowlist = map[string]string{
	"backend/sharecensor/sharecensor_test.go": "fake tokens used to assert the chat redactor replaces them",
}

// Allowlist returns the allowed paths mapped to their justification.
func Allowlist() map[string]string {
	out := make(map[string]string, len(allowlist))
	for k, v := range allowlist {
		out[k] = v
	}
	return out
}

// maxScanBytes caps a single file; anything larger is not a source file we can
// usefully pattern-match and would only slow the guard down.
const maxScanBytes = 2 << 20

// ScanText reports credential findings in one file's content.
func ScanText(relPath string, content []byte) []Finding {
	var findings []Finding
	for _, rule := range Rules {
		for _, loc := range rule.Pattern.FindAllIndex(content, -1) {
			findings = append(findings, Finding{
				Rule: rule.Name,
				Path: relPath,
				Line: lineNumber(content, loc[0]),
			})
		}
	}
	return findings
}

// lineNumber counts the newlines before offset, returning a 1-based line.
func lineNumber(content []byte, offset int) int {
	if offset > len(content) {
		offset = len(content)
	}
	return 1 + strings.Count(string(content[:offset]), "\n")
}

// ScanTree walks root and reports every credential finding outside the
// allowlist. The returned paths are repository-relative and slash-separated so
// they read the same on every platform.
func ScanTree(root string) ([]Finding, error) {
	var findings []Finding
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		rel, relErr := filepath.Rel(root, path)
		if relErr != nil {
			return nil
		}
		rel = filepath.ToSlash(rel)
		if rel == "." {
			return nil
		}
		if d.IsDir() {
			if skipDirs[d.Name()] || (!strings.Contains(rel, "/") && skipTopLevel[rel]) {
				return fs.SkipDir
			}
			return nil
		}
		// Ignored build output and local-only kubeconfig files are not
		// committed repository content; scanning them only flags the machine
		// the test happens to run on.
		if strings.HasPrefix(rel, "backend/server/frontend/") || strings.HasPrefix(rel, "frontend/dist/") {
			return nil
		}
		if !strings.Contains(rel, "/") && strings.HasPrefix(rel, "kubeconfig") && strings.HasSuffix(rel, ".yaml") {
			return nil
		}
		if !strings.Contains(rel, "/") && (rel == "AGENTS.md" || rel == "CLAUDE.md" || rel == "DEVELOPMENT.md") {
			return nil
		}
		if !d.Type().IsRegular() || allowlisted(rel) {
			return nil
		}
		info, infoErr := d.Info()
		if infoErr != nil || info.Size() > maxScanBytes {
			return nil
		}
		content, readErr := os.ReadFile(path)
		if readErr != nil {
			return nil
		}
		// Binary content is not a hand-written source file.
		if isBinary(content) {
			return nil
		}
		findings = append(findings, ScanText(rel, content)...)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return findings, nil
}

// allowlisted reports whether a repo-relative path is exempt.
func allowlisted(rel string) bool {
	if _, ok := allowlist[rel]; ok {
		return true
	}
	_, ok := allowlist[filepath.Base(rel)]
	return ok
}

// isBinary sniffs the first block for a NUL byte, the same cheap check git
// uses to decide a file is binary.
func isBinary(content []byte) bool {
	n := len(content)
	if n > 512 {
		n = 512
	}
	for _, b := range content[:n] {
		if b == 0 {
			return true
		}
	}
	return false
}
