package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"sort"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
	"magi/pkg/config"
)

// runtimeSettings is the JSON view of magi.yaml's `runtime` block.
type runtimeSettings struct {
	BaseURL   string            `json:"base_url"`
	Model     string            `json:"model"`
	APIKeyEnv string            `json:"api_key_env"`
	TimeoutMs int               `json:"timeout_ms"`
	Headers   map[string]string `json:"headers"`
}

// brainSettings is the JSON view of one brain's effective endpoint.
type brainSettings struct {
	Model string `json:"model"`
}

type settingsPayload struct {
	ConfigPath string                   `json:"config_path"`
	Runtime    runtimeSettings          `json:"runtime"`
	Brains     map[string]brainSettings `json:"brains"`
}

// settingsUpdate is the body of PUT /api/settings: only the fields present are
// changed (pointer fields distinguish "absent" from "empty").
type settingsUpdate struct {
	Runtime *runtimeUpdate         `json:"runtime"`
	Brains  map[string]brainUpdate `json:"brains"`
}

type runtimeUpdate struct {
	BaseURL   *string            `json:"base_url"`
	Model     *string            `json:"model"`
	APIKeyEnv *string            `json:"api_key_env"`
	TimeoutMs *int               `json:"timeout_ms"`
	Headers   *map[string]string `json:"headers"`
}

type brainUpdate struct {
	Model     *string `json:"model"`
	BaseURL   *string `json:"base_url,omitempty"`
	APIKeyEnv *string `json:"api_key_env,omitempty"`
	TimeoutMs *int    `json:"timeout_ms,omitempty"`
}

// buildSettings returns the settings payload: runtime values plus each brain's
// effective model (with overrides applied).
func buildSettings(cfg *config.Config, path string) settingsPayload {
	out := settingsPayload{
		ConfigPath: path,
		Runtime: runtimeSettings{
			BaseURL:   cfg.Runtime.BaseURL,
			Model:     cfg.Runtime.Model,
			APIKeyEnv: cfg.Runtime.APIKeyEnv,
			TimeoutMs: cfg.Runtime.TimeoutMs,
			Headers:   cfg.Runtime.Headers,
		},
		Brains: make(map[string]brainSettings, len(cfg.Brains)),
	}
	if out.Runtime.Headers == nil {
		out.Runtime.Headers = map[string]string{}
	}
	for _, name := range brainOrder {
		if _, ok := cfg.Brains[name]; !ok {
			continue
		}
		ep, err := cfg.Endpoint(name)
		if err != nil {
			continue
		}
		out.Brains[name] = brainSettings{Model: ep.Model}
	}
	return out
}

// applySettings mutates cfg with the update; it does not validate/write.
func applySettings(cfg *config.Config, upd settingsUpdate) {
	if upd.Runtime != nil {
		if upd.Runtime.BaseURL != nil {
			cfg.Runtime.BaseURL = *upd.Runtime.BaseURL
		}
		if upd.Runtime.Model != nil {
			cfg.Runtime.Model = *upd.Runtime.Model
		}
		if upd.Runtime.APIKeyEnv != nil {
			cfg.Runtime.APIKeyEnv = *upd.Runtime.APIKeyEnv
		}
		if upd.Runtime.TimeoutMs != nil {
			cfg.Runtime.TimeoutMs = *upd.Runtime.TimeoutMs
		}
		if upd.Runtime.Headers != nil {
			cfg.Runtime.Headers = *upd.Runtime.Headers
		}
	}
	for name, bu := range upd.Brains {
		bc, ok := cfg.Brains[name]
		if !ok {
			continue
		}
		if bu.Model != nil {
			m := *bu.Model
			bc.Model = &m
		}
		if bu.BaseURL != nil {
			v := *bu.BaseURL
			bc.BaseURL = &v
		}
		if bu.APIKeyEnv != nil {
			v := *bu.APIKeyEnv
			bc.APIKeyEnv = &v
		}
		if bu.TimeoutMs != nil {
			v := *bu.TimeoutMs
			bc.TimeoutMs = &v
		}
		cfg.Brains[name] = bc
	}
}

// writeSettings validates cfg (via config.Load on a temp copy) and atomically
// replaces the config file. Comments in the file are not preserved.
func writeSettings(path string, cfg *config.Config) error {
	raw, err := yaml.Marshal(cfg)
	if err != nil {
		return fmt.Errorf("marshal config: %w", err)
	}
	header := "# Magi settings — rewritten from the dashboard settings view (comments are not preserved).\n"
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, append([]byte(header), raw...), 0o600); err != nil {
		return fmt.Errorf("write %s: %w", tmp, err)
	}
	if _, err := config.Load(tmp); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("invalid settings: %w", err)
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("replace %s: %w", path, err)
	}
	return nil
}

// fetchModels lists model ids from the configured OpenAI-compatible endpoint
// (GET {base_url}/v1/models). It never fails the settings view: errors are
// returned so the UI can fall back to free-text model input.
func fetchModels(ctx context.Context, ep config.EndpointConfig) ([]string, error) {
	base := strings.TrimRight(strings.TrimSpace(ep.BaseURL), "/")
	if base == "" {
		return nil, fmt.Errorf("runtime.base_url is empty")
	}
	url := base
	if !strings.HasSuffix(url, "/v1") {
		url += "/v1"
	}
	url += "/models"

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "magi/1.0")
	for k, v := range ep.Headers {
		req.Header.Set(k, v)
	}
	if ep.APIKeyEnv != "" {
		key := strings.TrimSpace(os.Getenv(ep.APIKeyEnv))
		if key == "" {
			return nil, fmt.Errorf("api_key_env %s is not set", ep.APIKeyEnv)
		}
		req.Header.Set("Authorization", "Bearer "+key)
	}

	timeout := 10 * time.Second
	client := &http.Client{Timeout: timeout}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		msg := strings.TrimSpace(string(body))
		if len(msg) > 200 {
			msg = msg[:200]
		}
		return nil, fmt.Errorf("GET %s returned %s: %s", url, resp.Status, msg)
	}

	var decoded struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
		Models []struct {
			Name string `json:"name"`
		} `json:"models"`
	}
	if err := json.Unmarshal(body, &decoded); err != nil {
		return nil, fmt.Errorf("decode models response: %w", err)
	}
	seen := map[string]bool{}
	out := make([]string, 0, len(decoded.Data)+len(decoded.Models))
	for _, m := range decoded.Data {
		if m.ID != "" && !seen[m.ID] {
			seen[m.ID] = true
			out = append(out, m.ID)
		}
	}
	for _, m := range decoded.Models {
		if m.Name != "" && !seen[m.Name] {
			seen[m.Name] = true
			out = append(out, m.Name)
		}
	}
	sort.Strings(out)
	return out, nil
}
