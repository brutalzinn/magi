package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"magi/pkg/config"
)

func writeTempConfig(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "magi.yaml")
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestApplySettings_ModelsPerBrainAndRuntime(t *testing.T) {
	path := writeTempConfig(t, `
runtime:
  base_url: http://localhost:11434
  model: llama3.2:3b
  api_key_env: ""
  timeout_ms: 60000
brains:
  melchior:
    grpc_addr: "127.0.0.1:50112"
  balthasar:
    grpc_addr: "127.0.0.1:50113"
  casper:
    grpc_addr: "127.0.0.1:50114"
`)
	cfg, err := config.Load(path)
	if err != nil {
		t.Fatal(err)
	}

	base := "https://opencode.ai/zen/go/v1"
	keyEnv := "OPENCODE_GO_API_KEY"
	timeout := 45000
	headers := map[string]string{"x-opencode-session": "magi-test"}
	mel, bal, cas := "deepseek-v4.1-flash", "claude-haiku-5-5", "glm-5.3-flash"
	applySettings(cfg, settingsUpdate{
		Runtime: &runtimeUpdate{BaseURL: &base, APIKeyEnv: &keyEnv, TimeoutMs: &timeout, Headers: &headers},
		Brains: map[string]brainUpdate{
			"melchior":  {Model: &mel},
			"balthasar": {Model: &bal},
			"casper":    {Model: &cas},
		},
	})

	ep, err := cfg.Endpoint("melchior")
	if err != nil {
		t.Fatal(err)
	}
	if ep.Model != mel || ep.BaseURL != base || ep.APIKeyEnv != keyEnv || ep.TimeoutMs != timeout || ep.Headers["x-opencode-session"] != "magi-test" {
		t.Fatalf("melchior endpoint = %+v", ep)
	}
	for name, want := range map[string]string{"melchior": mel, "balthasar": bal, "casper": cas} {
		got, err := cfg.Endpoint(name)
		if err != nil {
			t.Fatal(err)
		}
		if got.Model != want {
			t.Fatalf("%s model = %q, want %q", name, got.Model, want)
		}
	}

	// Round-trip through disk: writeSettings must preserve everything it validated.
	if err := writeSettings(path, cfg); err != nil {
		t.Fatalf("writeSettings: %v", err)
	}
	reloaded, err := config.Load(path)
	if err != nil {
		t.Fatalf("reload: %v", err)
	}
	got, err := reloaded.Endpoint("casper")
	if err != nil {
		t.Fatal(err)
	}
	if got.Model != cas || got.BaseURL != base || got.Headers["x-opencode-session"] != "magi-test" {
		t.Fatalf("reloaded casper endpoint = %+v", got)
	}
	payload := buildSettings(reloaded, path)
	if payload.Brains["balthasar"].Model != bal || payload.Runtime.Headers["x-opencode-session"] != "magi-test" {
		t.Fatalf("buildSettings = %+v", payload)
	}
}

func TestWriteSettings_RejectsInvalidConfig(t *testing.T) {
	path := writeTempConfig(t, `
runtime:
  base_url: http://localhost:11434
  model: llama3.2:3b
brains:
  melchior:
    grpc_addr: "127.0.0.1:50112"
`)
	cfg, err := config.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	empty := ""
	applySettings(cfg, settingsUpdate{Runtime: &runtimeUpdate{Model: &empty}, Brains: map[string]brainUpdate{"melchior": {Model: &empty}}})

	if err := writeSettings(path, cfg); err == nil {
		t.Fatal("expected validation error when no model resolves for a brain")
	}
	// The old file must be untouched and no temp file left behind.
	if _, err := os.Stat(path + ".tmp"); !os.IsNotExist(err) {
		t.Fatalf("temp file left behind: %v", err)
	}
	if _, err := config.Load(path); err != nil {
		t.Fatalf("original config broken after failed write: %v", err)
	}
}

func TestFetchModels_ParsesOpenAIList(t *testing.T) {
	t.Setenv("TEST_MODELS_KEY", "k")
	var gotPath, gotAuth, gotSession string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotAuth = r.Header.Get("Authorization")
		gotSession = r.Header.Get("x-opencode-session")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"data": []map[string]any{{"id": "model-b"}, {"id": "model-a"}},
		})
	}))
	defer srv.Close()

	models, err := fetchModels(context.Background(), config.EndpointConfig{
		BaseURL:   srv.URL,
		APIKeyEnv: "TEST_MODELS_KEY",
		Headers:   map[string]string{"x-opencode-session": "sess-9"},
	})
	if err != nil {
		t.Fatalf("fetchModels: %v", err)
	}
	if gotPath != "/v1/models" || gotAuth != "Bearer k" || gotSession != "sess-9" {
		t.Fatalf("request path=%q auth=%q session=%q", gotPath, gotAuth, gotSession)
	}
	if len(models) != 2 || models[0] != "model-a" || models[1] != "model-b" {
		t.Fatalf("models = %v", models)
	}
}

func TestFetchModels_HTTPErrorIsReported(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"error":"nope"}`))
	}))
	defer srv.Close()

	if _, err := fetchModels(context.Background(), config.EndpointConfig{BaseURL: srv.URL}); err == nil {
		t.Fatal("expected an error for 401")
	}
}
