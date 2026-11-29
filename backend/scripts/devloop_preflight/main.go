// Command devloop_preflight is the operator check of the automatic development
// loop for one repository and one tracker ticket (ci#1207).
//
// It answers the question the deployment kept getting wrong: "will the loop
// actually be able to read this ticket and write the pull request back, on the
// forge that serves this repository?" - and when the answer is no, it names the
// setting that has to change.
//
// The report is data-only. It prints the resolved forge, REST base, request
// headers and the *name* of the credential environment variable that is set -
// never a token, kubeconfig or user data.
//
// Usage:
//
//	go run ./backend/scripts/devloop_preflight --repo=open-chat/open-chat-go \
//	    --ticket=msgmate-io/open-chat-go-ci#1207
//	go run ./backend/scripts/devloop_preflight ... --format=json
//	go run ./backend/scripts/devloop_preflight ... --check      # non-zero on a defect
//	go run ./backend/scripts/devloop_preflight ... --probe      # also GET the ticket
//
// Without --probe the command performs no network call, so it is safe to run
// anywhere, including inside the server and in a scratch sandbox. --probe adds
// one unauthenticated-or-authenticated GET of the ticket endpoint and reports
// only the HTTP status, which is what distinguishes "configured" from "the forge
// accepts the credential".
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"net/http"
	"os"
	"strings"
	"time"

	"backend/devloop"
	"backend/githublinks"
	"backend/ticketcontinuity"
)

func main() {
	repo := flag.String("repo", "", "repository slug or URL the loop works on (e.g. open-chat/open-chat-go)")
	ticket := flag.String("ticket", "", "tracker ticket: owner/repo#123 or its issue URL on either forge")
	format := flag.String("format", "markdown", "output format: markdown or json")
	check := flag.Bool("check", false, "exit non-zero when a check blocks the loop")
	probe := flag.Bool("probe", false, "also issue one GET of the ticket endpoint and report the HTTP status")
	flag.Usage = func() {
		fmt.Fprintf(flag.CommandLine.Output(),
			"usage: %s --repo=<slug> [--ticket=<ref>] [--format=markdown|json] [--check] [--probe]\n", os.Args[0])
		flag.PrintDefaults()
	}
	flag.Parse()

	if strings.TrimSpace(*repo) == "" {
		fmt.Fprintln(os.Stderr, "devloop_preflight: --repo is required")
		os.Exit(2)
	}

	report := devloop.LoopPreflight(*repo, *ticket)

	if *probe {
		report.Checks = append(report.Checks, probeTicket(report.Ticket))
	}

	switch *format {
	case "json":
		payload := struct {
			devloop.PreflightReport
			Blocking []devloop.PreflightCheck `json:"blocking"`
		}{PreflightReport: report, Blocking: report.Defects()}
		encoder := json.NewEncoder(os.Stdout)
		encoder.SetIndent("", "  ")
		if err := encoder.Encode(payload); err != nil {
			fmt.Fprintf(os.Stderr, "devloop_preflight: %v\n", err)
			os.Exit(1)
		}
	default:
		fmt.Print(report.Markdown())
	}

	if *check && !report.OK() {
		fmt.Fprintf(os.Stderr, "\ndevloop_preflight: %d check(s) block the automatic development loop\n", len(report.Defects()))
		os.Exit(1)
	}
}

// probeTicket asks the forge that serves the tracker whether the ticket is
// readable with the resolved credential. Only the HTTP status is reported: a
// 200 means the credential and the routing agree, 401/403 means the credential is
// wrong for that host, 404 means the routing points at the wrong forge or the
// ticket number does not exist.
func probeTicket(ticket string) devloop.PreflightCheck {
	ref, ok := ticketRef(ticket)
	if !ok {
		return devloop.PreflightCheck{
			Name:   "ticket probe",
			OK:     false,
			Detail: "no usable ticket reference to probe",
			Fix:    "pass owner/repo#123 or an issue URL",
		}
	}
	endpoint := fmt.Sprintf("%s/repos/%s/%s/issues/%d",
		strings.TrimRight(githublinks.APIBaseForRepo(ref.String()), "/"), ref.Owner, ref.Repo, ref.Number)

	request, err := http.NewRequest(http.MethodGet, endpoint, nil)
	if err != nil {
		return devloop.PreflightCheck{Name: "ticket probe", OK: false, Detail: err.Error(), Fix: "check the REST base"}
	}
	request.Header.Set("Accept", githublinks.AcceptHeaderForEndpoint(endpoint))
	if token, envName := githublinks.TokenForRepo(ref.String()); token != "" {
		request.Header.Set("Authorization", githublinks.AuthorizationHeaderForEndpoint(endpoint, token))
		// envName is intentionally not echoed with the value; the report already
		// names the variable.
		_ = envName
	}

	client := &http.Client{Timeout: 20 * time.Second}
	response, err := client.Do(request)
	if err != nil {
		return devloop.PreflightCheck{
			Name:   "ticket probe",
			OK:     false,
			Detail: fmt.Sprintf("GET %s failed: %v", endpoint, err),
			Fix:    "the sandbox/host needs egress to the forge host",
		}
	}
	defer response.Body.Close()

	check := devloop.PreflightCheck{
		Name:   "ticket probe",
		OK:     response.StatusCode == http.StatusOK,
		Detail: fmt.Sprintf("GET %s -> %d", endpoint, response.StatusCode),
	}
	switch response.StatusCode {
	case http.StatusOK:
	case http.StatusUnauthorized, http.StatusForbidden:
		check.Fix = "the forge rejected the credential: set the token variable this forge expects (a github.com PAT is refused on git.msgmate.io)"
	case http.StatusNotFound:
		// A private tracker answers 404 - not 401 - to a request that carries no
		// credential, so an unset token looks exactly like a wrong forge here.
		check.Fix = "the forge has no such ticket for this caller: the routing may point at the wrong forge, or the tracker is private and the probe carried no credential (set the token variable for this forge first)"
	case http.StatusTooManyRequests:
		check.Fix = "the forge rate-limited the probe; retry later"
	default:
		check.Fix = "unexpected status from the forge REST API; compare the REST base with the deployment config"
	}
	return check
}

// ticketRef resolves the compact or URL form of a ticket reference.
func ticketRef(ticket string) (ticketcontinuity.Ref, bool) {
	raw := strings.TrimSpace(ticket)
	if raw == "" {
		return ticketcontinuity.Ref{}, false
	}
	if strings.Contains(raw, "://") {
		return ticketcontinuity.RefFromIssueURL(raw)
	}
	slug, number, found := strings.Cut(raw, "#")
	if !found {
		return ticketcontinuity.Ref{}, false
	}
	var parsed int
	if _, err := fmt.Sscanf(strings.TrimSpace(number), "%d", &parsed); err != nil || parsed <= 0 {
		return ticketcontinuity.Ref{}, false
	}
	owner, repo, found := strings.Cut(strings.Trim(strings.TrimSpace(slug), "/"), "/")
	if !found || owner == "" || repo == "" {
		return ticketcontinuity.Ref{}, false
	}
	ref := ticketcontinuity.Ref{Owner: owner, Repo: repo, Number: parsed}
	return ref, ref.Valid()
}
