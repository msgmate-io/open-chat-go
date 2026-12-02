package coordination

import "testing"

// ci#1207: one CI ticket ended up with more than twenty competing pull requests
// because every webhook delivery dispatched a fresh agent that opened its own
// PR. The dispatcher must be able to recognise the pull request that already
// develops a ticket and continue it instead.
func TestClaimedTickets(t *testing.T) {
	cases := []struct {
		name string
		body string
		want []string
	}{
		{
			name: "cross repository claim the loop writes",
			body: "Some change.\n\nCloses msgmate-io/open-chat-go-ci#1207\n",
			want: []string{"1207"},
		},
		{
			name: "bare and issue forms",
			body: "Closes #12\nFixes: ci#13\nresolves 14\n",
			want: []string{"12", "13", "14"},
		},
		{
			name: "listed claim",
			body: "- Closes msgmate-io/open-chat-go-ci#1207\n",
			want: []string{"1207"},
		},
		{
			name: "prose mention is not a claim",
			body: "This picks up the work of #1207 which was closed earlier.\n",
			want: nil,
		},
		{
			name: "keyword must be a word of its own",
			body: "closedby nonsense\nclosesx #1\n",
			want: nil,
		},
		{
			name: "duplicates collapse",
			body: "Closes #7\nCloses msgmate-io/open-chat-go-ci#7\n",
			want: []string{"7"},
		},
		{
			name: "no claim",
			body: "Just a description.\n",
			want: nil,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := ClaimedTickets(tc.body)
			if len(got) != len(tc.want) {
				t.Fatalf("ClaimedTickets(%q) = %v, want %v", tc.body, got, tc.want)
			}
			for i := range got {
				if got[i] != tc.want[i] {
					t.Fatalf("ClaimedTickets(%q) = %v, want %v", tc.body, got, tc.want)
				}
			}
		})
	}
}

func TestOpenPullRequestForTicket(t *testing.T) {
	prs := []PullRequest{
		{Number: 42, State: "closed", Body: "Closes msgmate-io/open-chat-go-ci#1207"},
		{Number: 66, State: "open", Body: "Unrelated\nCloses msgmate-io/open-chat-go-ci#1206"},
		{Number: 68, State: "open", Body: "Closes msgmate-io/open-chat-go-ci#1207"},
		{Number: 69, State: "open", Body: "Closes msgmate-io/open-chat-go-ci#1207"},
	}

	// The closed PR is ignored and the lowest open number wins, so repeated
	// dispatches converge on the same pull request.
	got, ok := OpenPullRequestForTicket("ci#1207", prs)
	if !ok || got.Number != 68 {
		t.Fatalf("OpenPullRequestForTicket = %+v, %v; want PR 68", got, ok)
	}

	if _, ok := OpenPullRequestForTicket("ci#1207", nil); ok {
		t.Fatal("no pull requests must not report an owner")
	}
	if _, ok := OpenPullRequestForTicket("", prs); ok {
		t.Fatal("an unidentified ticket must not be deduplicated")
	}
	if _, ok := OpenPullRequestForTicket("ci#1205", prs); ok {
		t.Fatal("a ticket without a pull request must not report an owner")
	}

	// An unknown state is treated as in flight: the listing is filtered by the
	// caller and reporting it as closed would spawn a duplicate.
	if _, ok := OpenPullRequestForTicket("ci#1207", []PullRequest{{Number: 70, Body: "Closes #1207"}}); !ok {
		t.Fatal("an unstated state must count as open")
	}
}
