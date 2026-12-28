#!/usr/bin/env bash
# Magi watchdog: bring up only what's down, detached, then exit. Safe to run
# repeatedly (launchd every 60s). Healthy processes are left untouched.
set -uo pipefail
cd "$(dirname "$0")/.."

: "${MAGI_CONFIG:=magi.yaml}"
: "${MAGI_STATIC:=gateway/static}"
: "${OLLAMA_URL:=http://localhost:11434}"
export MAGI_CONFIG MAGI_STATIC

log() { echo "[$(date '+%H:%M:%S')] watchdog: $*"; }

listening() { lsof -iTCP:"$1" -sTCP:LISTEN -n -P >/dev/null 2>&1; }

start() { # name port binary
  local name=$1 port=$2 bin=$3
  listening "$port" && return 0
  log "$name (:$port) down — starting"
  nohup "./$bin" >>"/tmp/magi-$name.log" 2>&1 &
  for _ in $(seq 1 40); do listening "$port" && return 0; sleep 0.25; done
  log "$name did not come up on :$port (see /tmp/magi-$name.log)"
}

# Local Ollama is optional: Magi talks to any OpenAI-compatible endpoint
# (magi.yaml runtime.base_url). Set MAGI_ENSURE_OLLAMA=1 to also keep a local
# Ollama daemon running.
ensure_ollama() {
  curl -s -m 2 "$OLLAMA_URL/api/tags" >/dev/null 2>&1 && return 0
  log "ollama unreachable — starting"
  brew services start ollama >/dev/null 2>&1 || nohup ollama serve >>/tmp/magi-ollama.log 2>&1 &
  for _ in $(seq 1 40); do
    curl -s -m 2 "$OLLAMA_URL/api/tags" >/dev/null 2>&1 && return 0
    sleep 0.5
  done
  log "ollama still unreachable at $OLLAMA_URL — brains will fail to answer"
}

[ -x bin/gateway ] || { log "binaries missing — building"; make -s build || exit 0; }

if [ "${MAGI_ENSURE_OLLAMA:-0}" = "1" ]; then
  ensure_ollama
fi

start melchior  50112 bin/melchior
start balthasar 50113 bin/balthasar
start casper    50114 bin/casper
start gateway   50111 bin/gateway
