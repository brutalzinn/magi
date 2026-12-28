package consensus_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	magipb "magi/gen"
	"magi/internal/brain"
	"magi/internal/consensus"
	"magi/pkg/config"
	"magi/pkg/llm"
	"magi/pkg/persona"
	"magi/pkg/tools"
)

// directBrain exposes an in-process brain.Server as a consensus.BrainClient,
// so these tests exercise the real stack (Orchestrator -> brain -> HTTP mock
// /v1/chat/completions) without gRPC.
type directBrain struct {
	name string
	srv  *brain.Server
}

func (d *directBrain) Name() string { return d.name }

func (d *directBrain) Deliberate(ctx context.Context, req *magipb.DeliberateRequest) (*magipb.DeliberateResponse, error) {
	return d.srv.Deliberate(ctx, req)
}

type verdictSpec struct {
	Verdict    string
	Confidence int
	Answer     string
	Reasoning  string
	ToolName   string
	Args       map[string]any
	Delay      time.Duration
	StatusCode int
}

// mockChatServer answers POST /v1/chat/completions with a verdict JSON content,
// or with a non-2xx status when StatusCode is set.
func mockChatServer(t *testing.T, spec verdictSpec) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/chat/completions" {
			t.Errorf("path = %q, want /v1/chat/completions", r.URL.Path)
		}
		if spec.Delay > 0 {
			time.Sleep(spec.Delay)
		}
		if spec.StatusCode != 0 {
			w.WriteHeader(spec.StatusCode)
			_, _ = w.Write([]byte(`{"error":"mock failure"}`))
			return
		}
		args := spec.Args
		if args == nil {
			args = map[string]any{}
		}
		content, _ := json.Marshal(map[string]any{
			"verdict":    spec.Verdict,
			"confidence": spec.Confidence,
			"answer":     spec.Answer,
			"reasoning":  spec.Reasoning,
			"action":     map[string]any{"tool_name": spec.ToolName, "args": args},
		})
		resp, _ := json.Marshal(map[string]any{
			"id":    "chatcmpl-mock",
			"model": "mock",
			"choices": []map[string]any{{
				"index":         0,
				"message":       map[string]any{"role": "assistant", "content": string(content)},
				"finish_reason": "stop",
			}},
		})
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(resp)
	}))
}

func brainFromSpec(t *testing.T, name string, spec verdictSpec, timeout time.Duration) consensus.BrainClient {
	t.Helper()
	srv := mockChatServer(t, spec)
	t.Cleanup(srv.Close)
	client := llm.New(llm.Config{BaseURL: srv.URL, Model: name, Timeout: timeout})
	return &directBrain{name: name, srv: brain.NewServer(name, name, client)}
}

func registry(counter *atomic.Int32) *tools.Registry {
	reg := tools.NewRegistry([]config.ToolPolicy{{Name: "notify_user", Mode: "auto"}})
	tools.RegisterBuiltins(reg, func(string, string) { counter.Add(1) })
	reg.Expose("notify_user")
	return reg
}

func notifyArgs() map[string]any { return map[string]any{"message": "take a break"} }

// TestProtocol111_Unanimity_OverChatCompletions: all three brains answer
// AFFIRMATIVE with the same action -> consensus and the action is executed.
func TestProtocol111_Unanimity_OverChatCompletions(t *testing.T) {
	var execs atomic.Int32
	aff := verdictSpec{Verdict: "AFFIRMATIVE", Confidence: 85, Answer: "take a break", Reasoning: "agree", ToolName: "notify_user", Args: notifyArgs()}
	o := consensus.New([]consensus.BrainClient{
		brainFromSpec(t, "melchior", aff, 2*time.Second),
		brainFromSpec(t, "balthasar", aff, 2*time.Second),
		brainFromSpec(t, "casper", aff, 2*time.Second),
	}, registry(&execs), 3, nil)

	out, err := o.Run(context.Background(), "should Magi tell the operator to take a break?")
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if out.Status != "consensus" || out.Rounds != 1 {
		t.Fatalf("status=%s rounds=%d, want consensus/1", out.Status, out.Rounds)
	}
	if out.Answer != "take a break" {
		t.Fatalf("answer = %q", out.Answer)
	}
	if !out.Executed || out.Action == nil || out.Action.ToolName != "notify_user" {
		t.Fatalf("expected notify_user executed, got executed=%v action=%+v", out.Executed, out.Action)
	}
	if got := execs.Load(); got != 1 {
		t.Fatalf("tool executions = %d, want 1", got)
	}
}

// TestProtocol111_SingleVeto_BlocksAction: Balthasar's single NEGATIVE is a
// fail-closed veto — no tool runs, no consensus.
func TestProtocol111_SingleVeto_BlocksAction(t *testing.T) {
	var execs atomic.Int32
	aff := verdictSpec{Verdict: "AFFIRMATIVE", Confidence: 90, Answer: "do it", Reasoning: "fine", ToolName: "notify_user", Args: notifyArgs()}
	veto := verdictSpec{Verdict: "NEGATIVE", Confidence: 95, Answer: "", Reasoning: "unsafe for the user", ToolName: "notify_user", Args: notifyArgs()}
	o := consensus.New([]consensus.BrainClient{
		brainFromSpec(t, "melchior", aff, 2*time.Second),
		brainFromSpec(t, "balthasar", veto, 2*time.Second),
		brainFromSpec(t, "casper", aff, 2*time.Second),
	}, registry(&execs), 3, nil)

	out, err := o.Run(context.Background(), "should Magi act?")
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if out.Status != "veto" {
		t.Fatalf("status = %s, want veto", out.Status)
	}
	if out.Executed || out.Action != nil {
		t.Fatalf("veto must block the action: executed=%v action=%+v", out.Executed, out.Action)
	}
	if got := execs.Load(); got != 0 {
		t.Fatalf("tool executions = %d, want 0 after a veto", got)
	}
}

// TestProtocol111_Timeout_IsFailClosed: one brain that times out on
// /v1/chat/completions aborts the deliberation with an error; nothing runs.
func TestProtocol111_Timeout_IsFailClosed(t *testing.T) {
	var execs atomic.Int32
	aff := verdictSpec{Verdict: "AFFIRMATIVE", Confidence: 80, Answer: "ok", Reasoning: "fine", ToolName: "notify_user", Args: notifyArgs()}
	slow := verdictSpec{Verdict: "AFFIRMATIVE", Confidence: 80, Answer: "ok", Reasoning: "fine", ToolName: "notify_user", Args: notifyArgs(), Delay: 400 * time.Millisecond}
	o := consensus.New([]consensus.BrainClient{
		brainFromSpec(t, "melchior", aff, 2*time.Second),
		brainFromSpec(t, "balthasar", slow, 40*time.Millisecond),
		brainFromSpec(t, "casper", aff, 2*time.Second),
	}, registry(&execs), 3, nil)

	out, err := o.Run(context.Background(), "should Magi act?")
	if err == nil {
		t.Fatalf("expected a fail-closed error when one brain times out, got outcome %+v", out)
	}
	if !strings.Contains(err.Error(), "balthasar") {
		t.Fatalf("err = %v, want it to name the timed-out brain", err)
	}
	if out != nil {
		t.Fatalf("outcome = %+v, want nil on timeout", out)
	}
	if got := execs.Load(); got != 0 {
		t.Fatalf("tool executions = %d, want 0 after a timeout", got)
	}
}

// TestProtocol111_HTTPError_IsFailClosed: an HTTP 500 from one brain's endpoint
// aborts the deliberation; nothing runs.
func TestProtocol111_HTTPError_IsFailClosed(t *testing.T) {
	var execs atomic.Int32
	aff := verdictSpec{Verdict: "AFFIRMATIVE", Confidence: 80, Answer: "ok", Reasoning: "fine", ToolName: "notify_user", Args: notifyArgs()}
	broken := verdictSpec{StatusCode: http.StatusInternalServerError}
	o := consensus.New([]consensus.BrainClient{
		brainFromSpec(t, "melchior", aff, 2*time.Second),
		brainFromSpec(t, "balthasar", aff, 2*time.Second),
		brainFromSpec(t, "casper", broken, 2*time.Second),
	}, registry(&execs), 3, nil)

	out, err := o.Run(context.Background(), "should Magi act?")
	if err == nil {
		t.Fatalf("expected a fail-closed error on HTTP 500, got outcome %+v", out)
	}
	if !strings.Contains(err.Error(), "casper") || !strings.Contains(err.Error(), "500") {
		t.Fatalf("err = %v, want casper + HTTP 500", err)
	}
	if got := execs.Load(); got != 0 {
		t.Fatalf("tool executions = %d, want 0 after an HTTP error", got)
	}
}

// TestProtocol111_SystemPromptsPerBrain: each brain's request carries its own
// persona as a standard system message and the scenario in the user turn.
func TestProtocol111_SystemPromptsPerBrain(t *testing.T) {
	personas := map[string]string{"melchior": "MELCHIOR", "balthasar": "BALTHASAR", "casper": "CASPER"}
	for name, marker := range personas {
		var gotSystem, gotUser string
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			raw, _ := io.ReadAll(r.Body)
			var body struct {
				Messages []struct {
					Role    string `json:"role"`
					Content string `json:"content"`
				} `json:"messages"`
			}
			_ = json.Unmarshal(raw, &body)
			for _, m := range body.Messages {
				switch m.Role {
				case "system":
					gotSystem = m.Content
				case "user":
					gotUser = m.Content
				}
			}
			content := `{"verdict":"AFFIRMATIVE","confidence":70,"answer":"ok","reasoning":"r","action":{"tool_name":"","args":{}}}`
			resp, _ := json.Marshal(map[string]any{
				"choices": []map[string]any{{"index": 0, "message": map[string]any{"role": "assistant", "content": content}}},
			})
			_, _ = w.Write(resp)
		}))
		defer srv.Close()

		b := &directBrain{name: name, srv: brain.NewServer(name, name, llm.New(llm.Config{BaseURL: srv.URL, Model: name}))}
		if _, err := b.Deliberate(context.Background(), &magipb.DeliberateRequest{Scenario: "scenario-x", Round: 1}); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if !strings.Contains(gotSystem, marker) || !strings.Contains(gotSystem, "PROTOCOL 111") || !strings.Contains(gotSystem, persona.OneTurnRule) {
			t.Errorf("%s system message missing persona/Protocol 111/one-turn rule:\n%s", name, gotSystem)
		}
		if !strings.Contains(gotUser, persona.OneTurnReminder) {
			t.Errorf("%s user turn missing the one-turn reminder", name)
		}
		if strings.Contains(gotSystem, "scenario-x") || !strings.Contains(gotUser, "scenario-x") {
			t.Errorf("%s: scenario must live in the user turn only", name)
		}
	}
}
