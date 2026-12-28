// Package llm is a minimal OpenAI-compatible Chat Completions client
// (POST /v1/chat/completions). The same client talks to any provider that
// implements the standard — local Ollama, subscription plans such as OpenCode
// Go, or cloud vendors — so Ollama is one endpoint among many, not a hard
// dependency. Only base_url, model, an optional API-key env var, timeout_ms
// and extra headers differ between them.
package llm

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"
)

// DefaultTimeout applies when the config leaves timeout_ms unset.
const DefaultTimeout = 120 * time.Second

// Config is the per-agent (or global) model endpoint configuration.
type Config struct {
	BaseURL   string
	Model     string
	APIKeyEnv string            // env var holding the Bearer key; empty = no Authorization header
	Timeout   time.Duration     // per-request HTTP timeout; 0 = DefaultTimeout
	Headers   map[string]string // extra HTTP headers, e.g. x-opencode-session
}

// Client posts chat completions to an OpenAI-compatible endpoint.
type Client struct {
	baseURL   string
	model     string
	apiKeyEnv string
	headers   map[string]string
	http      *http.Client
}

// New builds a client from cfg.
func New(cfg Config) *Client {
	timeout := cfg.Timeout
	if timeout <= 0 {
		timeout = DefaultTimeout
	}
	headers := make(map[string]string, len(cfg.Headers))
	for k, v := range cfg.Headers {
		headers[k] = v
	}
	return &Client{
		baseURL:   strings.TrimRight(strings.TrimSpace(cfg.BaseURL), "/"),
		model:     cfg.Model,
		apiKeyEnv: cfg.APIKeyEnv,
		headers:   headers,
		http:      &http.Client{Timeout: timeout},
	}
}

// Model returns the client's default model.
func (c *Client) Model() string { return c.model }

// Endpoint is the chat completions URL: base_url/chat/completions when
// base_url already ends in /v1, otherwise base_url/v1/chat/completions.
func (c *Client) Endpoint() string {
	if strings.HasSuffix(c.baseURL, "/v1") {
		return c.baseURL + "/chat/completions"
	}
	return c.baseURL + "/v1/chat/completions"
}

// Message is one chat message in the standard OpenAI format.
type Message struct {
	Role    string `json:"role"` // system|user|assistant|tool
	Content string `json:"content,omitempty"`
}

// Tool advertises a callable function to the model.
type Tool struct {
	Type     string       `json:"type"` // always "function"
	Function ToolFunction `json:"function"`
}

type ToolFunction struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	Parameters  json.RawMessage `json:"parameters"` // JSON Schema object
}

// ChatRequest is the POST /v1/chat/completions payload.
type ChatRequest struct {
	Model    string    `json:"model,omitempty"` // defaults to the client's model
	Messages []Message `json:"messages"`
	Tools    []Tool    `json:"tools,omitempty"`
}

// ChatResponse is the non-streamed Chat Completions reply.
type ChatResponse struct {
	ID      string   `json:"id"`
	Model   string   `json:"model"`
	Choices []Choice `json:"choices"`
	Usage   Usage    `json:"usage"`
}

type Choice struct {
	Index        int     `json:"index"`
	Message      Message `json:"message"`
	FinishReason string  `json:"finish_reason"`
}

type Usage struct {
	PromptTokens     int `json:"prompt_tokens"`
	CompletionTokens int `json:"completion_tokens"`
	TotalTokens      int `json:"total_tokens"`
}

// Content returns the first choice's message content ("" when there are none).
func (r *ChatResponse) Content() string {
	if r == nil || len(r.Choices) == 0 {
		return ""
	}
	return r.Choices[0].Message.Content
}

// Chat performs one non-streamed chat completion.
func (c *Client) Chat(ctx context.Context, req ChatRequest) (*ChatResponse, error) {
	if req.Model == "" {
		req.Model = c.model
	}
	if req.Model == "" {
		return nil, fmt.Errorf("llm: model is required")
	}
	if c.baseURL == "" {
		return nil, fmt.Errorf("llm: base_url is required")
	}

	body, err := json.Marshal(req)
	if err != nil {
		return nil, fmt.Errorf("llm: marshal request: %w", err)
	}

	endpoint := c.Endpoint()
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("llm: build request: %w", err)
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Accept", "application/json")
	httpReq.Header.Set("User-Agent", "magi/1.0")
	for key, value := range c.headers {
		httpReq.Header.Set(key, value)
	}
	if c.apiKeyEnv != "" {
		key := strings.TrimSpace(os.Getenv(c.apiKeyEnv))
		if key == "" {
			return nil, fmt.Errorf("llm: api_key_env %s is not set", c.apiKeyEnv)
		}
		httpReq.Header.Set("Authorization", "Bearer "+key)
	}

	resp, err := c.http.Do(httpReq)
	if err != nil {
		return nil, fmt.Errorf("llm: POST %s: %w", endpoint, err)
	}
	defer resp.Body.Close()

	data, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return nil, fmt.Errorf("llm: read response: %w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("llm: POST %s returned %s: %s", endpoint, resp.Status, truncate(data, 400))
	}

	var out ChatResponse
	if err := json.Unmarshal(data, &out); err != nil {
		return nil, fmt.Errorf("llm: decode chat response: %w", err)
	}
	if len(out.Choices) == 0 {
		return nil, fmt.Errorf("llm: response has no choices: %s", truncate(data, 400))
	}
	return &out, nil
}

func truncate(data []byte, max int) string {
	s := strings.TrimSpace(string(data))
	if len(s) > max {
		return s[:max]
	}
	return s
}
