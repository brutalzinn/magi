package brain

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	magipb "magi/gen"
	"magi/pkg/llm"
)

// openAIChatServer returns an httptest server that speaks OpenAI Chat
// Completions and records every request body it receives.
func openAIChatServer(t *testing.T, content string) (*httptest.Server, *[]map[string]any) {
	t.Helper()
	var bodies []map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/chat/completions" {
			t.Errorf("path = %q, want /v1/chat/completions", r.URL.Path)
		}
		raw, _ := io.ReadAll(r.Body)
		var body map[string]any
		if err := json.Unmarshal(raw, &body); err != nil {
			t.Errorf("bad request body: %v", err)
		}
		bodies = append(bodies, body)
		reply, _ := json.Marshal(map[string]any{
			"id":    "chatcmpl-test",
			"model": body["model"],
			"choices": []map[string]any{{
				"index":         0,
				"message":       map[string]any{"role": "assistant", "content": content},
				"finish_reason": "stop",
			}},
		})
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(reply)
	}))
	return srv, &bodies
}

// TestDeliberate_ColdStatelessRequest proves each Deliberate sends a fresh,
// single-turn request — the persona as the system message plus the current
// scenario as the only user message — and that a prior scenario never leaks
// into a later one. The brains always think cold on new input.
func TestDeliberate_ColdStatelessRequest(t *testing.T) {
	const verdict = `{"verdict":"AFFIRMATIVE","confidence":80,"answer":"ok","reasoning":"r","action":{"tool_name":""}}`
	srv, bodies := openAIChatServer(t, verdict)
	defer srv.Close()

	s := NewServer("melchior", "melchior", llm.New(llm.Config{BaseURL: srv.URL, Model: "melchior"}))

	first := "SECRET-ALPHA scenario one"
	second := "scenario two entirely different"
	for _, scenario := range []string{first, second} {
		if _, err := s.Deliberate(context.Background(), &magipb.DeliberateRequest{Scenario: scenario, Round: 1}); err != nil {
			t.Fatalf("deliberate %q: %v", scenario, err)
		}
	}

	if len(*bodies) != 2 {
		t.Fatalf("expected 2 chat completion requests, got %d", len(*bodies))
	}
	for i, body := range *bodies {
		if body["model"] != "melchior" {
			t.Fatalf("request %d: model = %v, want melchior", i, body["model"])
		}
		msgs, ok := body["messages"].([]any)
		if !ok || len(msgs) != 2 {
			t.Fatalf("request %d: want exactly 2 messages (system + user, no history), got %v", i, body["messages"])
		}
		if role := msgs[0].(map[string]any)["role"]; role != "system" {
			t.Fatalf("request %d: message[0] role = %v, want system", i, role)
		}
		if role := msgs[1].(map[string]any)["role"]; role != "user" {
			t.Fatalf("request %d: message[1] role = %v, want user", i, role)
		}
	}

	// Cold thinking: the second user turn must not carry the first scenario.
	secondMsgs := (*bodies)[1]["messages"].([]any)
	secondUser := secondMsgs[1].(map[string]any)["content"].(string)
	if !strings.Contains(secondUser, second) {
		t.Fatalf("second user turn missing its scenario: %q", secondUser)
	}
	if strings.Contains(secondUser, "SECRET-ALPHA") {
		t.Fatalf("prior interaction leaked into the next request: %q", secondUser)
	}
	systemContent := secondMsgs[0].(map[string]any)["content"].(string)
	if strings.Contains(systemContent, "SECRET-ALPHA") {
		t.Fatalf("scenario leaked into the system prompt: %q", systemContent)
	}
}

// TestDeliberate_ToolsAdvertisedInUserTurn keeps the exposed-tool surface in
// the user turn while the persona stays in the system message.
func TestDeliberate_ToolsAdvertisedInUserTurn(t *testing.T) {
	srv, bodies := openAIChatServer(t, `{"verdict":"AFFIRMATIVE","confidence":90,"answer":"ok","reasoning":"r","action":{"tool_name":"notify_user","args":{"message":"hi"}}}`)
	defer srv.Close()

	s := NewServer("casper", "casper", llm.New(llm.Config{BaseURL: srv.URL, Model: "casper"}))
	resp, err := s.Deliberate(context.Background(), &magipb.DeliberateRequest{
		Scenario: "warn the operator",
		Round:    1,
		Tools: []*magipb.ToolSpec{{
			Name:        "notify_user",
			Description: "Send a short notification message to the user.",
			SchemaJson:  `{"type":"object","properties":{"message":{"type":"string"}}}`,
		}},
	})
	if err != nil {
		t.Fatalf("deliberate: %v", err)
	}
	if resp.ProposedAction.GetToolName() != "notify_user" || resp.ProposedAction.GetArgsJson() == "" {
		t.Fatalf("proposed action = %+v", resp.ProposedAction)
	}
	userTurn := (*bodies)[0]["messages"].([]any)[1].(map[string]any)["content"].(string)
	if !strings.Contains(userTurn, "AVAILABLE TOOLS:") || !strings.Contains(userTurn, "notify_user") {
		t.Fatalf("user turn does not advertise the tool catalog:\n%s", userTurn)
	}
}
