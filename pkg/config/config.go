// Package config loads magi.yaml, the single source of truth for models,
// endpoints, addresses, consensus rounds, and tool execution policy.
package config

import (
	"fmt"
	"os"
	"time"

	"gopkg.in/yaml.v3"
)

// Config mirrors magi.yaml.
type Config struct {
	Runtime   EndpointConfig         `yaml:"runtime"`
	Consensus ConsensusConfig        `yaml:"consensus"`
	Brains    map[string]BrainConfig `yaml:"brains"`
	Gateway   GatewayConfig          `yaml:"gateway"`
	Tools     ToolsConfig            `yaml:"tools"`
}

// EndpointConfig is one OpenAI-compatible Chat Completions endpoint. The
// runtime block holds the defaults; a brain may override any field.
type EndpointConfig struct {
	BaseURL   string            `yaml:"base_url"`
	Model     string            `yaml:"model"`
	APIKeyEnv string            `yaml:"api_key_env"` // env var with the Bearer key; empty = no auth (local Ollama)
	TimeoutMs int               `yaml:"timeout_ms"`
	Headers   map[string]string `yaml:"headers"` // extra HTTP headers, e.g. x-opencode-session
}

// Timeout returns the request timeout as a duration (default 120s).
func (e EndpointConfig) Timeout() time.Duration {
	if e.TimeoutMs <= 0 {
		return 120 * time.Second
	}
	return time.Duration(e.TimeoutMs) * time.Millisecond
}

type ConsensusConfig struct {
	MaxRounds int `yaml:"max_rounds"`
}

// BrainConfig is a brain's grpc address plus optional per-brain endpoint
// overrides (pointer fields so an explicit empty value clears a runtime default).
type BrainConfig struct {
	GRPCAddr  string            `yaml:"grpc_addr"`
	BaseURL   *string           `yaml:"base_url,omitempty"`
	Model     *string           `yaml:"model,omitempty"`
	APIKeyEnv *string           `yaml:"api_key_env,omitempty"`
	TimeoutMs *int              `yaml:"timeout_ms,omitempty"`
	Headers   map[string]string `yaml:"headers,omitempty"`
}

type GatewayConfig struct {
	HTTPAddr string `yaml:"http_addr"`
	GRPCAddr string `yaml:"grpc_addr"` // Decision service; empty disables it
}

type ToolsConfig struct {
	Expose     []string     `yaml:"expose"`
	Allowlist  []ToolPolicy `yaml:"allowlist"`
	MCPServers []MCPServer  `yaml:"mcp_servers"`
}

// ToolPolicy sets a tool's execution mode: "auto" or "confirm".
type ToolPolicy struct {
	Name string `yaml:"name"`
	Mode string `yaml:"mode"`
}

type MCPServer struct {
	Name    string   `yaml:"name"`
	Command string   `yaml:"command"`
	Args    []string `yaml:"args"`
}

// Load reads and parses a magi.yaml file.
func Load(path string) (*Config, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read config %s: %w", path, err)
	}
	var c Config
	if err := yaml.Unmarshal(raw, &c); err != nil {
		return nil, fmt.Errorf("parse config %s: %w", path, err)
	}
	if err := c.validate(); err != nil {
		return nil, err
	}
	return &c, nil
}

func (c *Config) validate() error {
	if c.Consensus.MaxRounds < 1 {
		c.Consensus.MaxRounds = 1
	}
	if len(c.Brains) == 0 {
		return fmt.Errorf("at least one brain must be configured")
	}
	for name := range c.Brains {
		ep, err := c.Endpoint(name)
		if err != nil {
			return err
		}
		if ep.BaseURL == "" {
			return fmt.Errorf("brains.%s: base_url is required (runtime.base_url or brains.%s.base_url)", name, name)
		}
		if ep.Model == "" {
			return fmt.Errorf("brains.%s: model is required (runtime.model or brains.%s.model)", name, name)
		}
	}
	return nil
}

// Brain returns a named brain's config.
func (c *Config) Brain(name string) (BrainConfig, error) {
	b, ok := c.Brains[name]
	if !ok {
		return BrainConfig{}, fmt.Errorf("brain %q not found in config", name)
	}
	return b, nil
}

// Endpoint resolves the model endpoint for a brain: runtime defaults with
// per-brain overrides applied (headers merge, brain wins per key).
func (c *Config) Endpoint(brain string) (EndpointConfig, error) {
	bc, err := c.Brain(brain)
	if err != nil {
		return EndpointConfig{}, err
	}
	ep := c.Runtime
	if bc.BaseURL != nil {
		ep.BaseURL = *bc.BaseURL
	}
	if bc.Model != nil {
		ep.Model = *bc.Model
	}
	if bc.APIKeyEnv != nil {
		ep.APIKeyEnv = *bc.APIKeyEnv
	}
	if bc.TimeoutMs != nil {
		ep.TimeoutMs = *bc.TimeoutMs
	}
	ep.Headers = mergeHeaders(c.Runtime.Headers, bc.Headers)
	if ep.TimeoutMs <= 0 {
		ep.TimeoutMs = 120000
	}
	return ep, nil
}

func mergeHeaders(base, override map[string]string) map[string]string {
	out := make(map[string]string, len(base)+len(override))
	for k, v := range base {
		out[k] = v
	}
	for k, v := range override {
		out[k] = v
	}
	return out
}

// RequestTimeoutDuration parses the runtime request timeout (timeout_ms,
// default 120s) for gateway-level context deadlines.
func (c *Config) RequestTimeoutDuration() time.Duration {
	return c.Runtime.Timeout()
}
