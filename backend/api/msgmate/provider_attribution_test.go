package msgmate

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
)

// ci#1672: outbound provider requests identify the harness to OpenRouter so its
// usage dashboard attributes the spend to "Open-Chat-Go (Msgmate.io)" instead of
// "Unknown". Every other backend must stay untouched.
func TestStreamChatCompletionSendsHarnessAttribution(t *testing.T) {
	cases := []struct {
		name            string
		backend         string
		wantReferer     string
		wantTitle       string
		wantNoAttribHdr bool
	}{
		{name: "openrouter is attributed", backend: "openrouter", wantReferer: "https://msgmate.io", wantTitle: "Open-Chat-Go (Msgmate.io)"},
		{name: "openai stays untouched", backend: "openai", wantNoAttribHdr: true},
		{name: "litellm stays untouched", backend: "litellm", wantNoAttribHdr: true},
		{name: "anthropic stays untouched", backend: "anthropic", wantNoAttribHdr: true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var mu sync.Mutex
			var gotHeaders http.Header
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				mu.Lock()
				gotHeaders = r.Header.Clone()
				mu.Unlock()
				w.Header().Set("Content-Type", "text/event-stream")
				w.WriteHeader(http.StatusOK)
				_, _ = io.WriteString(w, `data: {"choices":[{"index":0,"delta":{"content":"ok"}}]}`+"\n\n")
				_, _ = io.WriteString(w, "data: [DONE]\n\n")
			}))
			defer server.Close()

			chunks, usage, toolCalls, errs := streamChatCompletion(
				context.Background(),
				server.URL, "some-model", tc.backend, 4, 3,
				[]map[string]interface{}{{"role": "user", "content": "hi"}},
				nil, map[string]Tool{}, "test-key", nil, nil, nil, SamplingParams{}, ProviderRetryOptions{},
				providerRequestMeta{ChatUUID: "chat-attribution"},
			)

			go func() {
				for range chunks {
				}
			}()
			for range usage {
			}
			for range toolCalls {
			}
			if err := <-errs; err != nil {
				t.Fatalf("unexpected stream error: %v", err)
			}

			mu.Lock()
			headers := gotHeaders
			mu.Unlock()
			if headers == nil {
				t.Fatalf("provider received no request")
			}

			if tc.wantNoAttribHdr {
				if got := headers.Get("HTTP-Referer"); got != "" {
					t.Fatalf("%s request must not carry HTTP-Referer, got %q", tc.backend, got)
				}
				if got := headers.Get("X-OpenRouter-Title"); got != "" {
					t.Fatalf("%s request must not carry X-OpenRouter-Title, got %q", tc.backend, got)
				}
				if got := headers.Get("X-Title"); got != "" {
					t.Fatalf("%s request must not carry X-Title, got %q", tc.backend, got)
				}
				return
			}

			if got := headers.Get("HTTP-Referer"); got != tc.wantReferer {
				t.Fatalf("HTTP-Referer = %q, want %q", got, tc.wantReferer)
			}
			if got := headers.Get("X-OpenRouter-Title"); got != tc.wantTitle {
				t.Fatalf("X-OpenRouter-Title = %q, want %q", got, tc.wantTitle)
			}
		})
	}
}
