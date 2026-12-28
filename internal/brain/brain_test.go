package brain

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	magipb "magi/gen"
	"magi/pkg/llm"
	"magi/pkg/persona"
)

func TestDeliberate_InjectsPersonaAsSystemMessage(t *testing.T) {
	cases := map[string]string{
		"melchior":  "MELCHIOR",
		"balthasar": "BALTHASAR",
		"casper":    "CASPER",
	}
	for name, marker := range cases {
		t.Run(name, func(t *testing.T) {
			srv, bodies := openAIChatServer(t, `{"verdict":"AFFIRMATIVE","confidence":70,"answer":"yes","reasoning":"ok","action":{"tool_name":""}}`)
			defer srv.Close()

			s := NewServer(name, name, llm.New(llm.Config{BaseURL: srv.URL, Model: name}))
			if _, err := s.Deliberate(context.Background(), &magipb.DeliberateRequest{Scenario: "should I act?", Round: 1}); err != nil {
				t.Fatalf("deliberate: %v", err)
			}

			msgs := (*bodies)[0]["messages"].([]any)
			system := msgs[0].(map[string]any)["content"].(string)
			if !strings.Contains(system, marker) {
				t.Fatalf("system message missing persona marker %q:\n%s", marker, system)
			}
			if !strings.Contains(system, "PROTOCOL 111") {
				t.Fatalf("system message missing Protocol 111 contract:\n%s", system)
			}
			if strings.Contains(system, "should I act?") {
				t.Fatalf("scenario leaked into the system message:\n%s", system)
			}
			user := msgs[1].(map[string]any)["content"].(string)
			if !strings.Contains(user, "should I act?") {
				t.Fatalf("user message missing the scenario:\n%s", user)
			}
		})
	}
}

func TestDeliberate_ParsesVerdictFields(t *testing.T) {
	srv, _ := openAIChatServer(t, `{"verdict":"NEGATIVE","confidence":140,"answer":" no ","reasoning":" unsafe ","action":{"tool_name":"notify_user","args":{"message":"halt"}}}`)
	defer srv.Close()

	s := NewServer("balthasar", "balthasar", llm.New(llm.Config{BaseURL: srv.URL, Model: "balthasar"}))
	resp, err := s.Deliberate(context.Background(), &magipb.DeliberateRequest{Scenario: "do something risky", Round: 1})
	if err != nil {
		t.Fatalf("deliberate: %v", err)
	}
	if resp.Brain != "balthasar" {
		t.Fatalf("brain = %q", resp.Brain)
	}
	if resp.Verdict != magipb.Verdict_NEGATIVE {
		t.Fatalf("verdict = %v, want NEGATIVE", resp.Verdict)
	}
	if resp.Confidence != 100 {
		t.Fatalf("confidence = %d, want clamped 100", resp.Confidence)
	}
	if resp.Answer != "no" || resp.Reasoning != "unsafe" {
		t.Fatalf("answer/reasoning = %q / %q", resp.Answer, resp.Reasoning)
	}
	if resp.ProposedAction.GetToolName() != "notify_user" || resp.ProposedAction.GetArgsJson() != `{"message":"halt"}` {
		t.Fatalf("proposed action = %+v", resp.ProposedAction)
	}
}

func TestDeliberate_StripsCodeFence(t *testing.T) {
	fenced := "```json\n{\"verdict\":\"AFFIRMATIVE\",\"confidence\":60,\"answer\":\"4\",\"reasoning\":\"math\",\"action\":{\"tool_name\":\"\"}}\n```"
	srv, _ := openAIChatServer(t, fenced)
	defer srv.Close()

	s := NewServer("casper", "casper", llm.New(llm.Config{BaseURL: srv.URL, Model: "casper"}))
	resp, err := s.Deliberate(context.Background(), &magipb.DeliberateRequest{Scenario: "what is 2 plus 2?", Round: 1})
	if err != nil {
		t.Fatalf("deliberate: %v", err)
	}
	if resp.Answer != "4" || resp.Verdict != magipb.Verdict_AFFIRMATIVE {
		t.Fatalf("unexpected response: %+v", resp)
	}
}

func TestDeliberate_HTTPErrorPropagates(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte(`{"error":"boom"}`))
	}))
	defer srv.Close()

	s := NewServer("melchior", "melchior", llm.New(llm.Config{BaseURL: srv.URL, Model: "melchior"}))
	resp, err := s.Deliberate(context.Background(), &magipb.DeliberateRequest{Scenario: "x", Round: 1})
	if err == nil {
		t.Fatalf("expected an error, got response %+v", resp)
	}
	if !strings.Contains(err.Error(), "melchior") || !strings.Contains(err.Error(), "500") {
		t.Fatalf("err = %v, want brain name and HTTP 500", err)
	}
}

func TestDeliberate_TimeoutErrors(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(250 * time.Millisecond)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{{"message": map[string]any{"role": "assistant", "content": "{}"}}},
		})
	}))
	defer srv.Close()

	client := llm.New(llm.Config{BaseURL: srv.URL, Model: "melchior", Timeout: 30 * time.Millisecond})
	s := NewServer("melchior", "melchior", client)
	if _, err := s.Deliberate(context.Background(), &magipb.DeliberateRequest{Scenario: "x", Round: 1}); err == nil {
		t.Fatal("expected a timeout error")
	}
}

// TestDeliberate_HotReloadsModelFromConfig proves a settings save on disk
// switches the brain's model (and reports it in Health) without a restart.
func TestDeliberate_HotReloadsModelFromConfig(t *testing.T) {
	srv, bodies := openAIChatServer(t, `{"verdict":"AFFIRMATIVE","confidence":80,"answer":"ok","reasoning":"r","action":{"tool_name":""}}`)
	defer srv.Close()

	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "magi.yaml")
	write := func(model string) {
		body := "runtime:\n  base_url: " + srv.URL + "\n  model: " + model + "\nbrains:\n  melchior:\n    grpc_addr: \"127.0.0.1:50112\"\n"
		if err := os.WriteFile(cfgPath, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		// Force a distinct mtime so the hot-reload signature changes even if the
		// rewrite happens within the same filesystem timestamp tick.
		future := time.Now().Add(time.Duration(len(model)) * time.Second)
		if err := os.Chtimes(cfgPath, future, future); err != nil {
			t.Fatal(err)
		}
	}
	write("model-a")

	s := NewServer("melchior", "model-a", llm.New(llm.Config{BaseURL: srv.URL, Model: "model-a"})).WithConfigPath(cfgPath)
	if _, err := s.Deliberate(context.Background(), &magipb.DeliberateRequest{Scenario: "x", Round: 1}); err != nil {
		t.Fatalf("first deliberate: %v", err)
	}
	if hr, err := s.Health(context.Background(), &magipb.HealthRequest{}); err != nil || hr.Model != "model-a" {
		t.Fatalf("health before reload = %+v, err=%v", hr, err)
	}

	write("model-bbb")
	if _, err := s.Deliberate(context.Background(), &magipb.DeliberateRequest{Scenario: "x", Round: 1}); err != nil {
		t.Fatalf("second deliberate: %v", err)
	}
	if len(*bodies) != 2 {
		t.Fatalf("expected 2 requests, got %d", len(*bodies))
	}
	if got := (*bodies)[0]["model"]; got != "model-a" {
		t.Fatalf("first model = %v, want model-a", got)
	}
	if got := (*bodies)[1]["model"]; got != "model-bbb" {
		t.Fatalf("second model = %v, want model-bbb (config hot reload)", got)
	}
	if hr, err := s.Health(context.Background(), &magipb.HealthRequest{}); err != nil || hr.Model != "model-bbb" {
		t.Fatalf("health after reload = %+v, err=%v", hr, err)
	}
}

func TestDeliberate_UserTurnCarriesOneTurnReminder(t *testing.T) {
	srv, bodies := openAIChatServer(t, `{"verdict":"AFFIRMATIVE","confidence":80,"answer":"ok","reasoning":"r","action":{"tool_name":""}}`)
	defer srv.Close()

	s := NewServer("melchior", "melchior", llm.New(llm.Config{BaseURL: srv.URL, Model: "melchior"}))
	if _, err := s.Deliberate(context.Background(), &magipb.DeliberateRequest{Scenario: "only this scenario", Round: 1}); err != nil {
		t.Fatalf("deliberate: %v", err)
	}
	msgs := (*bodies)[0]["messages"].([]any)
	if len(msgs) != 2 {
		t.Fatalf("want 2 messages (system + user, no history), got %d", len(msgs))
	}
	system := msgs[0].(map[string]any)["content"].(string)
	user := msgs[1].(map[string]any)["content"].(string)
	if !strings.Contains(system, persona.OneTurnRule) {
		t.Fatalf("system message missing persona.OneTurnRule:\n%s", system)
	}
	if !strings.HasPrefix(user, persona.OneTurnReminder) {
		t.Fatalf("user turn must open with persona.OneTurnReminder, got:\n%s", user)
	}
	if strings.Index(user, persona.OneTurnReminder) > strings.Index(user, "SCENARIO:") {
		t.Fatalf("reminder must come before the SCENARIO block:\n%s", user)
	}
	for _, m := range msgs {
		if role := m.(map[string]any)["role"]; role == "assistant" || role == "tool" {
			t.Fatalf("unexpected %v message in a one-turn request", role)
		}
	}
}
