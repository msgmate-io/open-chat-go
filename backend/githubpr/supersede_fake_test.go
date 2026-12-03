package githubpr

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

// fakePull is one pull request served by fakeGitHub.
type fakePull struct {
	number         int
	title          string
	body           string
	openedAt       string
	files          []string
	filesStatus    int
	comments       []string
	commentsStatus int
	labels         []string
}

// fakeGitHub is an httptest-backed stand-in for the handful of GitHub REST
// routes the sweep uses. It records close attempts, comments, label writes and
// any ref deletion so the tests can assert the guard's real effects.
type fakeGitHub struct {
	t      *testing.T
	server *httptest.Server

	mu                sync.Mutex
	pulls             map[int]*fakePull
	comments          map[int][]string
	labels            map[int][]string
	closed            map[int]bool
	closeTries        int
	closeAttemptedIDs map[int]int
	closedFirstAt     map[int]int // comment count when the close arrived
	commentSeq        int
	deletedRefs       []string
	baseCapture       *string
}

func newFakeGitHub(t *testing.T, pulls ...fakePull) *fakeGitHub {
	t.Helper()
	fake := &fakeGitHub{
		t:                 t,
		pulls:             map[int]*fakePull{},
		comments:          map[int][]string{},
		labels:            map[int][]string{},
		closed:            map[int]bool{},
		closeAttemptedIDs: map[int]int{},
		closedFirstAt:     map[int]int{},
	}
	for _, pull := range pulls {
		copied := pull
		if copied.body == "" {
			copied.body = "Closes msgmate-io/open-chat-go-ci#1207"
		}
		if copied.filesStatus == 0 {
			copied.filesStatus = http.StatusOK
		}
		fake.pulls[copied.number] = &copied
		fake.comments[copied.number] = append([]string{}, pull.comments...)
		fake.labels[copied.number] = append([]string{}, pull.labels...)
	}
	fake.server = httptest.NewServer(http.HandlerFunc(fake.handle))
	t.Cleanup(fake.server.Close)
	return fake
}

func (f *fakeGitHub) client(t *testing.T) *Client {
	t.Helper()
	return &Client{BaseURL: f.server.URL, Token: "test-token", DefaultRepo: "owner/repo", HTTPClient: f.server.Client()}
}

func (f *fakeGitHub) handle(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()

	path := r.URL.Path
	switch {
	case r.Method == http.MethodGet && path == "/repos/owner/repo/pulls":
		if f.baseCapture != nil {
			*f.baseCapture = r.URL.Query().Get("base")
		}
		pulls := make([]map[string]any, 0, len(f.pulls))
		for _, pull := range f.pulls {
			if f.closed[pull.number] {
				continue
			}
			labels := make([]map[string]string, 0, len(f.labels[pull.number]))
			for _, label := range f.labels[pull.number] {
				labels = append(labels, map[string]string{"name": label})
			}
			pulls = append(pulls, map[string]any{
				"number":     pull.number,
				"title":      pull.title,
				"body":       pull.body,
				"state":      "open",
				"created_at": pull.openedAt,
				"user":       map[string]string{"login": "cur1ousdude"},
				"labels":     labels,
			})
		}
		writeFakeJSON(w, http.StatusOK, pulls)
		return
	case r.Method == http.MethodGet && strings.HasSuffix(path, "/files"):
		number := numberFromPath(path, "/repos/owner/repo/pulls/", "/files")
		pull, ok := f.pulls[number]
		if !ok {
			writeFakeJSON(w, http.StatusNotFound, map[string]string{"message": "Not Found"})
			return
		}
		if pull.filesStatus != http.StatusOK {
			writeFakeJSON(w, pull.filesStatus, map[string]string{"message": "boom"})
			return
		}
		files := make([]map[string]string, 0, len(pull.files))
		for _, name := range pull.files {
			files = append(files, map[string]string{"filename": name, "status": "modified"})
		}
		writeFakeJSON(w, http.StatusOK, files)
		return
	case r.Method == http.MethodGet && strings.HasSuffix(path, "/comments"):
		number := numberFromPath(path, "/repos/owner/repo/issues/", "/comments")
		pull, ok := f.pulls[number]
		if !ok {
			writeFakeJSON(w, http.StatusNotFound, map[string]string{"message": "Not Found"})
			return
		}
		if pull.commentsStatus != 0 && pull.commentsStatus != http.StatusOK {
			writeFakeJSON(w, pull.commentsStatus, map[string]string{"message": "boom"})
			return
		}
		bodies := make([]map[string]string, 0, len(f.comments[number]))
		for _, body := range f.comments[number] {
			bodies = append(bodies, map[string]string{"body": body})
		}
		writeFakeJSON(w, http.StatusOK, bodies)
		return
	case r.Method == http.MethodPost && strings.HasSuffix(path, "/comments"):
		number := numberFromPath(path, "/repos/owner/repo/issues/", "/comments")
		var payload struct {
			Body string `json:"body"`
		}
		_ = json.NewDecoder(r.Body).Decode(&payload)
		f.comments[number] = append(f.comments[number], payload.Body)
		f.commentSeq++
		writeFakeJSON(w, http.StatusCreated, map[string]any{"id": f.commentSeq, "body": payload.Body})
		return
	case r.Method == http.MethodPost && strings.HasSuffix(path, "/labels"):
		number := numberFromPath(path, "/repos/owner/repo/issues/", "/labels")
		var payload struct {
			Labels []string `json:"labels"`
		}
		_ = json.NewDecoder(r.Body).Decode(&payload)
		f.labels[number] = append(f.labels[number], payload.Labels...)
		writeFakeJSON(w, http.StatusOK, []map[string]string{{"name": payload.Labels[0]}})
		return
	case r.Method == http.MethodPatch && strings.HasPrefix(path, "/repos/owner/repo/pulls/"):
		number := numberFromPath(path, "/repos/owner/repo/pulls/", "")
		f.closeTries++
		f.closeAttemptedIDs[number]++
		f.closed[number] = true
		f.closedFirstAt[number] = f.commentSeq
		writeFakeJSON(w, http.StatusOK, map[string]any{"number": number, "state": "closed"})
		return
	case r.Method == http.MethodDelete && strings.Contains(path, "/git/refs/"):
		f.deletedRefs = append(f.deletedRefs, path)
		w.WriteHeader(http.StatusNoContent)
		return
	}
	f.t.Logf("fakeGitHub: no route for %s %s", r.Method, path)
	writeFakeJSON(w, http.StatusNotFound, map[string]string{"message": "no route"})
}

func (f *fakeGitHub) closeAttempts(number int) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.closeAttemptedIDs[number]
}

func (f *fakeGitHub) commentCount(number int) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.comments[number])
}

// closedAfterComment reports whether the close of number arrived after at least
// one comment was posted on it.
func (f *fakeGitHub) closedAfterComment(number int) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.closedFirstAt[number] > 0
}

func (f *fakeGitHub) hasLabel(number int, label string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, existing := range f.labels[number] {
		if existing == label {
			return true
		}
	}
	return false
}

func numberFromPath(path, prefix, suffix string) int {
	trimmed := strings.TrimPrefix(path, prefix)
	if suffix != "" {
		trimmed = strings.TrimSuffix(trimmed, suffix)
	}
	var number int
	_, _ = fmt.Sscanf(trimmed, "%d", &number)
	return number
}

func writeFakeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}
