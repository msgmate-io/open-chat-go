// Reading the forge merge state over the forge REST API (ci#1207).
//
// ReadForgeState decides, ForgeMergeStateFromPull adapts; this file is the part
// that actually asks git.msgmate.io, so the automatic development loop can
// evaluate a pull request that lives on the forge at all. Two GETs are enough:
//
//	GET {api}/repos/{owner}/{repo}/pulls/{n}                 -> mergeable, draft, base.ref, head.sha
//	GET {api}/repos/{owner}/{repo}/commits/{sha}/statuses     -> [{status, context}, ...]
//
// Which host is asked, and how the request is authenticated, is *not* decided
// here: that is `backend/forgehost`, the single forge resolver the loop uses
// everywhere else (ci#1207). This file only adds the two reads, so there is
// exactly one place that knows the API base (`forgehost.Forge.APIBase`), the
// Accept media type (`Forge.AcceptHeader`) and the Authorization spelling
// (`Forge.AuthHeader`) of a forge.
//
// Nothing here retries, caches or polls: the caller decides when to look, and a
// failure is returned as an error so an unreachable forge reads as "no evidence"
// instead of as a green light. The token is only ever set as a request header:
// it is never put in a URL, never logged and never echoed in an error.
package devloop

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"strings"
	"time"

	"backend/forgehost"
)

// ForgeClient reads merge state from the forge resolved by `backend/forgehost`.
type ForgeClient struct {
	// Forge is the resolved forge. Its APIBase is the REST base, its provider
	// selects the Accept and Authorization spellings.
	Forge forgehost.Forge
	// Token is forwarded as the forge's Authorization header when non-empty. It
	// is never logged and never part of an error.
	Token string
	// HTTP is the client to use; nil means a 15s-timeout default.
	HTTP *http.Client
}

// NewForgeClientFromEnv builds a client for the forge the loop works on, with
// the token from forgehost.EnvToken. An unset token is allowed: a public
// repository can be read anonymously, a private one will simply answer 404/401
// and the caller sees an error (never a green light).
//
// The forge is resolved by forgehost, i.e. an explicit OPEN_CHAT_GIT_*
// configuration wins; without one it is the forge that hosts the loop's own
// repository (DefaultForgeRepoURL, git.msgmate.io), not public GitHub. A
// GitHub-shaped default would make the forge read point at the mirror host that
// has no forge state at all.
func NewForgeClientFromEnv() *ForgeClient {
	return &ForgeClient{
		Forge: ForgeForLoop(),
		Token: forgeTokenFromEnv(),
	}
}

// ForgeTokenEnvAlias is the token variable the deployment scripts and the server
// already use (development/scripts/forge_pr_create.sh,
// backend/integrationsettings). It is only a *name* alias: the value is handled
// exactly like forgehost.EnvToken, and forgehost.EnvToken wins when both are set.
const ForgeTokenEnvAlias = "OPEN_CHAT_FORGE_TOKEN"

// forgeTokenFromEnv reads the forge token, preferring the shared resolver's
// variable so the loop and the forge resolver cannot disagree about it.
func forgeTokenFromEnv() string {
	if token := strings.TrimSpace(os.Getenv(forgehost.EnvToken)); token != "" {
		return token
	}
	return strings.TrimSpace(os.Getenv(ForgeTokenEnvAlias))
}

// ForgeForLoop resolves the forge the loop reads merge state from: the
// configured forge (forgehost.Default, driven by the OPEN_CHAT_GIT_* variables)
// when one is configured, else the forge that hosts DefaultForgeRepoURL.
//
// Both paths go through backend/forgehost, so this package never re-derives an
// API base, an Accept media type or an Authorization spelling of its own.
func ForgeForLoop() forgehost.Forge {
	if forgeConfigured() {
		return forgehost.Default()
	}
	if forge, ok := forgehost.ForURL(DefaultForgeRepoURL); ok {
		return forge
	}
	// Nothing recognisable: keep forgehost's own default rather than inventing a
	// base here. The caller still fails closed, because a reading is only ever
	// green with evidence.
	return forgehost.Default()
}

// forgeConfigured reports whether an explicit forge configuration is present.
func forgeConfigured() bool {
	for _, key := range []string{forgehost.EnvProvider, forgehost.EnvAPIBase, forgehost.EnvWebBase} {
		if strings.TrimSpace(os.Getenv(key)) != "" {
			return true
		}
	}
	return false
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

// apiBase is the REST base of the resolved forge, without a trailing slash.
func (c *ForgeClient) apiBase() string {
	return strings.TrimRight(strings.TrimSpace(c.Forge.APIBase), "/")
}

// FetchForgeMergeState reads the evidence for one pull request. A missing
// `mergeable` field is treated as "not mergeable" rather than as green: absent
// evidence must never authorise a merge.
func (c *ForgeClient) FetchForgeMergeState(owner, repo string, number int) (ForgeMergeState, error) {
	if owner == "" || repo == "" || number <= 0 {
		return ForgeMergeState{}, fmt.Errorf("devloop: forge merge state needs owner, repo and a positive pull number")
	}
	slug := strings.Trim(owner, "/") + "/" + strings.Trim(repo, "/")
	pullURL := c.Forge.PullsEndpoint(slug, number)
	base := c.apiBase()
	if pullURL == "" || base == "" {
		// No resolved forge, no reading: fail closed instead of inventing a URL.
		return ForgeMergeState{}, fmt.Errorf("devloop: no forge API base for %s", slug)
	}

	var pull forgePullPayload
	if err := c.getJSON(pullURL, &pull); err != nil {
		return ForgeMergeState{}, fmt.Errorf("devloop: read forge pull %s#%d: %w", slug, number, err)
	}
	if pull.Head.SHA == "" {
		return ForgeMergeState{}, fmt.Errorf("devloop: forge pull %s#%d carries no head sha", slug, number)
	}

	var statuses []forgeStatusPayload
	statusURL := base + "/repos/" + slug + "/commits/" + pull.Head.SHA + "/statuses"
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
	req.Header.Set("Accept", c.Forge.AcceptHeader())
	if header := c.Forge.AuthHeader(c.Token); header != "" {
		// Only the header carries the token; it never reaches a URL or an error.
		req.Header.Set("Authorization", header)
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
