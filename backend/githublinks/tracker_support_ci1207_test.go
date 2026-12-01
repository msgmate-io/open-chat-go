package githublinks

import "testing"

// TestIsGitHubAPIBase pins the tracker classification the post-interaction hooks
// rely on (ci#1207): only api.github.com (and the empty default) is GitHub; the
// self-hosted Forgejo tracker and a local test override are spoken to as plain
// JSON APIs.
func TestIsGitHubAPIBase(t *testing.T) {
	cases := []struct {
		base string
		want bool
	}{
		{"", true},
		{"https://api.github.com", true},
		{"https://api.github.com/", true},
		{"https://git.msgmate.io/api/v1", false},
		{"https://git.msgmate.io/api/v1/", false},
		{"http://127.0.0.1:9/api/v1", false},
	}
	for _, tc := range cases {
		if got := IsGitHubAPIBase(tc.base); got != tc.want {
			t.Fatalf("IsGitHubAPIBase(%q) = %v, want %v", tc.base, got, tc.want)
		}
	}
}
