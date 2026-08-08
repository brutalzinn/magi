BASE = llama3.2:3b
BIN = bin
MODULE = magi
ROOT := $(shell pwd)
PLIST := $(HOME)/Library/LaunchAgents/com.magi.watchdog.plist

.PHONY: setup build models run test vet proto clean \
        watchdog watchdog-start watchdog-stop watchdog-status

# One-shot local setup: pull the base model, build the three persona models, compile binaries.
setup: models build
	@echo "setup complete — start 'ollama serve', then run: make run"

build:
	@mkdir -p $(BIN)
	go build -o $(BIN)/melchior ./services/melchior
	go build -o $(BIN)/balthasar ./services/balthasar
	go build -o $(BIN)/casper ./services/casper
	go build -o $(BIN)/gateway ./gateway
	@echo "built -> $(BIN)/"

models:
	ollama pull $(BASE)
	ollama create melchior  -f Modelfile.melchior
	ollama create balthasar -f Modelfile.balthasar
	ollama create casper    -f Modelfile.casper

run: build
	./scripts/run.sh

test:
	go test ./...

vet:
	go vet ./...

proto:
	protoc --go_out=. --go_opt=module=$(MODULE) \
	  --go-grpc_out=. --go-grpc_opt=module=$(MODULE) proto/magi.proto

clean:
	rm -rf $(BIN)

# Bring up only what's down, detached (used by launchd). Safe to run repeatedly.
watchdog: build
	./scripts/watchdog.sh

# Install + load a launchd agent that runs the watchdog every 60s (survives logout).
watchdog-start:
	@printf '%s\n' \
		'<?xml version="1.0" encoding="UTF-8"?>' \
		'<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">' \
		'<plist version="1.0"><dict>' \
		'  <key>Label</key><string>com.magi.watchdog</string>' \
		'  <key>ProgramArguments</key><array><string>/usr/bin/make</string><string>-C</string><string>$(ROOT)</string><string>watchdog</string></array>' \
		'  <key>StartInterval</key><integer>60</integer>' \
		'  <key>RunAtLoad</key><true/>' \
		'  <key>AbandonProcessGroup</key><true/>' \
		'  <key>StandardOutPath</key><string>/tmp/magi-watchdog.log</string>' \
		'  <key>StandardErrorPath</key><string>/tmp/magi-watchdog.log</string>' \
		'  <key>EnvironmentVariables</key><dict><key>PATH</key><string>/opt/homebrew/bin:/usr/local/bin:/usr/bin:/bin:/usr/sbin:/sbin</string></dict>' \
		'</dict></plist>' > $(PLIST)
	@launchctl unload $(PLIST) 2>/dev/null || true
	@launchctl load $(PLIST) && echo "Watchdog enabled (auto-restart every 60s) — log: /tmp/magi-watchdog.log"

watchdog-stop:
	@launchctl unload $(PLIST) 2>/dev/null || true
	@rm -f $(PLIST)
	@echo "Watchdog disabled"

watchdog-status:
	@launchctl list com.magi.watchdog 2>/dev/null && echo "Watchdog: running" || echo "Watchdog: not loaded"
