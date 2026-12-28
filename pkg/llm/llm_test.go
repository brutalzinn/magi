package llm

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

const okBody = `{"id":"c1","model":"m","choices":[{"index":0,"message":{"role":"assistant","content":"hello"},"finish_reason":"stop"}],"usage":{"total_tokens":3}}`

func TestChat_PostsOpenAIChatCompletions(t *testing.T) {
	t.Setenv("TEST_LLM_KEY", "secret-key")

	var gotPath, gotAuth, gotSession, gotContentType string
	var gotBody map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotAuth = r.Header.Get("Authorization")
		gotSession = r.Header.Get("x-opencode-session")
		gotContentType = r.Header.Get("Content-Type")
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &gotBody)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(okBody))
	}))
	defer srv.Close()

	c := New(Config{
		BaseURL:   srv.URL,
		Model:     "gpt-test",
		APIKeyEnv: "TEST_LLM_KEY",
		Timeout:   5 * time.Second,
		Headers:   map[string]string{"x-opencode-session": "sess-1"},
	})

	resp, err := c.Chat(context.Background(), ChatRequest{Messages: []Message{
		{Role: "system", Content: "you are melchior"},
		{Role: "user", Content: "hi"},
	}})
	if err != nil {
		t.Fatalf("Chat: %v", err)
	}
	if resp.Content() != "hello" {
		t.Fatalf("content = %q, want hello", resp.Content())
	}
	if gotPath != "/v1/chat/completions" {
		t.Fatalf("path = %q, want /v1/chat/completions", gotPath)
	}
	if gotAuth != "Bearer secret-key" {
		t.Fatalf("Authorization = %q", gotAuth)
	}
	if gotSession != "sess-1" {
		t.Fatalf("x-opencode-session = %q", gotSession)
	}
	if gotContentType != "application/json" {
		t.Fatalf("Content-Type = %q", gotContentType)
	}
	if gotBody["model"] != "gpt-test" {
		t.Fatalf("model = %v", gotBody["model"])
	}
	msgs, _ := gotBody["messages"].([]any)
	if len(msgs) != 2 {
		t.Fatalf("messages = %v, want 2", gotBody["messages"])
	}
	if msgs[0].(map[string]any)["role"] != "system" || msgs[1].(map[string]any)["role"] != "user" {
		t.Fatalf("roles = %v", msgs)
	}
}

func TestEndpoint_BaseURLWithOrWithoutV1(t *testing.T) {
	cases := map[string]string{
		"http://localhost:11434":       "http://localhost:11434/v1/chat/completions",
		"http://localhost:11434/":      "http://localhost:11434/v1/chat/completions",
		"http://localhost:11434/v1":    "http://localhost:11434/v1/chat/completions",
		"http://localhost:11434/v1/":   "http://localhost:11434/v1/chat/completions",
		"https://api.example.test/api": "https://api.example.test/api/v1/chat/completions",
	}
	for base, want := range cases {
		if got := New(Config{BaseURL: base, Model: "m"}).Endpoint(); got != want {
			t.Errorf("Endpoint(%q) = %q, want %q", base, got, want)
		}
	}
}

func TestChat_NoAPIKeySendsNoAuthorization(t *testing.T) {
	var authHeader string
	var hasAuth bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		authHeader = r.Header.Get("Authorization")
		_, hasAuth = r.Header["Authorization"]
		_, _ = w.Write([]byte(okBody))
	}))
	defer srv.Close()

	c := New(Config{BaseURL: srv.URL, Model: "m"})
	if _, err := c.Chat(context.Background(), ChatRequest{Messages: []Message{{Role: "user", Content: "hi"}}}); err != nil {
		t.Fatalf("Chat: %v", err)
	}
	if hasAuth || authHeader != "" {
		t.Fatalf("Authorization sent without api_key_env: %q", authHeader)
	}
}

func TestChat_MissingAPIKeyEnvFailsBeforeRequest(t *testing.T) {
	hit := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { hit = true }))
	defer srv.Close()

	t.Setenv("EMPTY_LLM_KEY", "")
	c := New(Config{BaseURL: srv.URL, Model: "m", APIKeyEnv: "EMPTY_LLM_KEY"})
	_, err := c.Chat(context.Background(), ChatRequest{Messages: []Message{{Role: "user", Content: "hi"}}})
	if err == nil || !strings.Contains(err.Error(), "EMPTY_LLM_KEY") {
		t.Fatalf("err = %v, want missing api_key_env error", err)
	}
	if hit {
		t.Fatal("request was sent despite missing api key")
	}
}

func TestChat_HTTPErrorIncludesStatusAndBody(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte(`{"error":{"message":"upstream exploded"}}`))
	}))
	defer srv.Close()

	c := New(Config{BaseURL: srv.URL, Model: "m"})
	_, err := c.Chat(context.Background(), ChatRequest{Messages: []Message{{Role: "user", Content: "hi"}}})
	if err == nil {
		t.Fatal("expected an error for HTTP 500")
	}
	if !strings.Contains(err.Error(), "500") || !strings.Contains(err.Error(), "upstream exploded") {
		t.Fatalf("err = %v, want status 500 and response body", err)
	}
}

func TestChat_TimeoutFails(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(300 * time.Millisecond)
		_, _ = w.Write([]byte(okBody))
	}))
	defer srv.Close()

	c := New(Config{BaseURL: srv.URL, Model: "m", Timeout: 40 * time.Millisecond})
	start := time.Now()
	_, err := c.Chat(context.Background(), ChatRequest{Messages: []Message{{Role: "user", Content: "hi"}}})
	if err == nil {
		t.Fatal("expected a timeout error")
	}
	if time.Since(start) > 250*time.Millisecond {
		t.Fatalf("Chat waited %v, want timeout around 40ms", time.Since(start))
	}
}

func TestChat_NoChoicesFails(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"choices":[]}`))
	}))
	defer srv.Close()

	c := New(Config{BaseURL: srv.URL, Model: "m"})
	_, err := c.Chat(context.Background(), ChatRequest{Messages: []Message{{Role: "user", Content: "hi"}}})
	if err == nil || !strings.Contains(err.Error(), "no choices") {
		t.Fatalf("err = %v, want no-choices error", err)
	}
}

func TestChat_RequestModelOverridesClientDefault(t *testing.T) {
	var gotModel string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &body)
		gotModel, _ = body["model"].(string)
		_, _ = w.Write([]byte(okBody))
	}))
	defer srv.Close()

	c := New(Config{BaseURL: srv.URL, Model: "default-model"})
	if _, err := c.Chat(context.Background(), ChatRequest{Model: "per-request-model", Messages: []Message{{Role: "user", Content: "hi"}}}); err != nil {
		t.Fatalf("Chat: %v", err)
	}
	if gotModel != "per-request-model" {
		t.Fatalf("model = %q, want per-request-model", gotModel)
	}
}
