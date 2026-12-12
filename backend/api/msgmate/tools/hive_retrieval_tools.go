package tools

import (
	"backend/hivemap"
	"fmt"
	"strings"
)

// Hive-mind retrieval tools (ci#1361). They answer orientation questions from a
// cached repo index instead of a whole-file read, so a coder turn spends bytes on
// the lines it must edit rather than on rediscovering structure. Every response
// is byte-capped and carries a stable hash; a byte-identical repeat in the same
// process is answered with the digest only.
//
// The tools are registered under the free-name rule (an integration shipping its
// own `hive_*` tool keeps ownership). The workspace root comes from the trusted
// tool-init (`workspace` / `workspace_root` / `_runtime.workspace_root`) the core
// injects for a coder chat, or from an explicit `workspace` argument.

// maxHiveLimit is the largest byte cap a caller may request.
const maxHiveLimit = 16384

// HiveWorkspaceRootProvider resolves the workspace root of a chat when the tool
// init carries none. The core sets it in ToolConstructors.go init().
var HiveWorkspaceRootProvider func(chatUUID string) string

type HiveRepoMapInput struct {
	Workspace string `json:"workspace,omitempty"`
	Query     string `json:"query,omitempty"`
	Limit     int    `json:"limit,omitempty"`
}

type HiveSymbolLookupInput struct {
	Name      string `json:"name"`
	Workspace string `json:"workspace,omitempty"`
	Limit     int    `json:"limit,omitempty"`
}

type HiveFileDigestInput struct {
	Path      string `json:"path"`
	Workspace string `json:"workspace,omitempty"`
	Limit     int    `json:"limit,omitempty"`
}

var HiveRepoMapToolDef = ToolDefinition{
	Name: "hive_repo_map",
	Description: "Cached repo map of the coding workspace: directories with file counts, the largest files, per-file line/byte counts and (with `query`) the matching paths. " +
		"PREFER THIS over coder_read/coder_list for orientation - it is served from a cached index built once per (workspace, commit) and costs a few hundred bytes instead of thousands. " +
		"Use coder_read only for a file body you must actually edit.",
	InputType:      HiveRepoMapInput{},
	RequiresInit:   true,
	RequiredParams: []string{},
	Parameters: map[string]interface{}{
		"workspace": map[string]interface{}{"type": "string", "description": "Absolute workspace root; defaults to the workspace of this chat."},
		"query":     map[string]interface{}{"type": "string", "description": "Optional case-insensitive path substring to list matching files."},
		"limit":     map[string]interface{}{"type": "integer", "description": "Byte cap for the response (default 4096, max 16384)."},
	},
	RunFunction: func(input interface{}, init map[string]interface{}) (string, error) {
		in, _ := input.(HiveRepoMapInput)
		root, err := hiveResolveRoot(in.Workspace, init)
		if err != nil {
			return "", err
		}
		idx, err := hivemap.Load(root)
		if err != nil {
			return "", err
		}
		query := strings.TrimSpace(in.Query)
		payload := hivemap.RenderRepoMap(idx, query, hiveLimit(in.Limit))
		return hivemap.DigestLenient("repo_map:"+root+":"+strings.ToLower(query), payload), nil
	},
}

var HiveSymbolLookupToolDef = ToolDefinition{
	Name: "hive_symbol_lookup",
	Description: "Find where a function/type/method is declared in the coding workspace using the cached index (substring, case-insensitive; methods also match by short name). " +
		"Returns `kind path:line` hits - use it instead of grepping or reading files to locate a symbol, then hive_file_digest for that file.",
	InputType:      HiveSymbolLookupInput{},
	RequiresInit:   true,
	RequiredParams: []string{"name"},
	Parameters: map[string]interface{}{
		"name":      map[string]interface{}{"type": "string", "description": "Symbol name or substring (e.g. `RunTool`, `Handler`)."},
		"workspace": map[string]interface{}{"type": "string", "description": "Absolute workspace root; defaults to the workspace of this chat."},
		"limit":     map[string]interface{}{"type": "integer", "description": "Byte cap for the response (default 4096, max 16384)."},
	},
	RunFunction: func(input interface{}, init map[string]interface{}) (string, error) {
		in, _ := input.(HiveSymbolLookupInput)
		root, err := hiveResolveRoot(in.Workspace, init)
		if err != nil {
			return "", err
		}
		idx, err := hivemap.Load(root)
		if err != nil {
			return "", err
		}
		name := strings.TrimSpace(in.Name)
		payload := hivemap.RenderSymbolLookup(idx, name, hiveLimit(in.Limit))
		return hivemap.DigestLenient("symbol_lookup:"+root+":"+strings.ToLower(name), payload), nil
	},
}

var HiveFileDigestToolDef = ToolDefinition{
	Name: "hive_file_digest",
	Description: "Bounded summary of one workspace file: content hash, line/byte counts, declared types and functions, and whether the content changed since the previous digest. " +
		"PREFER THIS over coder_read for orientation - the hash tells you whether an earlier read is still valid. Read the file only for the lines you must edit (coder_read with offset/limit).",
	InputType:      HiveFileDigestInput{},
	RequiresInit:   true,
	RequiredParams: []string{"path"},
	Parameters: map[string]interface{}{
		"path":      map[string]interface{}{"type": "string", "description": "Workspace-relative file path."},
		"workspace": map[string]interface{}{"type": "string", "description": "Absolute workspace root; defaults to the workspace of this chat."},
		"limit":     map[string]interface{}{"type": "integer", "description": "Byte cap for the response (default 4096, max 16384)."},
	},
	RunFunction: func(input interface{}, init map[string]interface{}) (string, error) {
		in, _ := input.(HiveFileDigestInput)
		root, err := hiveResolveRoot(in.Workspace, init)
		if err != nil {
			return "", err
		}
		idx, err := hivemap.Load(root)
		if err != nil {
			return "", err
		}
		path := strings.TrimSpace(in.Path)
		payload := hivemap.RenderFileDigest(root, idx, path, hiveLimit(in.Limit))
		return hivemap.DigestLenient("file_digest:"+root+":"+path, payload), nil
	},
}

// hiveLimit clamps a requested byte cap.
func hiveLimit(limit int) int {
	if limit <= 0 {
		return hivemap.DefaultByteCap
	}
	if limit > maxHiveLimit {
		return maxHiveLimit
	}
	return limit
}

// hiveResolveRoot resolves the workspace root for a call: explicit argument
// first, then the trusted tool-init, then the core's per-chat provider.
func hiveResolveRoot(explicit string, init map[string]interface{}) (string, error) {
	if root := strings.TrimSpace(explicit); root != "" {
		return root, nil
	}
	if init != nil {
		for _, key := range []string{"workspace", "workspace_root"} {
			if root, ok := init[key].(string); ok && strings.TrimSpace(root) != "" {
				return strings.TrimSpace(root), nil
			}
		}
		if runtime, ok := init["_runtime"].(map[string]interface{}); ok {
			for _, key := range []string{"workspace", "workspace_root"} {
				if root, ok := runtime[key].(string); ok && strings.TrimSpace(root) != "" {
					return strings.TrimSpace(root), nil
				}
			}
		}
	}
	if HiveWorkspaceRootProvider != nil {
		if root := strings.TrimSpace(HiveWorkspaceRootProvider(chatUUIDFromInit(init))); root != "" {
			return root, nil
		}
	}
	return "", fmt.Errorf("no workspace root available: pass `workspace` (the absolute sandbox workspace path)")
}
