// Package brain is the shared gRPC Brain server run by all three Magi services.
// A brain injects its persona as the standard `system` message, calls its
// OpenAI-compatible Chat Completions endpoint, and returns a deterministic
// verdict for Protocol 111.
package brain

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"sync"
	"time"

	magipb "magi/gen"
	"magi/pkg/config"
	"magi/pkg/llm"
	"magi/pkg/persona"
)

// VerdictSchema documents the JSON verdict shape every brain returns. The
// shape is enforced by the system prompt contract (pkg/persona) and parsed in
// Deliberate.
var VerdictSchema = json.RawMessage(`{
	"type": "object",
	"properties": {
		"verdict": {"type": "string", "enum": ["AFFIRMATIVE", "NEGATIVE", "ABSTAIN"]},
		"confidence": {"type": "integer", "minimum": 0, "maximum": 100},
		"answer": {"type": "string"},
		"reasoning": {"type": "string"},
		"action": {
			"type": "object",
			"properties": {
				"tool_name": {"type": "string"},
				"args": {"type": "object"}
			},
			"required": ["tool_name"]
		}
	},
	"required": ["verdict", "confidence", "answer", "reasoning", "action"]
}`)

// Server implements magipb.BrainServer for one brain. The persona is injected
// as the system message on every call; the model is whatever the configured
// OpenAI-compatible endpoint serves.
type Server struct {
	magipb.UnimplementedBrainServer

	name    string
	model   string
	persona persona.Persona
	client  *llm.Client

	// Optional hot reload: when cfgPath is set, Deliberate re-reads the brain's
	// endpoint (model, base_url, api_key_env, timeout_ms, headers) from that
	// magi.yaml whenever the file changes, so settings saved from the dashboard
	// apply without restarting the brain.
	cfgPath string
	mu      sync.Mutex
	sig     string
	live    *llm.Client
	liveMod string
}

// NewServer wires a brain name to its persona and Chat Completions client.
func NewServer(name, model string, client *llm.Client) *Server {
	p, _ := persona.ByName(name)
	return &Server{name: name, model: model, persona: p, client: client}
}

// WithConfigPath enables config hot reload from the given magi.yaml path.
func (s *Server) WithConfigPath(path string) *Server {
	s.cfgPath = path
	return s
}

// activeClient returns the client and model to use for the next call: the
// static ones unless a config hot reload found a newer file.
func (s *Server) activeClient() (*llm.Client, string) {
	if s.cfgPath == "" {
		return s.client, s.model
	}
	st, err := os.Stat(s.cfgPath)
	if err != nil {
		return s.client, s.model
	}
	sig := fmt.Sprintf("%d:%d", st.ModTime().UnixNano(), st.Size())

	s.mu.Lock()
	defer s.mu.Unlock()
	if s.sig == sig && s.live != nil {
		return s.live, s.liveMod
	}
	c, err := config.Load(s.cfgPath)
	if err != nil {
		return s.client, s.model
	}
	ep, err := c.Endpoint(s.name)
	if err != nil {
		return s.client, s.model
	}
	s.live = llm.New(llm.Config{
		BaseURL:   ep.BaseURL,
		Model:     ep.Model,
		APIKeyEnv: ep.APIKeyEnv,
		Timeout:   ep.Timeout(),
		Headers:   ep.Headers,
	})
	s.liveMod = ep.Model
	s.sig = sig
	return s.live, s.liveMod
}

// verdictOut is the model's structured reply.
type verdictOut struct {
	Verdict    string `json:"verdict"`
	Confidence int    `json:"confidence"`
	Answer     string `json:"answer"`
	Reasoning  string `json:"reasoning"`
	Action     struct {
		ToolName string          `json:"tool_name"`
		Args     json.RawMessage `json:"args"`
	} `json:"action"`
}

// Deliberate runs one isolated reasoning pass.
func (s *Server) Deliberate(ctx context.Context, req *magipb.DeliberateRequest) (*magipb.DeliberateResponse, error) {
	start := time.Now()

	// The persona (plus the Protocol 111 contract) travels as the standard
	// system message; the scenario, tools and peer dissent go in the user turn.
	client, model := s.activeClient()
	resp, err := client.Chat(ctx, llm.ChatRequest{
		Model: model,
		Messages: []llm.Message{
			{Role: "system", Content: persona.BuildSystemPrompt(s.persona)},
			{Role: "user", Content: buildUserMessage(req)},
		},
	})
	if err != nil {
		return nil, fmt.Errorf("%s deliberate: %w", s.name, err)
	}

	content := strings.TrimSpace(resp.Content())
	var out verdictOut
	if err := json.Unmarshal([]byte(stripCodeFence(content)), &out); err != nil {
		return nil, fmt.Errorf("%s parse verdict %q: %w", s.name, content, err)
	}

	args := "{}"
	if len(out.Action.Args) > 0 {
		args = string(out.Action.Args)
	}

	return &magipb.DeliberateResponse{
		Brain:      s.name,
		Verdict:    mapVerdict(out.Verdict),
		Confidence: clampConfidence(out.Confidence),
		Answer:     strings.TrimSpace(out.Answer),
		Reasoning:  strings.TrimSpace(out.Reasoning),
		ProposedAction: &magipb.ProposedAction{
			ToolName: strings.TrimSpace(out.Action.ToolName),
			ArgsJson: args,
		},
		LatencyMs: time.Since(start).Milliseconds(),
	}, nil
}

// Health reports readiness and the wired model (the live one after a settings reload).
func (s *Server) Health(_ context.Context, _ *magipb.HealthRequest) (*magipb.HealthResponse, error) {
	_, model := s.activeClient()
	return &magipb.HealthResponse{Brain: s.name, Model: model, Ready: true}, nil
}

// stripCodeFence unwraps a ```json ... ``` block some models wrap around JSON.
func stripCodeFence(content string) string {
	trimmed := strings.TrimSpace(content)
	if !strings.HasPrefix(trimmed, "```") {
		return trimmed
	}
	body := strings.TrimPrefix(trimmed, "```")
	if idx := strings.Index(body, "\n"); idx >= 0 {
		body = body[idx+1:]
	}
	body = strings.TrimSuffix(strings.TrimSpace(body), "```")
	return strings.TrimSpace(body)
}

func mapVerdict(v string) magipb.Verdict {
	switch strings.ToUpper(strings.TrimSpace(v)) {
	case "AFFIRMATIVE":
		return magipb.Verdict_AFFIRMATIVE
	case "NEGATIVE":
		return magipb.Verdict_NEGATIVE
	case "ABSTAIN":
		return magipb.Verdict_ABSTAIN
	default:
		return magipb.Verdict_VERDICT_UNSPECIFIED
	}
}

func clampConfidence(c int) int32 {
	if c < 0 {
		return 0
	}
	if c > 100 {
		return 100
	}
	return int32(c)
}

// buildUserMessage renders the scenario, the available tool catalog, and any
// peer dissent (present only on re-deliberation rounds).
func buildUserMessage(req *magipb.DeliberateRequest) string {
	var b strings.Builder

	b.WriteString(persona.OneTurnReminder + "\n\n")

	fmt.Fprintf(&b, "SCENARIO:\n%s\n\n", strings.TrimSpace(req.Scenario))

	b.WriteString("AVAILABLE TOOLS:\n")
	if len(req.Tools) == 0 {
		b.WriteString("(none — you may only observe; use an empty tool_name)\n")
	}
	for _, t := range req.Tools {
		fmt.Fprintf(&b, "- %s: %s\n  parameters: %s\n", t.Name, t.Description, t.SchemaJson)
	}

	if len(req.PeerDissent) > 0 {
		fmt.Fprintf(&b, "\nRE-DELIBERATION (round %d). Protocol 111 was NOT reached — the three of you did not all agree.\n", req.Round)
		b.WriteString("Think more carefully this time. Weigh the others' reasoning honestly and move toward a shared decision if it is right to. Vote again:\n")
		for _, d := range req.PeerDissent {
			action := "(no action)"
			if d.ProposedAction != nil && d.ProposedAction.ToolName != "" {
				action = d.ProposedAction.ToolName
			}
			fmt.Fprintf(&b, "- %s voted %s (proposes %s): %s\n",
				d.Brain, d.Verdict.String(), action, d.Reasoning)
		}
	}

	b.WriteString("\nReturn only the JSON verdict object.")
	return b.String()
}
