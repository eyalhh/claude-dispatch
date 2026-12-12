.PHONY: build test run install uninstall enable disable logs

build:
	go build -o bin/claude-dispatch ./cmd/claude-dispatch

test:
	go test -race ./...

# Run in the foreground against the example config (port 8642).
run:
	go run ./cmd/claude-dispatch -config config.example.yaml

# Build, seed ~/.config/claude-dispatch/config.yaml, start as a launchd agent.
# Export ZAI_API_KEY first: it's copied into the agent's environment.
install:
	scripts/install.sh install

uninstall:
	scripts/install.sh uninstall

# Point Claude Code at the proxy, add GLM to /model, install GLM subagents.
enable:
	scripts/claude-settings.sh enable

disable:
	scripts/claude-settings.sh disable

logs:
	tail -f ~/Library/Logs/claude-dispatch.log
