package config

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func writeConfig(t *testing.T, yaml string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "magi.yaml")
	if err := os.WriteFile(path, []byte(yaml), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestLoad_ParsesExposeList(t *testing.T) {
	path := writeConfig(t, `
runtime:
  base_url: http://localhost:11434/v1
  model: llama3.2:3b
consensus:
  max_rounds: 3
brains:
  melchior:
    grpc_addr: "127.0.0.1:50051"
tools:
  expose:
    - notify_user
    - log_decision
  allowlist:
    - name: notify_user
      mode: auto
`)

	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	want := []string{"notify_user", "log_decision"}
	if len(cfg.Tools.Expose) != len(want) {
		t.Fatalf("expose = %v, want %v", cfg.Tools.Expose, want)
	}
	for i, name := range want {
		if cfg.Tools.Expose[i] != name {
			t.Fatalf("expose[%d] = %q, want %q", i, cfg.Tools.Expose[i], name)
		}
	}
}

func TestEndpoint_GlobalDefaultsAndBrainOverrides(t *testing.T) {
	path := writeConfig(t, `
runtime:
  base_url: https://opencode.example/v1
  model: default-model
  api_key_env: OPENCODE_API_KEY
  timeout_ms: 90000
  headers:
    x-opencode-session: global-session
    x-global: keep
brains:
  melchior:
    grpc_addr: "127.0.0.1:50112"
  balthasar:
    grpc_addr: "127.0.0.1:50113"
    base_url: http://localhost:11434
    model: local-model
    api_key_env: ""
    timeout_ms: 30000
    headers:
      x-opencode-session: brain-session
`)

	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("load: %v", err)
	}

	m, err := cfg.Endpoint("melchior")
	if err != nil {
		t.Fatal(err)
	}
	if m.BaseURL != "https://opencode.example/v1" || m.Model != "default-model" ||
		m.APIKeyEnv != "OPENCODE_API_KEY" || m.TimeoutMs != 90000 ||
		m.Headers["x-opencode-session"] != "global-session" || m.Headers["x-global"] != "keep" {
		t.Fatalf("melchior endpoint = %+v", m)
	}
	if m.Timeout() != 90*time.Second {
		t.Fatalf("timeout = %v, want 90s", m.Timeout())
	}

	b, err := cfg.Endpoint("balthasar")
	if err != nil {
		t.Fatal(err)
	}
	// api_key_env: "" on the brain explicitly clears the runtime key (local Ollama needs none).
	if b.BaseURL != "http://localhost:11434" || b.Model != "local-model" || b.APIKeyEnv != "" ||
		b.TimeoutMs != 30000 || b.Headers["x-opencode-session"] != "brain-session" || b.Headers["x-global"] != "keep" {
		t.Fatalf("balthasar endpoint = %+v", b)
	}
	// The runtime map must not be mutated by the merge.
	if cfg.Runtime.Headers["x-opencode-session"] != "global-session" {
		t.Fatalf("runtime headers mutated: %+v", cfg.Runtime.Headers)
	}
}

func TestEndpoint_ModelRequiredAndApiKeyOptional(t *testing.T) {
	path := writeConfig(t, `
runtime:
  base_url: http://localhost:11434
brains:
  melchior:
    grpc_addr: "127.0.0.1:50112"
`)
	if _, err := Load(path); err == nil {
		t.Fatal("expected an error when no model is configured globally or per brain")
	}

	path = writeConfig(t, `
runtime:
  base_url: http://localhost:11434
  model: llama3.2:3b
brains:
  melchior:
    grpc_addr: "127.0.0.1:50112"
`)
	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("load without api_key_env: %v", err)
	}
	ep, err := cfg.Endpoint("melchior")
	if err != nil {
		t.Fatal(err)
	}
	if ep.APIKeyEnv != "" {
		t.Fatalf("api_key_env = %q, want empty (optional for local Ollama)", ep.APIKeyEnv)
	}
}

func TestLoad_RequiresBaseURL(t *testing.T) {
	path := writeConfig(t, `
runtime:
  model: llama3.2:3b
brains:
  melchior:
    grpc_addr: "127.0.0.1:50112"
`)
	if _, err := Load(path); err == nil {
		t.Fatal("expected an error when no base_url is configured")
	}
}
