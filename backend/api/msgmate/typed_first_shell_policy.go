package msgmate

import "strings"

// TypedFirstShellPolicyMarker is the stable first line of the typed-first /
// minimal-shell / no-secret guidance block (ci#1953). It makes the block
// detectable so a prompt that already carries it is never given a second copy.
const TypedFirstShellPolicyMarker = "Typed-first tool policy:"

// TypedFirstShellPolicyGuidance returns the core agent guidance for typed-first
// tool use, minimal shell and the no-secret policy. It is appended to every
// agent system prompt by the core so the policy holds even for a bot config
// whose own system_prompt does not restate it (ci#1953).
func TypedFirstShellPolicyGuidance() string {
	return strings.Join([]string{
		TypedFirstShellPolicyMarker,
		"- Typed tools first: prefer the typed file, git, provider, build, test and lint tools (coder_read/coder_list/coder_glob/coder_grep/coder_patch, coder_build/coder_test/coder_lint, git_*, coder_webfetch) for every change and inspection.",
		"- coder_bash is the last resort, not a scripting console: use it only for a single residual command that no typed tool covers, never for reading, listing, searching or editing files and never for authentication, pushing or provider mutations.",
		"- No-secret policy: never print, echo, log or paste secrets, API keys, tokens, kubeconfigs or credentials, and never read credential files or probe the environment (env, printenv, credential helpers) to discover them. Reference environment variable names only and let the typed tools resolve stored credentials server-side.",
		"- If you need a credential, ask a human instead of looking for it.",
	}, "\n")
}

// AppendTypedFirstShellPolicy returns systemPrompt with the typed-first
// guidance appended exactly once. It is idempotent: a prompt that already names
// the marker is returned unchanged (apart from surrounding whitespace), so the
// block is never duplicated across retries or re-composed turns.
func AppendTypedFirstShellPolicy(systemPrompt string) string {
	block := TypedFirstShellPolicyGuidance()
	trimmed := strings.TrimSpace(systemPrompt)
	if trimmed == "" {
		return block
	}
	if strings.Contains(trimmed, TypedFirstShellPolicyMarker) {
		return systemPrompt
	}
	return trimmed + "\n\n" + block
}
