package codercontext

import (
	"fmt"
	"path"
	"strconv"
	"strings"
)

// Forgiving typed-tool argument helpers (ci#1948).
//
// Coding agents routinely pass human-shaped values to typed tools: a short
// workspace repo name instead of owner/name, a browser URL or "#123" instead of
// a workflow run id, a workspace-prefixed or absolute path instead of a
// repo-relative one, or an empty branch where the current workspace branch was
// meant. Rejecting those shapes pushes agents back into retry and shell loops,
// so every helper below accepts the common shapes and returns the canonical
// value. Callers keep their existing validation for genuinely invalid input.

// ForgivingRepoArg canonicalises a `repo`/`repository` tool argument.
//
// Accepted shapes:
//
//	"owner/name"                                  -> "owner/name"
//	"https://host/owner/name(.git)(/)"            -> "owner/name"
//	"git@host:owner/name.git"                     -> "owner/name"
//	"name" (resolved through aliases, else error) -> alias target, or "name"
//
// aliases maps lower-cased short names (configured repo names, workspace
// directory names) to their owner/name identity. Lookup is case-insensitive.
func ForgivingRepoArg(raw string, aliases map[string]string) (string, error) {
	value := strings.TrimSpace(raw)
	value = strings.Trim(value, "\"'`")
	value = strings.TrimSpace(value)
	if value == "" {
		return "", fmt.Errorf("repo is required")
	}

	// Strip scheme/host and scp-style prefixes.
	if i := strings.Index(value, "://"); i >= 0 {
		value = value[i+3:]
		if j := strings.Index(value, "/"); j >= 0 {
			value = value[j+1:]
		} else {
			return "", fmt.Errorf("repo %q must be owner/name", raw)
		}
	} else if strings.HasPrefix(value, "git@") {
		if j := strings.Index(value, ":"); j >= 0 {
			value = value[j+1:]
		}
	}
	value = strings.TrimPrefix(value, "repos/")
	value = strings.TrimSuffix(value, "/")
	value = strings.TrimSuffix(value, ".git")
	value = strings.Trim(value, "/")
	if value == "" {
		return "", fmt.Errorf("repo %q must be owner/name", raw)
	}

	parts := strings.Split(value, "/")
	if len(parts) > 2 {
		// Keep the trailing owner/name pair, dropping group prefixes.
		parts = parts[len(parts)-2:]
		value = strings.Join(parts, "/")
	}
	if len(parts) == 2 {
		if parts[0] == "" || parts[1] == "" {
			return "", fmt.Errorf("repo %q must be owner/name", raw)
		}
		return parts[0] + "/" + parts[1], nil
	}

	// Bare short name: resolve through the alias table when possible.
	key := strings.ToLower(parts[0])
	if aliases != nil {
		if target, ok := aliases[key]; ok && strings.TrimSpace(target) != "" {
			return strings.TrimSpace(target), nil
		}
	}
	return "", fmt.Errorf("repo %q must be owner/name (got %q); pass owner/name or a configured repository name", raw, raw)
}

// ForgivingRunIDArg canonicalises a workflow `run_id` tool argument.
//
// Accepted shapes: "12345", "#12345", "run 12345", and any URL containing
// "/actions/runs/12345" (optionally with a trailing /attempts/N segment).
func ForgivingRunIDArg(raw string) (int64, error) {
	value := strings.TrimSpace(raw)
	value = strings.Trim(value, "\"'`")
	value = strings.TrimSpace(value)
	if value == "" {
		return 0, fmt.Errorf("run_id is required")
	}

	if idx := strings.Index(value, "/actions/runs/"); idx >= 0 {
		value = value[idx+len("/actions/runs/"):]
	} else if idx := strings.Index(value, "/runs/"); idx >= 0 {
		value = value[idx+len("/runs/"):]
	}
	if i := strings.IndexAny(value, "/?"); i >= 0 {
		value = value[:i]
	}
	value = strings.TrimSpace(value)
	lower := strings.ToLower(value)
	for _, prefix := range []string{"run_id", "run-id", "run id", "runid", "run"} {
		if strings.HasPrefix(lower, prefix) {
			value = value[len(prefix):]
			break
		}
	}
	value = strings.TrimSpace(strings.Trim(value, "#: _"))
	if i := strings.IndexFunc(value, func(r rune) bool { return r < '0' || r > '9' }); i == 0 {
		return 0, fmt.Errorf("run_id must be a positive workflow run id (got %q)", raw)
	}
	id, err := strconv.ParseInt(value, 10, 64)
	if err != nil || id <= 0 {
		return 0, fmt.Errorf("run_id must be a positive workflow run id (got %q)", raw)
	}
	return id, nil
}

// ForgivingWorkspacePathArg canonicalises a workspace-relative tool path.
//
// Accepted shapes: "backend/x", "./backend/x", "/abs/workspace/root/backend/x",
// "open-chat-go/backend/x" (the workspace directory name repeated in front) and
// backslash separators. The result is always a clean, slash-separated,
// workspace-relative path; a value that escapes the root is rejected.
func ForgivingWorkspacePathArg(raw, workspaceRoot string) (string, error) {
	value := strings.TrimSpace(raw)
	value = strings.Trim(value, "\"'`")
	value = strings.TrimSpace(value)
	if value == "" {
		return "", fmt.Errorf("path is required")
	}
	value = strings.ReplaceAll(value, "\\", "/")

	root := strings.Trim(strings.ReplaceAll(strings.TrimSpace(workspaceRoot), "\\", "/"), "/")
	if root != "" {
		absoluteRoot := "/" + root
		trimmed := strings.TrimSuffix(value, "/")
		switch {
		case value == root || trimmed == root || value == absoluteRoot || trimmed == absoluteRoot:
			return ".", nil
		case strings.HasPrefix(value, root+"/"):
			value = strings.TrimPrefix(value, root+"/")
		case strings.HasPrefix(value, absoluteRoot+"/"):
			value = strings.TrimPrefix(value, absoluteRoot+"/")
		default:
			if base := path.Base(root); base != "" && base != "." && base != "/" {
				// A foreign sandbox prefix that still ends in the workspace directory
				// (eg /workspace/<other-sandbox>/<repo>/backend/x): keep the tail after
				// the last occurrence of the workspace directory name.
				if i := strings.LastIndex(value, "/"+base+"/"); i >= 0 {
					value = value[i+len(base)+2:]
				}
			}
		}
	}
	value = strings.TrimPrefix(value, "./")
	value = strings.TrimPrefix(value, "/")
	if value == "" {
		return ".", nil
	}

	cleaned := path.Clean(value)
	if cleaned == ".." || strings.HasPrefix(cleaned, "../") {
		return "", fmt.Errorf("path %q is outside the workspace root", raw)
	}
	return cleaned, nil
}

// ForgivingBranchArg canonicalises a `branch` tool argument, defaulting to the
// workspace's current branch when the caller left it empty or passed a
// placeholder such as "current", "HEAD" or "self".
func ForgivingBranchArg(raw, current string) (string, error) {
	value := strings.TrimSpace(raw)
	value = strings.Trim(value, "\"'`")
	value = strings.TrimSpace(value)
	switch strings.ToLower(value) {
	case "", "current", "head", "self", "auto", "none", "<current>", "$branch":
		value = strings.TrimSpace(current)
		if value == "" {
			return "", fmt.Errorf("branch is required")
		}
	}
	value = strings.TrimPrefix(value, "refs/heads/")
	value = strings.TrimPrefix(value, "origin/")
	value = strings.TrimSpace(value)
	if value == "" {
		return "", fmt.Errorf("branch is required")
	}
	return value, nil
}
