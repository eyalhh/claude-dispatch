#!/usr/bin/env bash
# install:   build claude-dispatch, seed its config, run it as a launchd user agent.
# uninstall: stop the agent and remove the binary and plist (config is kept).
set -euo pipefail

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
LABEL="dev.claude-dispatch"
BIN="$HOME/.local/bin/claude-dispatch"
CONFIG="$HOME/.config/claude-dispatch/config.yaml"
PLIST="$HOME/Library/LaunchAgents/$LABEL.plist"
LOG="$HOME/Library/Logs/claude-dispatch.log"
DOMAIN="gui/$(id -u)"

stop_agent() {
  if launchctl print "$DOMAIN/$LABEL" >/dev/null 2>&1; then
    launchctl bootout "$DOMAIN/$LABEL" || true
    sleep 1
  fi
}

install() {
  mkdir -p "$(dirname "$BIN")" "$(dirname "$CONFIG")" "$(dirname "$PLIST")" "$(dirname "$LOG")"
  (cd "$ROOT" && go build -o "$BIN" ./cmd/claude-dispatch)
  echo "Built $BIN"

  if [[ ! -f "$CONFIG" ]]; then
    cp "$ROOT/config.example.yaml" "$CONFIG"
    echo "Created $CONFIG"
  fi

  # launchd doesn't see your shell's env, so copy the provider key vars
  # (api_key_env in the config) from the current shell into the plist.
  local env_xml="" var val
  for var in $(awk '/api_key_env:/{print $2}' "$CONFIG"); do
    val="${!var:-}"
    if [[ -z "$val" ]]; then
      echo "Warning: \$$var is not set in this shell; requests needing it will fail until you export it and rerun 'make install'." >&2
      continue
    fi
    val="${val//&/&amp;}"; val="${val//</&lt;}"; val="${val//>/&gt;}"
    env_xml+="    <key>$var</key><string>$val</string>"$'\n'
  done

  umask 077
  cat >"$PLIST" <<EOF
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
  <key>Label</key><string>$LABEL</string>
  <key>ProgramArguments</key>
  <array>
    <string>$BIN</string>
    <string>-config</string>
    <string>$CONFIG</string>
  </array>
  <key>EnvironmentVariables</key>
  <dict>
$env_xml  </dict>
  <key>RunAtLoad</key><true/>
  <key>KeepAlive</key><true/>
  <key>StandardOutPath</key><string>$LOG</string>
  <key>StandardErrorPath</key><string>$LOG</string>
</dict>
</plist>
EOF
  chmod 600 "$PLIST"

  stop_agent
  launchctl bootstrap "$DOMAIN" "$PLIST"

  local addr
  addr="$(awk '/^listen:/{print $2}' "$CONFIG")"
  addr="${addr:-127.0.0.1:8642}"
  for _ in $(seq 20); do
    if curl -fsS "http://$addr/health" >/dev/null 2>&1; then
      echo "claude-dispatch is running on http://$addr (logs: $LOG)"
      return
    fi
    sleep 0.25
  done
  echo "claude-dispatch did not become healthy; check $LOG" >&2
  exit 1
}

uninstall() {
  stop_agent
  rm -f "$PLIST" "$BIN"
  echo "Removed the launchd agent and binary. Config kept at $CONFIG."
}

case "${1:-install}" in
  install) install ;;
  uninstall) uninstall ;;
  *) echo "usage: $0 [install|uninstall]" >&2; exit 2 ;;
esac
