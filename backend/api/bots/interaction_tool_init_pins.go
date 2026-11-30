package bots

import (
	"backend/api/msgmate"
	"backend/coordination"
	"backend/database"
	"encoding/json"
	"fmt"
	"net/url"
	"strings"
)

// ToolNameGithubIssueComment is the typed write tool whose target the server
// pins: a bot that is granted it may comment on the dispatching issue and
// nowhere else (ci#1049).
const ToolNameGithubIssueComment = "github_issue_comment"

// ToolNameDispatchAgent is the second pinned write tool: it starts a bot
// interaction from the dispatching issue, so its target is server-bound the same
// way the comment tool's is (ci#1189).
const ToolNameDispatchAgent = "coder_dispatch_agent"

// pinnedWriteToolNames lists every write tool the server grants only together
// with a server-owned pin. Keeping them in one slice means a new pinned tool is
// a one-line addition and can never be granted without its pin.
func pinnedWriteToolNames() []string {
	return []string{ToolNameGithubIssueComment, ToolNameDispatchAgent}
}

// ToolInitPinsFromTrigger derives the server-owned tool-init pins for an
// interaction from its dispatch trigger: the `repo:<owner/name>` and
// `issue:<n>` / `ci#<n>` dispatch tags first (the values the dispatcher stamped
// from the triggering event), then the interaction's post-action repo/number as
// the fallback the CI bot itself configured. When neither names a target the
// interaction gets no pin at all: fail closed, so the write tool is simply not
// granted instead of being granted with a caller-chosen target.
func ToolInitPinsFromTrigger(tags []string, config map[string]interface{}) map[string]map[string]interface{} {
	repo, number := toolInitPinTarget(tags, config)
	if repo == "" || number == "" {
		return map[string]map[string]interface{}{}
	}
	return map[string]map[string]interface{}{
		ToolNameGithubIssueComment: {
			database.ToolInitPinnedFieldRepo:        repo,
			database.ToolInitPinnedFieldIssueNumber: number,
		},
		ToolNameDispatchAgent: {
			database.ToolInitPinnedFieldRepo:        repo,
			database.ToolInitPinnedFieldIssueNumber: number,
		},
	}
}

// toolInitPinTarget resolves the (repo, issue number) an interaction is bound
// to. Tags win over the post-action; an empty result means "unidentified".
func toolInitPinTarget(tags []string, config map[string]interface{}) (string, string) {
	repo := repoFromDispatchTags(tags)
	number := ticketNumberFromDispatchTags(tags)
	if repo != "" && number != "" {
		return repo, number
	}
	actionRepo, actionNumber := repoAndNumberFromPostActions(config)
	if repo == "" {
		repo = actionRepo
	}
	if number == "" && actionNumber != "" {
		number = actionNumber
	}
	return repo, number
}

// repoFromDispatchTags returns the first `repo:<owner/name>` tag.
func repoFromDispatchTags(tags []string) string {
	for _, tag := range tags {
		value := strings.TrimSpace(tag)
		if !strings.HasPrefix(strings.ToLower(value), "repo:") {
			continue
		}
		if slug := normalizeToolInitPinRepo(strings.TrimPrefix(value, "repo:")); slug != "" {
			return slug
		}
	}
	return ""
}

// ticketNumberFromDispatchTags returns the numeric ticket of the first canonical
// ticket tag (`issue:`, `ticket:` or a bare `ci#`/`gh#` reference).
func ticketNumberFromDispatchTags(tags []string) string {
	ticket, _ := coordination.TicketFromTags(tags)
	return normalizeToolInitPinNumber(ticket)
}

// repoAndNumberFromPostActions reads the repo/number (or the issue URL the repo
// and number can be derived from) of the interaction's configured post action.
func repoAndNumberFromPostActions(config map[string]interface{}) (string, string) {
	if config == nil {
		return "", ""
	}
	entries := []map[string]interface{}{}
	if single, ok := config["post_action"].(map[string]interface{}); ok {
		entries = append(entries, single)
	}
	if list, ok := config["post_actions"].([]interface{}); ok {
		for _, item := range list {
			if entry, ok := item.(map[string]interface{}); ok {
				entries = append(entries, entry)
			}
		}
	}
	for _, entry := range entries {
		repo := normalizeToolInitPinRepo(stringOf(entry["repo"]))
		number := normalizeToolInitPinNumber(stringOf(entry["number"]))
		issueURL := strings.TrimSpace(stringOf(entry["issue"]))
		if issueURL == "" {
			issueURL = strings.TrimSpace(stringOf(entry["issue_url"]))
		}
		if issueURL != "" {
			urlRepo, urlNumber := repoAndNumberFromIssueURL(issueURL)
			if repo == "" {
				repo = urlRepo
			}
			if number == "" {
				number = urlNumber
			}
		}
		if repo != "" && number != "" {
			return repo, number
		}
	}
	return "", ""
}

// repoAndNumberFromIssueURL splits an issue/pull URL into its repo slug and
// number.
//
// The path shape differs between the forges this project uses, so the split is
// not positional (ci#1207):
//
//	https://github.com/<owner>/<repo>/issues/<n>
//	https://api.github.com/repos/<owner>/<repo>/issues/<n>
//	https://git.msgmate.io/<owner>/<repo>/issues/<n>
//	https://git.msgmate.io/api/v1/repos/<owner>/<repo>/issues/<n>
//
// The owner/repo pair is therefore taken from the segments right before the
// `issues` / `pulls` marker, which resolves all four shapes (and keeps a
// Forgejo/Gitea API URL from pinning `api/v1` as the repository).
func repoAndNumberFromIssueURL(raw string) (string, string) {
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || parsed.Host == "" {
		return "", ""
	}
	parts := strings.Split(strings.Trim(parsed.Path, "/"), "/")
	for i, part := range parts {
		switch strings.ToLower(part) {
		case "issues", "pulls", "pull", "merge_requests":
			if i < 2 || i+1 >= len(parts) {
				return "", ""
			}
			repo := normalizeToolInitPinRepo(parts[i-2] + "/" + parts[i-1])
			number := normalizeToolInitPinNumber(parts[i+1])
			if repo == "" || number == "" {
				return "", ""
			}
			return repo, number
		}
	}
	return "", ""
}

// bindInteractionToolInitPins stamps the reserved `tool_init_pins` section onto
// the interaction's shared config. The section is server-owned: any caller
// supplied value is dropped first, so a dispatch cannot pre-seed a pin (or
// suppress one) by shipping the reserved key in its config.
func bindInteractionToolInitPins(config map[string]interface{}, tags []string) map[string]interface{} {
	if config == nil {
		return nil
	}
	delete(config, database.ToolInitPinsKey)
	pins := ToolInitPinsFromTrigger(tags, config)
	if len(pins) == 0 {
		return config
	}
	raw := make(map[string]interface{}, len(pins))
	for toolName, pin := range pins {
		raw[toolName] = pin
	}
	config[database.ToolInitPinsKey] = raw
	return config
}

// grantPinnedWriteTool adds every pinned write tool to the interaction's tool
// list when it is resolvable for this deployment. The grant is the whole point of
// the pin: a tool is only handed out *because* its target is server-bound, so an
// interaction without a pin never gets it (fail closed). A tool is skipped when it
// has no pin, when this deployment does not implement it, or when it is already
// granted, so the grant can never turn into a validation failure.
func grantPinnedWriteTool(config map[string]interface{}, pins map[string]map[string]interface{}) {
	if config == nil || len(pins) == 0 {
		return
	}
	names, err := collectToolNames(config["tools"])
	if err != nil {
		names = nil
	}
	for _, toolName := range pinnedWriteToolNames() {
		if _, pinned := pins[toolName]; !pinned {
			continue
		}
		// The tools are served by the integration module and registered at
		// startup, so they only resolve when this deployment provides them.
		if _, found := msgmate.NewToolByName(toolName); !found {
			continue
		}
		if toolNameGranted(names, toolName) {
			continue
		}
		names = append(names, toolName)
	}
	if len(names) == 0 {
		return
	}
	granted := make([]interface{}, 0, len(names))
	for _, name := range names {
		granted = append(granted, name)
	}
	config["tools"] = granted
}

// toolNameGranted reports whether name is already part of the tool list.
func toolNameGranted(names []string, toolName string) bool {
	for _, name := range names {
		if strings.EqualFold(strings.TrimSpace(name), toolName) {
			return true
		}
	}
	return false
}

// applyInteractionToolInitPins is the single entry point the interaction-creation
// path calls: it binds the server-owned pins from the dispatch trigger and grants
// the pinned write tool only when such a pin exists.
func applyInteractionToolInitPins(config map[string]interface{}, tags []string) map[string]interface{} {
	config = bindInteractionToolInitPins(config, tags)
	grantPinnedWriteTool(config, database.ToolInitPinsFromConfig(config))
	return config
}

func normalizeToolInitPinRepo(repo string) string {
	trimmed := strings.Trim(strings.TrimSpace(repo), "/")
	if trimmed == "" || len(strings.Split(trimmed, "/")) != 2 {
		return ""
	}
	return strings.ToLower(trimmed)
}

func normalizeToolInitPinNumber(number string) string {
	trimmed := strings.TrimSpace(strings.ToLower(number))
	for _, prefix := range []string{"ci#", "gh#", "issue:", "ticket:", "issue/#", "#"} {
		if strings.HasPrefix(trimmed, prefix) {
			trimmed = strings.TrimSpace(strings.TrimPrefix(trimmed, prefix))
			break
		}
	}
	if trimmed == "" {
		return ""
	}
	for _, r := range trimmed {
		if r < '0' || r > '9' {
			return ""
		}
	}
	return trimmed
}

// stringOf renders a decoded JSON scalar as a string (numbers included).
func stringOf(value interface{}) string {
	switch typed := value.(type) {
	case nil:
		return ""
	case string:
		return typed
	case float64:
		if typed == float64(int64(typed)) {
			return fmt.Sprintf("%d", int64(typed))
		}
		return fmt.Sprint(typed)
	case json.Number:
		return typed.String()
	default:
		return fmt.Sprint(typed)
	}
}
