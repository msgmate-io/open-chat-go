package agentdefaults

import (
	"fmt"
	"strings"

	"backend/logging"
)

// Task-repo reconciliation (ci#687, surfaced by the native-coder self-check
// suite ci#622).
//
// A coder interaction names the repository the agent must work in via the
// dispatch `repo:<owner/name>` tag. A bot - notably a role bot such as the
// development lead - additionally carries a *stored* workspace selection in its
// default_shared_config `tool_init.coder_select_workspace.git_repo`. That pin is
// written long before any single dispatch and therefore names the bot's own
// default repo.
//
// When both exist and disagree, the stored pin used to win, so the sandbox was
// provisioned with the wrong checkout (the self-check observed an agent working
// on - or honestly giving up on - a pre-selected monorepo instead of the task
// repo). A stored pin may only fill in a workspace when the dispatch names no
// task repo; when the dispatch names one, the task repo wins.
//
// The reconciliation is deliberately narrow:
//   - no dispatch task repo -> nothing to do;
//   - no stored pin -> nothing to do (the integration seeds the task repo);
//   - an *explicit* caller pin (request tool_init/config_overrides) is never
//     overridden - the caller is authoritative;
//   - everything is copied, the input config is never mutated.
const (
	// ToolInitConfigKey is the shared-config key holding the per-tool init
	// handshake payloads.
	ToolInitConfigKey = "tool_init"
	// WorkspaceSelectorTool is the coder tool whose init payload carries the
	// workspace (and therefore the repository) an interaction runs in.
	WorkspaceSelectorTool = "coder_select_workspace"
	// WorkspaceRepoConfigKey is the init payload key naming the git remote of
	// the workspace.
	WorkspaceRepoConfigKey = "git_repo"
	// TaskRepoTagPrefix marks a dispatch tag that names the task repository.
	TaskRepoTagPrefix = "repo:"
	// AutoSandboxConfigKey is the selector init key asking the sandbox backend
	// for a fresh per-chat workspace instead of reattaching an existing one.
	AutoSandboxConfigKey = "auto_sandbox"
)

// WorkspaceIdentityConfigKeys are the `coder_select_workspace` init payload keys
// that name an *already provisioned* sandbox workspace instead of a repository
// to clone. A stored role-bot pin may carry both a stale git_repo and a stale
// workspace identity; rewriting only git_repo would leave the identity in place
// and the selector would keep handing the agent the pre-selected monorepo
// checkout (ci#1048, the remaining half of ci#687).
var WorkspaceIdentityConfigKeys = []string{
	"workspace",
	"workspace_uuid",
	"workspace_id",
	"sandbox_workspace_uuid",
	"sandbox_uuid",
}

// Tracker-vs-code resolution (ci#1234).
//
// A dispatch may tag the *tracker* repository instead of the code repository -
// `repo:open-chat-go-ci` (the private CI tracker) or `repo:open-chat-go-dev` -
// because that is where the work item lives. The tracker has no code to edit, so
// using the tag verbatim as the workspace checkout spec provisions a tracker
// checkout: the agent then cannot reach the code refs it was asked to change
// (the observed failure was a sandbox whose origin was the tracker/fixture
// remote, so every open-chat-go ref lookup failed). The tag must therefore be
// resolved to the code repository, and the decision must be visible in the log.
const (
	// CodeRepoSlug is the canonical `owner/name` of the repository a coder
	// dispatch must check out when the tag named a tracker.
	CodeRepoSlug = "open-chat/open-chat-go"
	// codeRepoName is the repository *name* half of CodeRepoSlug, so a tracker
	// tag keeps its own owner (`open-chat/open-chat-go-ci` ->
	// `open-chat/open-chat-go`).
	codeRepoName = "open-chat-go"
)

// trackerRepoReasons maps a repository *name* that carries only a tracker (no
// code to edit) onto the reason it must not become the checkout.
var trackerRepoReasons = map[string]string{
	"open-chat-go-ci":  "the CI tracker repository carries no code to edit",
	"open-chat-go-dev": "the dev-side tracker repository carries no code to edit",
}

// TaskRepoFromTags returns the canonical `owner/name` slug of the repository a
// dispatch must check out, or "" when the dispatch does not name a repo.
func TaskRepoFromTags(tags []string) string {
	slug, _ := ResolveTaskRepoFromTags(tags)
	return slug
}

// ResolveTaskRepoFromTags returns the code repository an interaction must check
// out plus the reason it was chosen, and logs the decision (ci#1234) so a
// misprovisioned sandbox can be attributed to the tag that caused it.
func ResolveTaskRepoFromTags(tags []string) (string, string) {
	var trackerSlug, trackerReason, trackerTag string
	for _, tag := range tags {
		trimmed := strings.TrimSpace(tag)
		if !strings.HasPrefix(strings.ToLower(trimmed), TaskRepoTagPrefix) {
			continue
		}
		raw := strings.TrimSpace(trimmed[len(TaskRepoTagPrefix):])
		if raw == "" {
			continue
		}
		if slug := RepoSlug(raw); slug != "" {
			owner, name, _ := strings.Cut(slug, "/")
			reason, tracker := trackerRepoReasons[name]
			if !tracker {
				// An explicit code repo tag is authoritative: return it at once,
				// even when an earlier tag named a tracker.
				logging.Infof("workspace repo selection: tag %q names code repo %q (ci#1234)", trimmed, slug)
				return slug, "explicit code repo tag"
			}
			if trackerSlug == "" {
				trackerSlug, trackerReason, trackerTag = canonicalRepoOwner(owner, codeRepoName)+"/"+codeRepoName, reason, trimmed
			}
			continue
		}
		// A bare repository name (no owner) is not a slug, but it still names a
		// repository: resolve it against the tracker aliases too.
		bare := strings.ToLower(strings.TrimSuffix(strings.Trim(raw, "/"), ".git"))
		if reason, tracker := trackerRepoReasons[bare]; tracker && trackerSlug == "" {
			trackerSlug, trackerReason, trackerTag = CodeRepoSlug, reason, trimmed
		}
	}
	if trackerSlug != "" {
		// ci#1234: log the tag, the chosen repo and why, so a sandbox provisioned
		// from the wrong remote is attributable after the fact.
		logging.Infof("workspace repo selection: tag %q names %s; selecting code repo %q instead (ci#1234)", trackerTag, trackerReason, trackerSlug)
		return trackerSlug, trackerReason
	}
	return "", ""
}

// ResolveWorkspaceRepo applies the tracker-vs-code rule (ci#1234) to a single
// workspace repo selector: the value a sandbox request carries as its checkout
// spec (`repo:` tag, stored pin or tool-init pin). A selector naming a tracker
// repository is rewritten to the code repository and the second return value
// explains why; every other selector is returned unchanged with an empty reason.
//
// This is the last line of defence: even when a caller passes a tracker selector
// straight into TempWorkspaceRootSpec, the workspace is never provisioned as a
// tracker checkout that cannot reach the code refs the agent must edit.
func ResolveWorkspaceRepo(repo string) (string, string) {
	trimmed := strings.TrimSpace(repo)
	if trimmed == "" {
		return "", ""
	}
	if slug := RepoSlug(trimmed); slug != "" {
		owner, name, _ := strings.Cut(slug, "/")
		if reason, tracker := trackerRepoReasons[name]; tracker {
			resolved := canonicalRepoOwner(owner, codeRepoName) + "/" + codeRepoName
			logging.Infof("workspace repo selection: selector %q names %s; selecting code repo %q instead (ci#1234)", trimmed, reason, resolved)
			return resolved, reason
		}
		return slug, ""
	}
	bare := strings.ToLower(strings.TrimSuffix(strings.Trim(trimmed, "/"), ".git"))
	if reason, tracker := trackerRepoReasons[bare]; tracker {
		logging.Infof("workspace repo selection: selector %q names %s; selecting code repo %q instead (ci#1234)", trimmed, reason, CodeRepoSlug)
		return CodeRepoSlug, reason
	}
	return trimmed, ""
}

// writtenTaskRepo returns the task repository as the dispatch tag wrote it
// (`owner/name`, owner not canonicalised), falling back to the already resolved
// slug. It is what keeps the owner scheme of a pin that is deliberately hosted
// somewhere other than the project forge.
func writtenTaskRepo(tags []string, fallback string) string {
	for _, tag := range tags {
		trimmed := strings.TrimSpace(tag)
		if !strings.HasPrefix(strings.ToLower(trimmed), TaskRepoTagPrefix) {
			continue
		}
		raw := strings.TrimSpace(trimmed[len(TaskRepoTagPrefix):])
		raw = strings.TrimSuffix(strings.Trim(raw, "/"), ".git")
		parts := strings.Split(raw, "/")
		if len(parts) == 2 && strings.TrimSpace(parts[0]) != "" && strings.TrimSpace(parts[1]) != "" {
			return strings.ToLower(strings.TrimSpace(parts[0])) + "/" + strings.ToLower(strings.TrimSpace(parts[1]))
		}
	}
	return fallback
}

// RawRepoSlug is RepoSlug without the forge org canonicalisation: it returns
// the `owner/name` exactly as the reference wrote it, which is what tells a
// caller whether a pin still carries the historic owner of a repository that
// has since moved into the public org.
func RawRepoSlug(reference string) string {
	slug := RepoSlug(reference)
	if slug == "" {
		return ""
	}
	owner, name, _ := strings.Cut(slug, "/")
	if canonicalRepoOwner(owner, name) == owner {
		return slug
	}
	// Re-derive the written owner, not the canonical one.
	rest := strings.TrimSpace(reference)
	if idx := strings.Index(rest, "://"); idx >= 0 {
		rest = rest[idx+3:]
		if slash := strings.Index(rest, "/"); slash >= 0 {
			rest = rest[slash+1:]
		}
	} else if colon := strings.Index(rest, ":"); colon >= 0 && !strings.Contains(rest[:colon], "/") {
		rest = rest[colon+1:]
	}
	rest = strings.TrimSuffix(strings.Trim(rest, "/"), ".git")
	parts := strings.Split(rest, "/")
	if len(parts) != 2 {
		return slug
	}
	return strings.ToLower(parts[0]) + "/" + strings.ToLower(parts[1])
}

// RepoSlug reduces a repository reference (`owner/name`,
// `https://github.com/owner/name(.git)` or `git@github.com:owner/name.git`) to
// the canonical lower-case `owner/name` slug used for comparison.
func RepoSlug(reference string) string {
	trimmed := strings.TrimSpace(reference)
	if trimmed == "" {
		return ""
	}
	if idx := strings.Index(trimmed, "://"); idx >= 0 {
		rest := trimmed[idx+3:]
		slash := strings.Index(rest, "/")
		if slash < 0 {
			return ""
		}
		// drop the host: what remains starts at the owner.
		trimmed = rest[slash+1:]
	} else if colon := strings.Index(trimmed, ":"); colon >= 0 && !strings.Contains(trimmed[:colon], "/") {
		// scp-like syntax: git@github.com:owner/name.git
		trimmed = trimmed[colon+1:]
	}
	trimmed = strings.TrimSuffix(strings.Trim(trimmed, "/"), ".git")
	parts := strings.Split(trimmed, "/")
	if len(parts) != 2 {
		return ""
	}
	owner := strings.ToLower(strings.TrimSpace(parts[0]))
	name := strings.ToLower(strings.TrimSpace(parts[1]))
	if owner == "" || name == "" {
		return ""
	}
	return canonicalRepoOwner(owner, name) + "/" + name
}

// pinnedWorkspaceRepo reads `tool_init.<selector>.git_repo` out of a config map.
func pinnedWorkspaceRepo(config map[string]interface{}) string {
	if config == nil {
		return ""
	}
	toolInit, ok := config[ToolInitConfigKey].(map[string]interface{})
	if !ok {
		return ""
	}
	selector, ok := toolInit[WorkspaceSelectorTool].(map[string]interface{})
	if !ok {
		return ""
	}
	repo, _ := selector[WorkspaceRepoConfigKey].(string)
	return repo
}

// RepoPrefix returns the URL prefix (scheme+host, or the scp-like `git@host:`)
// a repository reference was written with, so a rewritten pin keeps the host it
// was configured with instead of being forced onto the project forge. A bare
// `owner/name` slug has no host, and defaults to the self-hosted forge at
// https://git.msgmate.io/.
func RepoPrefix(reference string) string {
	trimmed := strings.TrimSpace(reference)
	if trimmed == "" {
		return ForgeURLPrefix
	}
	if idx := strings.Index(trimmed, "://"); idx >= 0 {
		rest := trimmed[idx+3:]
		slash := strings.Index(rest, "/")
		if slash < 0 {
			return ForgeURLPrefix
		}
		return trimmed[:idx+3] + rest[:slash] + "/"
	}
	if colon := strings.Index(trimmed, ":"); colon >= 0 && !strings.Contains(trimmed[:colon], "/") {
		return trimmed[:colon+1]
	}
	return ForgeURLPrefix
}

// ReconcileTaskRepo rewrites a *stored* workspace pin that contradicts the task
// repository named by the dispatch tags (ci#687). The caller-pinned payload
// (the request's tool_init) is passed separately so an explicit selection is
// always left alone, and a config without a contradicting pin is returned
// unchanged.
//
// ci#1048: a stored pin that names a *provisioned workspace* (auto_sandbox
// selection, workspace_uuid, ...) is equally contradicting - the selector then
// hands the agent the pre-provisioned monorepo checkout and never clones the
// task repo, which is how the development-lead role failed the ci#622 selfcheck
// with `sandbox_misprovisioned_workspace`. Such a pin is reconciled by pinning
// the task repo and dropping the stale workspace identity, so provisioning
// clones the task repository instead of reattaching the wrong checkout.
//
// ci#1120: the same branch reconciles a pin whose provisioned workspace root was
// reported as *missing* (see NoteSandboxWorkspaceMissingRoot). A dead pin is
// equally misprovisioned - replaying it re-enters a `/workspace/coder-<uuid>`
// that does not exist, which is the deterministic failure the tool-error
// classifier sees - so the stale identity is dropped and the next turn
// re-selects a workspace instead of replaying the dead pin.
func ReconcileTaskRepo(config map[string]interface{}, tags []string, explicitToolInit map[string]interface{}) map[string]interface{} {
	taskRepo, taskRepoReason := ResolveTaskRepoFromTags(tags)
	if taskRepo != "" {
		// ci#1234: make the selection attributable from the transcript/logs -
		// which tag decided the checkout, which repo was chosen and why - so a
		// sandbox provisioned from the wrong remote can be explained afterwards.
		logging.Infof("workspace repo selection: resolved task repo %q from dispatch tags (reason: %s)", taskRepo, taskRepoReason)
	}
	if config == nil {
		return config
	}
	stored := pinnedWorkspaceRepo(config)
	storedSelector := selectorOf(config)
	explicitSelector := selectorOf(map[string]interface{}{ToolInitConfigKey: explicitToolInit})
	repoKnown := RepoSlug(stored) != ""
	// ci#1120: was this pin's provisioned workspace root reported missing?
	deadPin := pinsMissingWorkspaceRoot(storedSelector)
	if taskRepo == "" {
		if !deadPin || pinsProvisionedWorkspace(explicitSelector) ||
			RepoSlug(pinnedWorkspaceRepo(map[string]interface{}{ToolInitConfigKey: explicitToolInit})) != "" {
			// No dispatch task repo and either a live pin or a caller pin:
			// nothing to reconcile.
			return config
		}
		// The pin names a workspace that no longer exists: drop the identity so
		// the next turn selects a (fresh) workspace instead of reattaching it,
		// keeping the repository the pin named.
		return withSelector(config, dropWorkspaceIdentity(storedSelector))
	}
	if repoKnown && RepoSlug(stored) == taskRepo && !deadPin && RawRepoSlug(stored) == taskRepo {
		// Already the task repo, written in its canonical org: leave it to the
		// ordinary seeding path.
		return config
	}
	if !repoKnown && !pinsProvisionedWorkspace(storedSelector) {
		// Nothing pinned at all: the ordinary seeding path pins the task repo.
		return config
	}
	if pinsProvisionedWorkspace(explicitSelector) ||
		RepoSlug(pinnedWorkspaceRepo(map[string]interface{}{ToolInitConfigKey: explicitToolInit})) != "" {
		// The caller pinned the workspace for this interaction explicitly.
		return config
	}

	out := make(map[string]interface{}, len(config))
	for key, value := range config {
		out[key] = value
	}
	reconciledSelector := make(map[string]interface{}, len(storedSelector))
	for key, value := range storedSelector {
		reconciledSelector[key] = value
	}
	prefix := RepoPrefix(stored)
	target := taskRepo
	switch prefix {
	case ForgeURLPrefix, "https://github.com/", "http://github.com/":
		// A bare slug or the historic github https prefix is rewritten to the
		// project forge with the canonical owner: the repository is self-hosted
		// there now, and a pin written as `msgmate-io/<public-name>` must not
		// name an org that does not hold it.
		prefix = ForgeURLPrefix
	default:
		// ci#687: any other host (scp-like `git@host:`, gitlab, ...) is kept,
		// together with the owner scheme it was written with; only the
		// repository name comes from the task repo.
		owner, _, _ := strings.Cut(writtenTaskRepo(tags, taskRepo), "/")
		_, name, _ := strings.Cut(taskRepo, "/")
		if owner != "" && name != "" {
			target = owner + "/" + name
		}
	}
	reconciledSelector[WorkspaceRepoConfigKey] = prefix + target
	// The stale identity is what keeps the agent attached to the wrong
	// checkout; the task repo pin above wins only if it is dropped.
	for _, key := range WorkspaceIdentityConfigKeys {
		delete(reconciledSelector, key)
	}
	// ci#1120: a dead-pin observation is consumed here - the pin above is the
	// replacement, so keeping the marker would keep reconciling it forever.
	delete(reconciledSelector, workspaceRootMissingConfigKey)
	reconciledInit := make(map[string]interface{}, len(toolInitOf(config)))
	toolInit, _ := config[ToolInitConfigKey].(map[string]interface{})
	for key, value := range toolInit {
		reconciledInit[key] = value
	}
	reconciledInit[WorkspaceSelectorTool] = reconciledSelector
	out[ToolInitConfigKey] = reconciledInit
	return out
}

// workspaceRootMissingConfigKey is the server-owned selector key that records
// that the root of the workspace this pin names was reported missing (ci#1120).
// The tool-error classifier in api/msgmate sees the failure; the dispatch path
// cannot, so the observation is stamped onto the stored selector and consumed
// here on the next turn. It is written as a string path
// (`/workspace/coder-<uuid>`) or "true".
const workspaceRootMissingConfigKey = "workspace_root_missing"

// NoteSandboxWorkspaceMissingRoot records on a stored workspace selector that the
// provisioned workspace root it names was reported missing (ci#1120), so the
// next turn's ReconcileTaskRepo can drop the dead identity instead of replaying a
// pin that cannot work. An empty selector or one without a provisioned identity
// is returned unchanged. The input is never mutated.
func NoteSandboxWorkspaceMissingRoot(selector map[string]interface{}, missingPath string) map[string]interface{} {
	if !pinsProvisionedWorkspace(selector) {
		return selector
	}
	out := make(map[string]interface{}, len(selector)+1)
	for key, value := range selector {
		out[key] = value
	}
	if path := strings.TrimSpace(missingPath); path != "" {
		out[workspaceRootMissingConfigKey] = path
	} else {
		out[workspaceRootMissingConfigKey] = true
	}
	return out
}

// pinsMissingWorkspaceRoot reports whether a stored workspace selector was
// marked as naming a workspace root that does not exist (ci#1120).
func pinsMissingWorkspaceRoot(selector map[string]interface{}) bool {
	if !pinsProvisionedWorkspace(selector) {
		return false
	}
	value, ok := selector[workspaceRootMissingConfigKey]
	if !ok {
		return false
	}
	switch typed := value.(type) {
	case bool:
		return typed
	case string:
		return strings.TrimSpace(typed) != ""
	default:
		return false
	}
}

// dropWorkspaceIdentity returns a copy of selector without the provisioned
// workspace identity keys and without the ci#1120 missing-root marker: what
// remains is a repository pin the selector can re-provision from.
func dropWorkspaceIdentity(selector map[string]interface{}) map[string]interface{} {
	out := make(map[string]interface{}, len(selector))
	for key, value := range selector {
		out[key] = value
	}
	for _, key := range WorkspaceIdentityConfigKeys {
		delete(out, key)
	}
	delete(out, workspaceRootMissingConfigKey)
	return out
}

// withSelector returns a copy of config whose `tool_init.<selector>` payload is
// replaced by selector. The input config is never mutated.
func withSelector(config map[string]interface{}, selector map[string]interface{}) map[string]interface{} {
	out := make(map[string]interface{}, len(config))
	for key, value := range config {
		out[key] = value
	}
	reconciledInit := make(map[string]interface{}, len(toolInitOf(config)))
	for key, value := range toolInitOf(config) {
		reconciledInit[key] = value
	}
	reconciledInit[WorkspaceSelectorTool] = selector
	out[ToolInitConfigKey] = reconciledInit
	return out
}

// selectorOf returns the `tool_init.<selector>` sub-map of a config, or nil.
func selectorOf(config map[string]interface{}) map[string]interface{} {
	if config == nil {
		return nil
	}
	selector, _ := toolInitOf(config)[WorkspaceSelectorTool].(map[string]interface{})
	return selector
}

// toolInitOf returns the `tool_init` sub-map of a config, or nil.
func toolInitOf(config map[string]interface{}) map[string]interface{} {
	if config == nil {
		return nil
	}
	toolInit, _ := config[ToolInitConfigKey].(map[string]interface{})
	return toolInit
}

// pinsProvisionedWorkspace reports whether a workspace selector names an already
// provisioned sandbox workspace instead of a repository to clone: either an
// identity key is set, or the payload asks for `auto_sandbox` without naming a
// repository (the shape a role bot ends up with after it once selected a
// workspace by hand).
func pinsProvisionedWorkspace(selector map[string]interface{}) bool {
	if len(selector) == 0 {
		return false
	}
	for _, key := range WorkspaceIdentityConfigKeys {
		if value, ok := selector[key]; ok && strings.TrimSpace(stringOfAny(value)) != "" {
			return true
		}
	}
	if auto, ok := selector[AutoSandboxConfigKey]; ok && truthy(auto) &&
		strings.TrimSpace(stringOfAny(selector[WorkspaceRepoConfigKey])) == "" {
		return true
	}
	return false
}

// stringOfAny renders a JSON-ish selector value as a trimmed string.
func stringOfAny(value interface{}) string {
	switch typed := value.(type) {
	case string:
		return typed
	case nil:
		return ""
	default:
		return strings.TrimSpace(fmt.Sprintf("%v", typed))
	}
}

// truthy reports whether a JSON-ish selector value means "yes".
func truthy(value interface{}) bool {
	switch typed := value.(type) {
	case bool:
		return typed
	case string:
		switch strings.ToLower(strings.TrimSpace(typed)) {
		case "true", "1", "yes", "on":
			return true
		}
		return false
	case float64:
		return typed != 0
	case int:
		return typed != 0
	}
	return false
}

// Project forge identity.
//
// Every first-party repository (the monorepo, the clients, the interface modules
// and all integrations) is self-hosted on Forgejo at git.msgmate.io: public
// repositories in the `open-chat` org, private ones in `msgmate-io`. A stored
// tag or pin may still carry the historic `msgmate-io` owner for a repository
// that is public now, so the slug is resolved to the org the repository
// actually lives in before it is composed into a clone URL.
const (
	// ForgeHost is the host serving every first-party repository.
	ForgeHost = "git.msgmate.io"
	// ForgeURLPrefix is the scheme+host prefix of a clone URL on the forge.
	ForgeURLPrefix = "https://" + ForgeHost + "/"
	// ForgePublicOrg owns the public repositories.
	ForgePublicOrg = "open-chat"
	// ForgePrivateOrg owns the private repositories.
	ForgePrivateOrg = "msgmate-io"
)

// forgePublicRepos are the repositories that live in the public `open-chat` org.
var forgePublicRepos = map[string]bool{
	"git-tool-fixture":                            true,
	"homebrew-tap":                                true,
	"open-chat-go":                                true,
	"open-chat-go-build-tools":                    true,
	"open-chat-go-community-coder-integration":    true,
	"open-chat-go-community-sandboxes":            true,
	"open-chat-go-community-ssh-integration":      true,
	"open-chat-go-federation":                     true,
	"open-chat-go-golang-client":                  true,
	"open-chat-go-harness-in-harness-integration": true,
	"open-chat-go-integration-interface":          true,
	"open-chat-go-js-client":                      true,
	"open-chat-go-mcp-integration":                true,
	"open-chat-go-python-client":                  true,
	"open-chat-go-rest-api-tool-integration":      true,
	"open-chat-go-tool-interface":                 true,
	"open-chat-landing-recordings":                true,
	"open-chat-localai":                           true,
	"open-chat-python-client":                     true,
	"open-chat-releases":                          true,
	"open-chat-typescript-client":                 true,
	"open-chat-ui":                                true,
}

// canonicalRepoOwner returns the org a repository lives in on the project forge.
// The public set wins over the given owner, so a stale `msgmate-io/<public-name>`
// slug cannot produce a clone URL that does not exist.
func canonicalRepoOwner(owner, name string) string {
	if forgePublicRepos[strings.ToLower(strings.TrimSpace(name))] {
		return ForgePublicOrg
	}
	if owner = strings.ToLower(strings.TrimSpace(owner)); owner != "" {
		return owner
	}
	return ForgePrivateOrg
}
