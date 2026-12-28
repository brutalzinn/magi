# Magi

A local, tripartite decision engine (Neon Genesis Evangelion Magi). Three LLM "brains" —
**Melchior** (logic), **Balthasar** (protection), **Casper** (linear) — deliberate over your
scenario and must reach a **unanimous** verdict (Protocol 111). The whole exchange is shown live
on a web dashboard.

Each brain is a standard OpenAI Chat Completions client (`POST /v1/chat/completions`) with its
persona injected as the `system` message, so any OpenAI-compatible endpoint works: local Ollama
(`/v1`), a subscription plan such as OpenCode Go, or a cloud provider. Local Ollama is optional,
not a hard dependency.

## Requirements

- Go 1.26+
- An OpenAI-compatible Chat Completions endpoint. For a fully local setup, Ollama
  (`brew install ollama` + `ollama pull llama3.2:3b`) is enough — no `ollama create`/Modelfile
  step and no API key.

## Configure

Everything (endpoint, models, per-agent overrides, ports, consensus rounds, tools) lives in
**`magi.yaml`** — no code changes needed.

```yaml
runtime:
  base_url: "http://localhost:11434"   # or any OpenAI-compatible base URL (with or without /v1)
  model: "llama3.2:3b"
  api_key_env: ""                      # env var with the Bearer key; empty = no auth (local Ollama)
  timeout_ms: 120000
  headers: {}                          # e.g. x-opencode-session: "..."

brains:
  melchior:
    model: "llama3.2:3b"
    grpc_addr: "127.0.0.1:50112"
  # ... balthasar / casper; each brain may override base_url, model, api_key_env, timeout_ms, headers
```

## Deploy locally

```sh
make build          # compiles the three brains + gateway
make run            # starts all four processes (or: ./scripts/run.sh)
```

For local Ollama, start it first (`ollama serve`) and make sure the configured model is pulled
(`ollama pull llama3.2:3b`); for a hosted endpoint set `runtime.base_url` and `api_key_env`
(e.g. `export OPENCODE_API_KEY=...`).

Then open **http://localhost:8111**. `Ctrl-C` stops everything.

## What runs

- Three gRPC brain services — ports `50112` / `50113` / `50114`
- Gateway + dashboard — `http://localhost:8111`, Decision gRPC `:50111`
- Personas live in `pkg/persona` and travel as the standard `system` message; the model is
  whatever `runtime.model` / `brains.<name>.model` resolves to
- Every call is stateless (one turn): the model is explicitly told it has no memory of earlier
  interactions and must judge only the scenario in this turn (no history is sent).

- Mobile-first dashboard: one screen shows the live chart on top and a single unified chat below —
  every text event (rounds, each agent's verdict with its model, consensus/veto/deadlock, tool
  calls, notifications, errors) is a chat message; the packet inspector, cards and console are
  desktop-only. Buttons are >=44px touch targets and the chat input is pinned at the bottom.
  Desktop (>=900px) keeps the full trace layout (graph, packet inspector, cards, console, chat).

## Settings in the dashboard

Click **settings** in the dashboard bar to pick a model per agent (Melchior, Balthasar, Casper
each have their own model field, with the provider's model list offered as suggestions from
`GET /api/models`), and to edit `base_url`, default model, `api_key_env`, `timeout_ms` and the
extra HTTP `headers` (JSON, e.g. `{"x-opencode-session": "..."}`). Saving writes the active config
file (`MAGI_CONFIG` / `magi.yaml`) and the brains hot-reload their entry on the next call — no
restart needed; the dashboard cards show each agent's current model.
Endpoints: `GET /api/settings`, `PUT /api/settings`, `GET /api/models`.

## Make targets

`make build` · `make run` · `make test` · `make vet` · `make clean` · `make watchdog-start`
