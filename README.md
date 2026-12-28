# Magi

A local, tripartite decision engine (Neon Genesis Evangelion Magi). Three LLM "brains" —
**Melchior** (logic), **Balthasar** (protection, holds the veto), **Casper** (pragmatic/linear) —
deliberate over your scenario and must reach a **unanimous** verdict (**Protocol 111**). The whole
exchange is shown live on a web dashboard, in one unified chat.

Each brain is a standard OpenAI Chat Completions client (`POST {base_url}/v1/chat/completions`)
with its persona injected as the `system` message, so any OpenAI-compatible endpoint works: local
Ollama (`/v1`), a subscription plan such as OpenCode Go, or a cloud provider. Local Ollama is
optional, not a hard dependency.

## Protocol 111 (behaviour)

- Every brain votes `AFFIRMATIVE` / `NEGATIVE` / `ABSTAIN` plus an `answer`, `reasoning` and a
  proposed tool action (`tool_name` + `args`).
- **3/3 unanimity** (same verdict and the same action) is required to act.
- A single **Balthasar NEGATIVE is a veto** — nothing executes.
- Any brain **HTTP error or timeout fails closed** (deliberation returns an error, nothing runs).
- Disagreement triggers re-deliberation rounds (peer dissent is shown) up to `consensus.max_rounds`;
  still no unanimity → `deadlock`.
- **Every call is one stateless turn**: the prompt tells the model it has no memory of earlier
  interactions and must judge only the scenario in this turn; no chat history is ever sent.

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
  model: "llama3.2:3b"                 # default model for every brain
  api_key_env: "OPENCODE_GO_API_KEY"   # env var holding the Bearer key; empty = no auth (local Ollama)
  timeout_ms: 120000                   # per-request HTTP timeout
  headers: {}                          # extra HTTP headers, e.g. x-opencode-session: "..."

consensus:
  max_rounds: 3

brains:
  melchior:
    model: "llama3.2:3b"
    grpc_addr: "127.0.0.1:50112"
  balthasar:
    model: "llama3.2:3b"
    grpc_addr: "127.0.0.1:50113"
  casper:
    model: "llama3.2:3b"
    grpc_addr: "127.0.0.1:50114"
  # any brain may override base_url, model, api_key_env, timeout_ms, headers

gateway:
  http_addr: ":8111"
  grpc_addr: ":50111"   # Decision gRPC; empty disables it

tools:
  expose: [notify_user, log_decision]      # fail-closed catalog advertised to the brains
  allowlist:
    - { name: notify_user, mode: auto }    # auto = run on unanimity; confirm = needs dashboard click
    - { name: log_decision, mode: auto }
  mcp_servers: []
```

- `base_url` may include `/v1` or omit it (`/v1/chat/completions` is appended when missing).
- `api_key_env` names an environment variable — the key is never in the YAML. Leave it empty for
  local Ollama. If it is set and the variable is missing, the call fails before any request.
- **OpenCode Go** (`https://opencode.ai/zen/go/v1`): requires a stable `x-opencode-session`
  header → put it in `runtime.headers` (or per brain). The client sends `User-Agent: magi/1.0`;
  model ids come from `GET {base_url}/v1/models`.

## Run locally

```sh
make build          # compiles the three brains + gateway into ./bin
make run            # starts all four processes (or: ./scripts/run.sh)
```

For local Ollama, start it first (`ollama serve`) and pull the configured model; for a hosted
endpoint set `runtime.base_url` + `api_key_env` (e.g. `export OPENCODE_GO_API_KEY=...`).
Then open **http://localhost:8111**. `Ctrl-C` stops everything.

## What runs

- Three gRPC brain services — ports `50112` / `50113` / `50114` (loopback)
- Gateway + dashboard — HTTP `:8111`, Decision gRPC `:50111`
- Personas live in `pkg/persona`; `BuildSystemPrompt` = persona body + the one-turn rule +
  Protocol 111 / verdict JSON contract, sent as the standard `system` message; the user turn
  opens with the one-turn reminder, then scenario, tool catalog and (on re-deliberation) peer
  dissent.

## Dashboard

- **Desktop (>=900px)**: the full trace — live graph of gateway ⇄ brains, packet inspector,
  per-brain cards, console and the chat.
- **Mobile (<900px, mobile-first)**: **one screen, all data visible** — the live chart on top, and
  one **unified chat** below (thread scrolls inside, input pinned at the bottom). Every text event
  is a chat message: round progress, `→ brain is thinking`, each agent's verdict **with its model**
  (`melchior · deepseek-v4.1-flash · AFFIRMATIVE · conf 99` + answer + reasoning + tool), the
  consensus answer, veto, deadlock, tool actions, notifications and errors. While running you see a
  `Magi are deliberating…` line and placeholder. Packet inspector, cards and console are
  desktop-only; the chart is the same in both layouts.
- **Touch targets**: buttons/inputs are >=44px on mobile (settings/save/close, Send, chart zoom
  controls); chart zoom controls sit top-right on mobile and the graph fits with extra padding so
  they never cover a node.

### Settings view

Click **settings** in the dashboard bar to pick a **model per agent** (Melchior, Balthasar, Casper
each have their own field, with the provider's model list from `GET /api/models` as suggestions)
and to edit `base_url`, default model, `api_key_env`, `timeout_ms` and the extra HTTP `headers`
(JSON, e.g. `{"x-opencode-session": "..."}`).

Saving validates the result (`config.Load` on a temp copy) and **atomically rewrites the active
config file** (`MAGI_CONFIG` / `magi.yaml`; comments in the YAML are not preserved). Each brain
**hot-reloads** its endpoint/model from the file on the next call (mtime signature) — no restart;
`/api/status` and the dashboard cards show the live model.

## HTTP API (gateway, port 8111)

| Method | Path | Purpose |
| --- | --- | --- |
| `POST` | `/api/deliberate` | Body `{"scenario": "..."}` → runs one full Protocol 111 pass and returns `{status, rounds, verdicts, answer, summary, executed, action}` |
| `GET` | `/api/status` | Per brain: `{name, model, ready}` (live model after hot reload) |
| `GET` | `/api/tools` | Full tool catalog (the exposed subset is what brains see) |
| `GET` | `/api/settings` | Runtime block + each brain's effective model + `config_path` |
| `PUT` | `/api/settings` | Partial update (`runtime`, `brains.<name>.model`); validates and writes the config file |
| `GET` | `/api/models` | Model ids from the provider (`GET {base_url}/v1/models`); `{models, error?}` |
| `GET` | `/ws` | WebSocket telemetry (`round_start`, `dispatch`, `verdict`, `consensus`, `veto`, `deadlock`, `action`, `notify`, `final`) |

Decision gRPC `:50111` exposes `magi.Decision/Decide` (text scenario in → verdict out).
Errors are JSON `{error}` with 400/500; deliberation failures return `502` with the error text.

## Run as services (Linux, systemd)

Build static binaries and lay out `/opt/magi`:

```sh
CGO_ENABLED=0 go build -o bin/melchior ./services/melchior   # same for balthasar, casper, gateway
# /opt/magi/{bin,gateway/static,magi.yaml,magi.env}   (magi.env: 600, holds OPENCODE_GO_API_KEY=...)
```

Unit (one per brain, same `ExecStart=/opt/magi/bin/<name>`; plus the gateway):

```ini
[Unit]
Description=MAGI brain melchior (Protocol 111)
After=network-online.target
Wants=network-online.target

[Service]
Type=simple
User=magi
Group=magi
WorkingDirectory=/opt/magi
EnvironmentFile=/opt/magi/magi.env
Environment=MAGI_CONFIG=/opt/magi/magi.yaml
Environment=MAGI_STATIC=/opt/magi/gateway/static
ExecStart=/opt/magi/bin/melchior
Restart=always
RestartSec=2
NoNewPrivileges=true
PrivateTmp=true

[Install]
WantedBy=multi-user.target
```

The gateway unit uses `ExecStart=/opt/magi/bin/gateway` and wants the three brain units.
`systemctl daemon-reload && systemctl enable --now magi-melchior magi-balthasar magi-casper
magi-gateway`. Logs: `journalctl -u magi-gateway`. Config changes: brains hot-reload; restart the
gateway for `runtime`/`tools` edits.

## Tests

```sh
go vet ./...
go test ./... -count=1
```

Highlights:

- `pkg/llm` — OpenAI client: request shape, Bearer from env, custom headers, `/v1` handling, HTTP
  error, timeout, missing key, no-choices, per-request model.
- `pkg/persona` — the one-turn rule + reminder text and their presence in every system prompt.
- `internal/brain` — persona as the `system` message, one-turn reminder opening the user turn,
  cold/stateless requests (exactly two messages, no history leak), parse/clamp, code-fence
  stripping, HTTP error, timeout, hot reload of the model from the config file.
- `internal/consensus` — Protocol 111 over mocked `/v1/chat/completions`: unanimity executes, a
  single veto blocks, timeout and HTTP 500 fail closed, per-brain system prompts.
- `gateway/settings_test.go` — per-brain model apply, round-trip to disk, invalid save rejected
  without touching the file, models list parsing/auth/headers.
- `internal/brain/brain_smoke_test.go` — live `LLM_SMOKE=1` smoke test (real endpoint).

## Project layout

```
gateway/            Fiber HTTP + WS dashboard, Decision gRPC, settings API, static/index.html
services/{melchior,balthasar,casper}/   tiny main()s calling internal/brain.Serve
internal/brain/     Brain gRPC server: system prompt, user turn, Chat Completions call, verdict parse
internal/consensus/ Protocol 111 orchestrator, gRPC brain client, scenario FIFO queue
internal/decision/  Decision gRPC service (Tesseract seam)
pkg/llm/            OpenAI-compatible Chat Completions client
pkg/persona/        the three personas + OneTurnRule/OneTurnReminder + verdict contract
pkg/config/         magi.yaml schema + endpoint resolution (runtime defaults, per-brain overrides)
pkg/tools/          tool registry (native builtins + MCP), expose list, execution modes
proto/ gen/         gRPC definitions/generated code;  scripts/ run.sh, watchdog.sh;  magi.yaml
```

## Make targets

`make setup` · `make build` · `make run` · `make test` · `make vet` · `make proto` · `make clean` ·
`make watchdog` · `make watchdog-start` · `make watchdog-stop` · `make watchdog-status`
