// Reading the forge merge state over the forge REST API (ci#1207).
//
// ReadForgeState decides, ForgeMergeStateFromPull adapts; this file is the part
// that actually asks git.msgmate.io, so the automatic development loop can
// evaluate a pull request that lives on the forge at all. Two GETs are enough:
//
//	GET {base}/repos/{owner}/{repo}/pulls/{n}                 -> mergeable, draft, base.ref, head.sha
//	GET {base}/repos/{owner}/{repo}/commits/{sha}/statuses     -> [{status, context}, ...]
//
// Nothing here retries, caches or polls: the caller decides when to look, and a
// failure is returned as an error so an unreachable forge reads as "no evidence"
// instead of as a green light.
package devloop

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"strings"
	"time"
)

const (
	// ForgeAPIBaseEnv overrides the forge REST API base (a self-hosted
	// deployment can pin its own instance; tests point it at a local server).
	ForgeAPIBaseEnv = "OPEN_CHAT_FORGE_API_BASE"
	// ForgeTokenEnv carries the forge token. It is only ever sent in the
	// Authorization header, never logged and never part of an error.
	ForgeTokenEnv = "OPEN_CHAT_FORGE_TOKEN"
	// DefaultForgeAPIBase is the forge that hosts open-chat-go-ci.
	DefaultForgeAPIBase = "https://git.msgmate.io/api/v1"
	// ForgePRRepoOwner/ForgePRRepoName name the repository the development
	// loop opens pull requests against on the forge.
	ForgePRRepoOwner = "open-chat"
	ForgePRRepoName  = "open-chat-go"
)

// ForgeClient reads merge state from a Forgejo-compatible forge.
type ForgeClient struct {
	// BaseURL is the versioned API base, eg https://git.msgmate.io/api/v1.
	BaseURL string
	// Token is sent as "Authorization: token <token>" when non-empty.
	Token string
	// HTTP is the client to use; nil means a 15s-timeout default.
	HTTP *http.Client
}

// NewForgeClientFromEnv builds a client from the environment, falling back to
// the public forge API base. An unset token is allowed: a public repository can
// be read anonymously, a private one will simply answer 404/401 and the caller
// sees an error (never a green light).
func NewForgeClientFromEnv() *ForgeClient {
	base := strings.TrimSpace(os.Getenv(ForgeAPIBaseEnv))
	if base == "" {
		base = DefaultForgeAPIBase
	}
	return &ForgeClient{
		BaseURL: strings.TrimRight(base, "/"),
		Token:   strings.TrimSpace(os.Getenv(ForgeTokenEnv)),
	}
}

type forgePullPayload struct {
	Mergeable *bool `json:"mergeable"`
	Draft     bool  `json:"draft"`
	Base      struct {
		Ref string `json:"ref"`
	} `json:"base"`
	Head struct {
		SHA string `json:"sha"`
	} `json:"head"`
}

type forgeStatusPayload struct {
	Status  string `json:"status"`
	Context string `json:"context"`
}

// FetchForgeMergeState reads the evidence for one pull request. A missing
// `mergeable` field is treated as "not mergeable" rather than as green: absent
// evidence must never authorise a merge.
func (c *ForgeClient) FetchForgeMergeState(owner, repo string, number int) (ForgeMergeState, error) {
	if owner == "" || repo == "" || number <= 0 {
		return ForgeMergeState{}, fmt.Errorf("devloop: forge merge state needs owner, repo and a positive pull number")
	}
	base := strings.TrimRight(c.BaseURL, "/")
	if base == "" {
		base = DefaultForgeAPIBase
	}

	var pull forgePullPayload
	pullURL := fmt.Sprintf("%s/repos/%s/%s/pulls/%d", base, owner, repo, number)
	if err := c.getJSON(pullURL, &pull); err != nil {
		return ForgeMergeState{}, fmt.Errorf("devloop: read forge pull %s/%s#%d: %w", owner, repo, number, err)
	}
	if pull.Head.SHA == "" {
		return ForgeMergeState{}, fmt.Errorf("devloop: forge pull %s/%s#%d carries no head sha", owner, repo, number)
	}

	var statuses []forgeStatusPayload
	statusURL := fmt.Sprintf("%s/repos/%s/%s/commits/%s/statuses", base, owner, repo, pull.Head.SHA)
	if err := c.getJSON(statusURL, &statuses); err != nil {
		return ForgeMergeState{}, fmt.Errorf("devloop: read forge statuses for %s: %w", pull.Head.SHA, err)
	}

	converted := make([]ForgeStatus, 0, len(statuses))
	for _, status := range statuses {
		converted = append(converted, ForgeStatus{Context: status.Context, Status: status.Status})
	}
	mergeable := pull.Mergeable != nil && *pull.Mergeable
	return ForgeMergeStateFromPull(mergeable, pull.Draft, pull.Base.Ref, converted), nil
}

// FetchForgeReading reads the evidence and interprets it with this signal's
// rules, so a caller needs exactly one call: reading, and whether to merge.
func (c *ForgeClient) FetchForgeReading(sig MergeSignal, owner, repo string, number int) (RollupReading, error) {
	state, err := c.FetchForgeMergeState(owner, repo, number)
	if err != nil {
		return RollupUnevaluable, err
	}
	return sig.ReadForgeState(state), nil
}

func (c *ForgeClient) getJSON(url string, out interface{}) error {
	client := c.HTTP
	if client == nil {
		client = &http.Client{Timeout: 15 * time.Second}
	}
	req, err := http.NewRequest(http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/json")
	if c.Token != "" {
		req.Header.Set("Authorization", "token "+c.Token)
	}
	resp, err := client.Do(req)
	if err != nil {
		// The error from net/http never contains the Authorization header.
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("forge answered %s", resp.Status)
	}
	return json.NewDecoder(resp.Body).Decode(out)
}
