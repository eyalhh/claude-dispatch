#!/usr/bin/env bash
# enable:  point Claude Code at claude-dispatch (ANTHROPIC_BASE_URL), add the GLM
#          models to /model, and install the GLM subagents in ~/.claude/agents.
# disable: undo exactly those changes.
# Both back up ~/.claude/settings.json first.
set -euo pipefail

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
SETTINGS="$HOME/.claude/settings.json"
AGENTS_DIR="$HOME/.claude/agents"
CONFIG="$HOME/.config/claude-dispatch/config.yaml"
PICKER="$ROOT/claude/model-picker.json"

addr="$( [[ -f "$CONFIG" ]] && awk '/^listen:/{print $2}' "$CONFIG" || true )"
URL="http://${addr:-127.0.0.1:8642}"

# Rewrite settings.json in place (keeps symlinks and permissions).
edit_settings() {
  mkdir -p "$(dirname "$SETTINGS")"
  [[ -f "$SETTINGS" ]] || echo '{}' >"$SETTINGS"
  cp "$SETTINGS" "$SETTINGS.bak-$(date +%Y%m%d-%H%M%S)"
  local tmp
  tmp="$(mktemp)"
  jq "$@" "$SETTINGS" >"$tmp"
  cat "$tmp" >"$SETTINGS"
  rm -f "$tmp"
}

enable() {
  if ! curl -fsS "$URL/health" >/dev/null 2>&1; then
    echo "claude-dispatch is not answering on $URL. Run 'make install' first:" >&2
    echo "with ANTHROPIC_BASE_URL set and the proxy down, Claude Code can't reach any model." >&2
    exit 1
  fi
  edit_settings --arg url "$URL" --slurpfile opts "$PICKER" '
    ($opts[0] | map(.model)) as $ours
    | .env = ((.env // {}) + {ANTHROPIC_BASE_URL: $url})
    | .modelPicker = ((.modelPicker // {})
        | .options = (((.options // []) | map(select(.model as $m | $ours | index($m) | not))) + $opts[0]))'
  mkdir -p "$AGENTS_DIR"
  cp "$ROOT"/claude/agents/*.md "$AGENTS_DIR/"
  if jq -e '.availableModels' "$SETTINGS" >/dev/null 2>&1; then
    echo "Note: availableModels is set in $SETTINGS; add the glm-* IDs to it or they'll be filtered out."
  fi
  echo "Enabled: Claude Code now goes through $URL. New sessions pick it up."
}

disable() {
  edit_settings --arg url "$URL" --slurpfile opts "$PICKER" '
    ($opts[0] | map(.model)) as $ours
    | if .env.ANTHROPIC_BASE_URL == $url then del(.env.ANTHROPIC_BASE_URL) else . end
    | if .env == {} then del(.env) else . end
    | if .modelPicker then
        .modelPicker.options = ((.modelPicker.options // []) | map(select(.model as $m | $ours | index($m) | not)))
        | if .modelPicker.options == [] then del(.modelPicker.options) else . end
        | if .modelPicker == {} then del(.modelPicker) else . end
      else . end'
  for f in "$ROOT"/claude/agents/*.md; do
    rm -f "$AGENTS_DIR/$(basename "$f")"
  done
  echo "Disabled: Claude Code talks to Anthropic directly again (new sessions)."
}

case "${1:-}" in
  enable) enable ;;
  disable) disable ;;
  *) echo "usage: $0 enable|disable" >&2; exit 2 ;;
esac
