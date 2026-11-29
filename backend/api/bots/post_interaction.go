package bots

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"strings"
	"time"

	"backend/api/chats"
	"backend/api/msgmate"
	"backend/chatstate"
	"backend/database"
	"backend/devloop"
	"backend/githublinks"
	"backend/logging"
	"backend/ticketcontinuity"

	"github.com/hibiken/asynq"
	"gorm.io/gorm"
)

// This file implements the backend-agnostic "post the final message for them"
// hook (ci#649). An interaction's shared config may carry a `post_action` /
// `post_actions` entry attached by the dispatching workflow or trigger; when the
// interaction finishes, its final reply is posted back to the tracker as a
// GitHub issue/PR comment. opencode runs this from its own chat backend; a
// native backend (eg the msgmate_coder plan bot, which registers no
// ChatBackendFunc) has no such hook, so the core runs it here at the shared
// completion choke point. The executor is registered into api/chats at init.

func init() {
	chats.RegisterPostInteractionRunner(runPostInteractionActions)
}

const (
	// postGithubTokenEnv must hold a GitHub PAT able to comment on the target
	// repositories (same credential opencode's executor uses).
	postGithubTokenEnv = "OPEN_CHAT_GITHUB_POST_TOKEN"
	// postGithubCommentTimeout bounds each GitHub API call.
	postGithubCommentTimeout = 30 * time.Second
	// postGithubMaxCommentBody caps the comment body.
	postGithubMaxCommentBody = 60000

	// postActionKindGithubComment posts the final message as an issue comment.
	postActionKindGithubComment = "github_issue_comment"
	// postActionKindPlanAutoImplement is attached to planning dispatches; its
	// plan comment is posted here (the follow-up implementation dispatch is
	// handled by the trigger/loop for the native path).
	postActionKindPlanAutoImplement = "plan_auto_implement"

	// planImplementationWIPTitleMarker is the default marker (ci#1028): an issue
	// whose title carries it still needs an explicit human approval before the
	// implementation dispatch, every other issue is dispatched autonomously once
	// the plan has been posted.
	planImplementationWIPTitleMarker = "[WIP]"
	// planImplementationGitHubAPIBaseEnv overrides the GitHub API host used to
	// resolve the triggering issue's title (tests point it at a local server).
	planImplementationGitHubAPIBaseEnv = "OPEN_CHAT_GITHUB_API_BASE"

	postActionDefaultReportHeader    = "<!-- open-chat-post-interaction -->\n## Open-Chat interaction report"
	postActionPlanImplementHeader    = "<!-- open-chat-post-interaction -->\n## Implementation plan"
	postActionEmptyReplyPlaceholder  = "(the interaction finished without a final text message)"
	postActionDoneStateKey           = "post_interaction_done"
	postActionTruncationNoticeSuffix = "\n\n_(final message truncated by open-chat post-interaction)_"
)

// postActionGithubComment is the decoded github_issue_comment post-action.
type postActionGithubComment struct {
	Repo   string  `json:"repo"`
	Number int     `json:"number"`
	Issue  *string `json:"issue_url,omitempty"`
	Header *string `json:"header,omitempty"`
	Footer *string `json:"footer,omitempty"`
	MaxLen *int    `json:"max_len,omitempty"`
}

// postActionPlanAutoImplement is the decoded plan_auto_implement post-action:
// post the finished plan and dispatch the implementation agent.
type postActionPlanAutoImplement struct {
	Repo   string  `json:"repo"`
	Number int     `json:"number"`
	Issue  *string `json:"issue_url,omitempty"`
	Bot    string  `json:"bot"`
	// Title is the triggering issue's title, when the dispatching integration
	// already knows it. It decides whether the implementation dispatch needs a
	// human approval (ci#1028); when empty the title is fetched.
	Title string `json:"title,omitempty"`
	// WipTitleMarker overrides the default `[WIP]` title marker.
	WipTitleMarker      string                 `json:"wip_title_marker,omitempty"`
	RequireConfirmation *bool                  `json:"require_confirmation,omitempty"`
	ToolInit            map[string]interface{} `json:"tool_init,omitempty"`
	ConfigOverrides     map[string]interface{} `json:"config_overrides,omitempty"`
	Header              *string                `json:"header,omitempty"`
	Footer              *string                `json:"footer,omitempty"`
	MaxLen              *int                   `json:"max_len,omitempty"`
}

// runPostInteractionActions is the registered executor. It is best-effort: every
// error is logged and never aborts the interaction lifecycle.
func runPostInteractionActions(db *gorm.DB, queueClient *asynq.Client, queueInspector *asynq.Inspector, chat database.Chat, replyText string) {
	if db == nil || chat.ID == 0 {
		return
	}
	loaded := chat
	if loaded.SharedConfig == nil {
		if err := db.Preload("SharedConfig").Where("id = ?", chat.ID).First(&loaded).Error; err != nil {
			return
		}
	}
	if loaded.SharedConfig == nil || len(loaded.SharedConfig.ConfigData) == 0 {
		return
	}

	// A chat whose external backend runs its own post-actions (eg opencode) must
	// not be posted twice. The native coder registers no ChatBackendFunc, so
	// IsRegisteredChatBackend is false and this executor handles it.
	config := map[string]interface{}{}
	if err := json.Unmarshal(loaded.SharedConfig.ConfigData, &config); err != nil {
		return
	}
	if backend := chatstate.ChatBackendNameFromConfig(config); msgmate.IsRegisteredChatBackend(backend) {
		return
	}

	actions := loadChatPostActions(loaded.SharedConfig.ConfigData)
	if len(actions) == 0 {
		return
	}
	// Post at most once per interaction: an autonomous interaction may finish
	// several consecutive turns (auto-continue), and the plan must not be posted
	// once per turn.
	if postActionsAlreadyRan(db, loaded.ID) {
		return
	}

	text := strings.TrimSpace(replyText)
	if text == "" {
		text = postActionEmptyReplyPlaceholder
	}
	for _, action := range actions {
		switch kind, _ := action["kind"].(string); kind {
		case postActionKindPlanAutoImplement:
			if err := runPlanAutoImplement(db, queueClient, queueInspector, loaded, action, text); err != nil {
				logging.Errorf("post-interaction: plan_auto_implement failed for chat %s: %v", loaded.UUID, err)
			}
		case postActionKindPullRequestReview:
			// ci#622: the review role's durable output is a pull request review,
			// not an issue comment, so the review bot's turn ends with a review
			// on the fixture PR instead of a comment nobody asserted on.
			review, ok := decodePostActionPullRequestReview(action)
			if !ok {
				logging.Infof("post-interaction: skipping invalid pull request review action for chat %s", loaded.UUID)
				continue
			}
			if err := runPullRequestReview(review, text); err != nil {
				logging.Errorf("post-interaction: github_pull_request_review failed for chat %s: %v", loaded.UUID, err)
			}
		default:
			comment, ok := decodePostActionGithubComment(action)
			if !ok {
				logging.Infof("post-interaction: skipping unsupported post action for chat %s", loaded.UUID)
				continue
			}
			if err := postGithubInteractionComment(comment, text); err != nil {
				logging.Errorf("post-interaction: github_issue_comment failed for chat %s: %v", loaded.UUID, err)
			}
		}
	}
	markPostActionsRan(db, loaded.ID)
}

// loadChatPostActions reads the `post_action` entry (or the `post_actions`
// list) of an interaction chat's shared config, keeping only the kinds this
// executor understands.
func loadChatPostActions(configData []byte) []map[string]interface{} {
	payload := map[string]interface{}{}
	if err := json.Unmarshal(configData, &payload); err != nil {
		return nil
	}
	raw := []map[string]interface{}{}
	if single, ok := payload["post_action"].(map[string]interface{}); ok {
		raw = append(raw, single)
	}
	if list, ok := payload["post_actions"].([]interface{}); ok {
		for _, item := range list {
			if m, ok := item.(map[string]interface{}); ok {
				raw = append(raw, m)
			}
		}
	}
	selected := make([]map[string]interface{}, 0, len(raw))
	for _, action := range raw {
		switch kind, _ := action["kind"].(string); kind {
		case "", postActionKindGithubComment, postActionKindPlanAutoImplement, postActionKindPullRequestReview:
			selected = append(selected, action)
		}
	}
	return selected
}

// decodePostActionGithubComment accepts either a flat github comment entry or a
// typed one and validates that it names a target.
func decodePostActionGithubComment(raw map[string]interface{}) (postActionGithubComment, bool) {
	blob, err := json.Marshal(raw)
	if err != nil {
		return postActionGithubComment{}, false
	}
	var action postActionGithubComment
	if err := json.Unmarshal(blob, &action); err != nil {
		return postActionGithubComment{}, false
	}
	issueURL := ""
	if action.Issue != nil {
		issueURL = strings.TrimSpace(*action.Issue)
	}
	if issueURL == "" && (strings.TrimSpace(action.Repo) == "" || action.Number == 0) {
		return postActionGithubComment{}, false
	}
	return action, true
}

// composePostCommentBody renders header + final agent text + footer, capping the
// body length.
func composePostCommentBody(action postActionGithubComment, replyText, defaultHeader string) string {
	header := defaultHeader
	if action.Header != nil && strings.TrimSpace(*action.Header) != "" {
		header = *action.Header
	}
	maxLen := postGithubMaxCommentBody
	if action.MaxLen != nil && *action.MaxLen > 0 && *action.MaxLen < maxLen {
		maxLen = *action.MaxLen
	}
	if len(replyText) > maxLen {
		replyText = replyText[:maxLen] + postActionTruncationNoticeSuffix
	}
	body := header + "\n\n" + replyText
	if action.Footer != nil && strings.TrimSpace(*action.Footer) != "" {
		body += "\n\n" + *action.Footer
	}
	return body
}

// postTokenForRepo resolves the credential for one tracker repository, so the
// split-forge deployment (tickets on Forgejo, code on git.msgmate.io) sends the
// Forgejo token instead of the GitHub PAT (ci#1207). For github.com repositories
// the historical OPEN_CHAT_GITHUB_POST_TOKEN still wins so existing single-forge
// deployments keep their behaviour. The legacy variable is never used as a
// fallback for the self-hosted forge: sending a github.com PAT to
// git.msgmate.io both fails and leaks the credential to another host. It also
// returns the environment variable that was consulted so "not configured"
// errors name the right knob.
func postTokenForRepo(repo string) (token string, tokenEnv string) {
	if value, env := githublinks.TokenForRepo(repo); value != "" {
		return value, env
	}
	envs := githublinks.TokenEnvForRepo(repo)
	if len(envs) == 0 {
		return "", postGithubTokenEnv
	}
	if envs[0] == postGithubTokenEnv {
		// github.com-hosted repository: the legacy post token is authoritative.
		return strings.TrimSpace(os.Getenv(postGithubTokenEnv)), postGithubTokenEnv
	}
	return "", envs[0]
}

// postGithubInteractionComment posts the composed comment to GitHub.
func postGithubInteractionComment(action postActionGithubComment, replyText string) error {
	token, tokenEnv := postTokenForRepo(action.Repo)
	if token == "" {
		return fmt.Errorf("%s is not configured; skipping github post action", tokenEnv)
	}
	body := composePostCommentBody(action, replyText, postActionDefaultReportHeader)
	return postGithubIssueComment(token, action, body)
}

// postGithubIssueComment POSTs a comment body to the action's target.
func postGithubIssueComment(token string, action postActionGithubComment, body string) error {
	endpoint := strings.TrimSpace(commentTargetEndpoint(action, gitAPIBase()))
	if endpoint == "" {
		return fmt.Errorf("no github target endpoint could be derived from the post action")
	}
	payload, err := json.Marshal(map[string]string{"body": body})
	if err != nil {
		return err
	}
	req, err := http.NewRequest(http.MethodPost, endpoint, bytes.NewReader(payload))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", gitAuthorizationHeader(endpoint, token))
	req.Header.Set("Accept", gitAcceptHeaderFor(endpoint))
	req.Header.Set("Content-Type", "application/json")
	resp, err := (&http.Client{Timeout: postGithubCommentTimeout}).Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		return fmt.Errorf("github api returned status %d posting issue comment", resp.StatusCode)
	}
	return nil
}

// postPlanAutoImplementCommentTo posts the finished plan as the plan role's
// plan comment on the triggering issue (the `plan_comment_posted` self-check
// contract, ci#940/ci#622). It is the delivery helper behind the
// `plan_auto_implement` post action's comment half, pointed at a local API
// base in tests.
func postPlanAutoImplementCommentTo(apiBase, token string, action postActionPlanAutoImplement, replyText string) error {
	if strings.TrimSpace(action.Bot) == "" {
		return fmt.Errorf("plan_auto_implement action has no bot configured")
	}
	comment := postActionGithubComment{
		Repo:   action.Repo,
		Number: action.Number,
		Issue:  action.Issue,
		Header: action.Header,
		Footer: action.Footer,
		MaxLen: action.MaxLen,
	}
	if comment.Header == nil || strings.TrimSpace(*comment.Header) == "" {
		header := postActionPlanImplementHeader
		comment.Header = &header
	}
	body := composePostCommentBody(comment, replyText, postActionPlanImplementHeader)
	endpoint := strings.TrimSpace(commentTargetEndpoint(comment, apiBase))
	if endpoint == "" {
		return fmt.Errorf("no github target endpoint could be derived from the plan post action")
	}
	payload, err := json.Marshal(map[string]string{"body": body})
	if err != nil {
		return err
	}
	req, err := http.NewRequest(http.MethodPost, endpoint, bytes.NewReader(payload))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", gitAuthorizationHeader(endpoint, token))
	req.Header.Set("Accept", gitAcceptHeaderFor(endpoint))
	req.Header.Set("Content-Type", "application/json")
	resp, err := (&http.Client{Timeout: postGithubCommentTimeout}).Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		return fmt.Errorf("github api returned status %d posting the plan comment", resp.StatusCode)
	}
	return nil
}

// commentTargetEndpoint derives the comment collection endpoint of a github
// comment action. An explicit `issue_url` wins; otherwise repo+number is used.
// A non-empty apiBase overrides the public GitHub API host (used by tests).
func commentTargetEndpoint(action postActionGithubComment, apiBase string) string {
	base := strings.TrimSuffix(strings.TrimSpace(apiBase), "/")
	issue := ""
	if action.Issue != nil {
		issue = strings.TrimSpace(*action.Issue)
	}
	if issue != "" {
		return strings.TrimSuffix(issue, "/") + "/comments"
	}
	if strings.TrimSpace(action.Repo) == "" || action.Number == 0 {
		return ""
	}
	repo := strings.Trim(strings.TrimSpace(action.Repo), "/")
	if base == "" {
		// ci#1207: the forge that owns this repo, not always api.github.com.
		base = gitAPIBaseForRepo(repo)
	}
	return fmt.Sprintf("%s/repos/%s/issues/%d/comments", base, repo, action.Number)
}

// postActionsAlreadyRan reports whether the interaction's post-actions were
// already executed (dedupe across auto-continued turns).
func postActionsAlreadyRan(db *gorm.DB, chatID uint) bool {
	var settings database.ChatSettings
	if err := db.Where("chat_id = ?", chatID).First(&settings).Error; err != nil {
		return false
	}
	if len(settings.ConfigData) == 0 {
		return false
	}
	config := map[string]interface{}{}
	if err := json.Unmarshal(settings.ConfigData, &config); err != nil {
		return false
	}
	done, _ := config[postActionDoneStateKey].(bool)
	return done
}

// markPostActionsRan records that the interaction's post-actions were executed.
func markPostActionsRan(db *gorm.DB, chatID uint) {
	if db == nil || chatID == 0 {
		return
	}
	settings := database.ChatSettings{}
	findErr := db.Where("chat_id = ?", chatID).First(&settings).Error
	if findErr != nil && findErr != gorm.ErrRecordNotFound {
		return
	}
	config := map[string]interface{}{}
	if findErr == nil && len(settings.ConfigData) > 0 {
		_ = json.Unmarshal(settings.ConfigData, &config)
	}
	config[postActionDoneStateKey] = true
	encoded, err := json.Marshal(config)
	if err != nil {
		return
	}
	if findErr == gorm.ErrRecordNotFound {
		_ = db.Create(&database.ChatSettings{ChatId: chatID, ConfigData: encoded}).Error
		return
	}
	_ = db.Model(&settings).Update("config_data", database.JSONRaw(encoded)).Error
}

// runPlanAutoImplement executes a plan_auto_implement action: it posts the
// finished plan to the triggering issue/PR and dispatches the implementation
// agent in a new interaction owned by the planning chat's human user.
func runPlanAutoImplement(db *gorm.DB, queueClient *asynq.Client, queueInspector *asynq.Inspector, chat database.Chat, raw map[string]interface{}, replyText string) error {
	action, ok := decodePostActionPlanAutoImplement(raw)
	if !ok {
		return fmt.Errorf("invalid plan_auto_implement action")
	}
	if strings.TrimSpace(action.Bot) == "" {
		return fmt.Errorf("plan_auto_implement action has no bot configured")
	}
	token, tokenEnv := postTokenForRepo(action.Repo)
	var commentErr error
	if token == "" {
		commentErr = fmt.Errorf("%s is not configured; skipping plan comment post action", tokenEnv)
	} else {
		commentErr = postPlanAutoImplementCommentTo("", token, action, replyText)
	}
	dispatchErr := dispatchPlanImplementation(db, queueClient, queueInspector, chat, action, replyText, commentErr == nil)
	if dispatchErr != nil {
		if commentErr != nil {
			return fmt.Errorf("plan comment failed: %v; implementation dispatch failed: %w", commentErr, dispatchErr)
		}
		return dispatchErr
	}
	return commentErr
}

// decodePostActionPlanAutoImplement decodes a plan_auto_implement action.
func decodePostActionPlanAutoImplement(raw map[string]interface{}) (postActionPlanAutoImplement, bool) {
	blob, err := json.Marshal(raw)
	if err != nil {
		return postActionPlanAutoImplement{}, false
	}
	var action postActionPlanAutoImplement
	if err := json.Unmarshal(blob, &action); err != nil {
		return postActionPlanAutoImplement{}, false
	}
	return action, true
}

// dispatchPlanImplementation starts the implementation agent in a new
// interaction owned by the planning chat's human user.
func dispatchPlanImplementation(db *gorm.DB, queueClient *asynq.Client, queueInspector *asynq.Inspector, chat database.Chat, action postActionPlanAutoImplement, replyText string, planPosted bool) error {
	if queueClient == nil || queueInspector == nil {
		return fmt.Errorf("async queue unavailable for implementation dispatch")
	}
	owner, err := interactionHumanOwner(db, chat.UUID)
	if err != nil {
		return err
	}
	runtime, err := resolveReadableBot(db, owner, strings.TrimSpace(action.Bot))
	if err != nil {
		return fmt.Errorf("implementation bot %q not found: %w", action.Bot, err)
	}
	overrides := action.ConfigOverrides
	if overrides == nil {
		overrides = map[string]interface{}{}
	}
	requireConfirmation, reason := planImplementationGate(action, planPosted)
	logging.Infof("plan_auto_implement: dispatching the implementation for %s#%d with require_confirmation=%v (%s)", action.Repo, action.Number, requireConfirmation, reason)
	req := CreateBotInteractionRequest{
		Message:             buildPlanImplementationPrompt(action, replyText, requireConfirmation),
		ConfigOverrides:     overrides,
		ToolInit:            action.ToolInit,
		AutoShare:           true,
		RequireConfirmation: requireConfirmation,
	}
	if _, err := createBotInteraction(db, queueClient, queueInspector, owner, runtime, req, postInteractionBaseURL()); err != nil {
		return err
	}
	return nil
}

// planImplementationGate decides the approval gate of an implementation dispatch
// (ci#1028): a plan that never reached the issue cannot be reviewed, so the
// dispatch stays gated; once the plan is posted the regular gate applies.
func planImplementationGate(action postActionPlanAutoImplement, planPosted bool) (bool, string) {
	if !planPosted {
		return true, "the plan comment could not be posted, so there is nothing to approve"
	}
	title := strings.TrimSpace(action.Title)
	if action.RequireConfirmation == nil && title == "" {
		fetched, err := fetchPlanImplementationIssueTitle(action)
		if err != nil {
			// Safe fallback: without a title we cannot rule out the `[WIP]`
			// marker, so a human has to approve.
			logging.Errorf("plan_auto_implement: could not resolve the issue title for %s#%d: %v", action.Repo, action.Number, err)
		} else {
			title = fetched
		}
	}
	return planImplementationRequiresConfirmation(action, title)
}

// planImplementationRequiresConfirmation decides whether a posted plan's
// implementation dispatch waits for a human approval (ci#1028). Once the plan
// has been posted the development lead continues straight into implementation
// for a normal issue; an issue whose title carries the work-in-progress marker
// (`[WIP]` by default) still needs an explicit human approval. An explicit
// `require_confirmation` from the dispatching action always wins. An
// unresolved (empty) title falls back to requiring confirmation.
func planImplementationRequiresConfirmation(action postActionPlanAutoImplement, title string) (bool, string) {
	if action.RequireConfirmation != nil {
		if *action.RequireConfirmation {
			return true, "the dispatch action requires confirmation"
		}
		return false, "the dispatch action auto-approves the plan"
	}
	marker := strings.TrimSpace(action.WipTitleMarker)
	if marker == "" {
		marker = planImplementationWIPTitleMarker
	}
	if titleCarriesWipMarker(title, marker) {
		return true, fmt.Sprintf("the issue title carries the %s marker", marker)
	}
	if strings.TrimSpace(title) == "" {
		return true, "the issue title could not be resolved"
	}
	return false, "the plan is posted and the issue title carries no work-in-progress marker"
}

// titleCarriesWipMarker reports whether an issue title carries the
// work-in-progress marker (case-insensitive, anywhere in the title).
func titleCarriesWipMarker(title, marker string) bool {
	title = strings.TrimSpace(title)
	marker = strings.TrimSpace(marker)
	if title == "" || marker == "" {
		return false
	}
	return strings.Contains(strings.ToLower(title), strings.ToLower(marker))
}

// gitAcceptHeader is the Accept header used by the tracker REST calls. Forgejo
// rejects/ignores GitHub's vendor media type, so a Forgejo deployment gets plain
// JSON (ci#1207).
func gitAcceptHeader() string {
	return gitAcceptHeaderFor("")
}

// gitAcceptHeaderFor is gitAcceptHeader resolved for one tracker endpoint, so a
// split deployment (tickets on github.com, code on git.msgmate.io) sends the
// right content negotiation to each host.
func gitAcceptHeaderFor(endpoint string) string {
	if endpoint != "" {
		if githublinks.ProviderForgejoFor(githublinks.ProviderForEndpoint(endpoint)) {
			return "application/json"
		}
		return "application/vnd.github+json"
	}
	if githublinks.ProviderForgejoFor(githublinks.Provider()) {
		return "application/json"
	}
	return "application/vnd.github+json"
}

// gitAuthorizationHeader renders the tracker Authorization header for one
// endpoint. GitHub accepts `Bearer`, Gitea/Forgejo wants `token`; a hardcoded
// scheme makes the write-back to a git.msgmate.io ticket fail with 401 while the
// loop still believes it reported back (ci#1207).
func gitAuthorizationHeader(endpoint, token string) string {
	if strings.TrimSpace(token) == "" {
		return ""
	}
	return githublinks.AuthSchemeForEndpoint(endpoint) + " " + strings.TrimSpace(token)
}

// gitAPIBaseEnv overrides the git forge REST base used by the post-action
// executor (ci#1207). The automatic development loop runs against the Forgejo
// instance behind ci.msgmate.io (git.msgmate.io), so the tracker REST calls must
// follow the configured forge instead of always hitting api.github.com.
const gitAPIBaseEnv = githublinks.EnvGitAPIBase

// gitAPIBase resolves the tracker REST base: OPEN_CHAT_GIT_API_BASE wins, then
// OPEN_CHAT_GIT_WEB_BASE (+ OPEN_CHAT_GIT_PROVIDER), then the historical
// OPEN_CHAT_GITHUB_API_BASE (kept so existing deployments keep working), then
// GitHub. A forge web base is normalized onto its REST base, so
// `https://git.msgmate.io` becomes `https://git.msgmate.io/api/v1`.
func gitAPIBase() string {
	return githublinks.ForgeAPIBase()
}

// gitAPIBaseForRepo resolves the tracker REST base for one repository, so a
// split deployment routes msgmate-io/* (the ci ticket tracker) to github.com and
// open-chat/* (the code) to git.msgmate.io (ci#1207).
func gitAPIBaseForRepo(repo string) string {
	return githublinks.APIBaseForRepo(repo)
}

// planImplementationGitHubAPIBase is the tracker API host used to resolve an
// issue title; OPEN_CHAT_GITHUB_API_BASE overrides it (tests point it at a local
// server) and OPEN_CHAT_GIT_API_BASE points it at another forge (ci#1207).
func planImplementationGitHubAPIBase() string {
	return gitAPIBase()
}

// fetchPlanImplementationIssueTitle resolves the triggering issue's title with
// the existing post token.
func fetchPlanImplementationIssueTitle(action postActionPlanAutoImplement) (string, error) {
	token, tokenEnv := postTokenForRepo(action.Repo)
	if token == "" {
		return "", fmt.Errorf("%s is not configured", tokenEnv)
	}
	repo := strings.Trim(strings.TrimSpace(action.Repo), "/")
	return fetchIssueTitleTo(planImplementationGitHubAPIBase(), token, repo, action.Number)
}

// fetchIssueTitleTo GETs an issue's title from the GitHub API. The apiBase
// parameter lets tests point the lookup at a local server.
func fetchIssueTitleTo(apiBase, token, repo string, number int) (string, error) {
	repo = strings.Trim(strings.TrimSpace(repo), "/")
	if repo == "" || number <= 0 {
		return "", fmt.Errorf("no repository/number to resolve an issue title from")
	}
	base := strings.TrimRight(strings.TrimSpace(apiBase), "/")
	if base == "" {
		// ci#1207: the forge that owns this repo, not always api.github.com.
		base = gitAPIBaseForRepo(repo)
	}
	endpoint := fmt.Sprintf("%s/repos/%s/issues/%d", base, repo, number)
	req, err := http.NewRequest(http.MethodGet, endpoint, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("Authorization", gitAuthorizationHeader(endpoint, token))
	req.Header.Set("Accept", gitAcceptHeaderFor(endpoint))
	resp, err := (&http.Client{Timeout: postGithubCommentTimeout}).Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		return "", fmt.Errorf("github api returned status %d fetching the issue title", resp.StatusCode)
	}
	payload := struct {
		Title string `json:"title"`
	}{}
	if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil {
		return "", fmt.Errorf("decode the issue title: %w", err)
	}
	title := strings.TrimSpace(payload.Title)
	if title == "" {
		return "", fmt.Errorf("github returned an empty title for %s#%d", repo, number)
	}
	return title, nil
}

// interactionHumanOwner returns the human participant of an interaction chat.
func interactionHumanOwner(db *gorm.DB, chatUUID string) (*database.User, error) {
	chat := database.Chat{}
	if err := db.Preload("User1").Preload("User2").Where("uuid = ?", chatUUID).First(&chat).Error; err != nil {
		return nil, fmt.Errorf("failed to load chat %s: %w", chatUUID, err)
	}
	if !chat.User1.IsAutomated && chat.User1.ID != 0 {
		user := chat.User1
		return &user, nil
	}
	if !chat.User2.IsAutomated && chat.User2.ID != 0 {
		user := chat.User2
		return &user, nil
	}
	return nil, fmt.Errorf("chat %s has no human owner to dispatch the implementation interaction", chatUUID)
}

// planImplementationTicketRef resolves the tracker ticket a plan_auto_implement
// dispatch serves, so the ci#1207 continuity instruction can name it. The
// dispatch payload carries either the issue URL (Forgejo on git.msgmate.io or the
// GitHub mirror) or just owner/repo plus the number; both are accepted and an
// unresolvable payload yields an invalid reference, which suppresses the
// instruction instead of emitting a wrong ticket.
func planImplementationTicketRef(action postActionPlanAutoImplement) ticketcontinuity.Ref {
	if action.Issue != nil {
		if ref, ok := ticketcontinuity.RefFromIssueURL(strings.TrimSpace(*action.Issue)); ok {
			return ref
		}
	}
	repo := strings.Trim(strings.TrimSpace(action.Repo), "/")
	owner, name, found := strings.Cut(repo, "/")
	if !found || action.Number <= 0 {
		return ticketcontinuity.Ref{}
	}
	ref := ticketcontinuity.Ref{
		Owner:  strings.TrimSpace(owner),
		Repo:   strings.TrimSpace(name),
		Number: action.Number,
	}
	if !ref.Valid() {
		return ticketcontinuity.Ref{}
	}
	return ref
}

// gitForgePlaybook renders the forge routing block for a plan dispatch whose
// repository lives on the self-hosted Forgejo instance (git.msgmate.io). The
// block itself lives in backend/devloop so it is testable without the database
// and HTTP plumbing of this package; a repository served by github.com gets no
// block at all, which keeps those prompts byte-identical (ci#1207).
func gitForgePlaybook(action postActionPlanAutoImplement) string {
	ticket := ""
	if ref := planImplementationTicketRef(action); ref.Valid() {
		ticket = ref.String()
	}
	return devloop.ForgePlaybook(action.Repo, ticket)
}

// buildPlanImplementationPrompt renders the coding-agent prompt for the plan.
// The `requireConfirmation` flag reflects the ci#1028 gate: a plan posted for a
// non-`[WIP]` issue is approved for autonomous continuation, while an explicit
// `require_confirmation`, a `[WIP]` issue title or an unposted plan still waits
// for an explicit human approval.
func buildPlanImplementationPrompt(action postActionPlanAutoImplement, replyText string, requireConfirmation bool) string {
	var b strings.Builder
	b.WriteString("You are a coding agent implementing a GitHub issue plan produced by a planning agent.\n")
	b.WriteString("Your durable playbook is part of your agent definition (system_prompt); follow it.\n")
	b.WriteString("Implement the plan fully on a separate PR with ALL applicable CI labels, then\n")
	b.WriteString("post a follow-up comment in the issue thread summarizing what you did.\n\n")
	// ci#1207: one branch per ticket. The loop must continue the pull request an
	// earlier dispatch already opened instead of starting another parallel one.
	if instruction := ticketcontinuity.Instruction(planImplementationTicketRef(action)); instruction != "" {
		b.WriteString(instruction)
		b.WriteString("\n")
	}
	b.WriteString("Approval state (ci#1028):\n")
	if requireConfirmation {
		b.WriteString("- This dispatch is gated: it needs an explicit human approval message before\n")
		b.WriteString("  you start implementing (the action requires confirmation, or the issue title\n")
		b.WriteString("  carries the work-in-progress marker, or the title could not be resolved).\n")
		b.WriteString("  Post/confirm the plan and wait for that approval; do not start coding on\n")
		b.WriteString("  your own.\n\n")
	} else {
		b.WriteString("- This dispatch is auto-approved: the plan has been posted and no gating\n")
		b.WriteString("  condition applies, so continue straight into implementation without waiting\n")
		b.WriteString("  for a separate human approval message.\n\n")
	}
	b.WriteString("Context:\n")
	if repo := strings.TrimSpace(action.Repo); repo != "" {
		fmt.Fprintf(&b, "- Repository: %s\n", repo)
	}
	if action.Number != 0 {
		fmt.Fprintf(&b, "- Issue/PR number: %d\n", action.Number)
	}
	if action.Issue != nil && strings.TrimSpace(*action.Issue) != "" {
		fmt.Fprintf(&b, "- Issue/PR URL: %s\n", githublinks.HumanURL(*action.Issue))
	}
	if playbook := gitForgePlaybook(action); playbook != "" {
		b.WriteString("\n")
		b.WriteString(playbook)
	}
	b.WriteString("\nPlan (verbatim):\n```\n")
	b.WriteString(strings.TrimSpace(replyText))
	b.WriteString("\n```\n")
	return b.String()
}

// postInteractionBaseURL is the public base URL used for a dispatched
// interaction's share link.
func postInteractionBaseURL() string {
	if host := strings.TrimRight(strings.TrimSpace(os.Getenv("PUBLIC_BASE_URL")), "/"); host != "" {
		return host
	}
	return "http://127.0.0.1:1984"
}
