#!/usr/bin/env bash
# Launch the full Magi system: three brain services + the gateway.
# Ctrl-C stops all four. Needs a reachable OpenAI-compatible Chat Completions
# endpoint (local Ollama is optional — see magi.yaml runtime.base_url).
set -euo pipefail
cd "$(dirname "$0")/.."

: "${MAGI_CONFIG:=magi.yaml}"
: "${MAGI_STATIC:=gateway/static}"
export MAGI_CONFIG MAGI_STATIC

if [ ! -x bin/gateway ]; then
  echo "binaries missing — run 'make build' first" >&2
  exit 1
fi

pids=()
cleanup() {
  echo
  echo "stopping Magi..."
  for p in "${pids[@]:-}"; do kill "$p" 2>/dev/null || true; done
}
trap cleanup EXIT INT TERM

echo "starting brains..."
./bin/melchior &  pids+=($!)
./bin/balthasar & pids+=($!)
./bin/casper &    pids+=($!)
sleep 1
echo "starting gateway..."
./bin/gateway &   pids+=($!)

wait
