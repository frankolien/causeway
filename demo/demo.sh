#!/usr/bin/env bash
# Launch a 4-pane tmux layout + read-only live dashboard tunnel for recording the 3-minute Causeway demo.
# Usage: ./demo/demo.sh
# Requires: tmux, ssh key at ~/.ssh/causeway, boxd CLI + ~/.secrets/cw-boxd.key
set -euo pipefail

SESSION="causeway-demo"
SSH_KEY="${CAUSEWAY_SSH_KEY:-$HOME/.ssh/causeway}"
A_IP="${CAUSEWAY_A_IP:-34.156.6.238}"
RELAY_IP="${CAUSEWAY_RELAY_IP:-34.14.84.190}"
DASH_LOCAL_PORT="${CAUSEWAY_DASH_PORT:-8088}"
DASH_REMOTE_PORT="${CAUSEWAY_DASH_REMOTE_PORT:-7456}"
BOXD_BIN="${BOXD_BIN:-$HOME/.local/bin/boxd}"
BOXD_KEY="${BOXD_KEY_FILE:-$HOME/.secrets/cw-boxd.key}"

if ! command -v tmux >/dev/null 2>&1; then
  echo "tmux is required. Install tmux or follow demo/RUNBOOK.md manually." >&2
  exit 1
fi

# Start read-only live dashboard SSH tunnel (127.0.0.1:$DASH_LOCAL_PORT -> A:127.0.0.1:$DASH_REMOTE_PORT)
pkill -f "L ${DASH_LOCAL_PORT}:127.0.0.1:${DASH_REMOTE_PORT}" 2>/dev/null || true
ssh -i "$SSH_KEY" -o ExitOnForwardFailure=yes -o ServerAliveInterval=30 -f -N \
  -L "${DASH_LOCAL_PORT}:127.0.0.1:${DASH_REMOTE_PORT}" "hi@${A_IP}" || true
echo "Causeway live dashboard: http://127.0.0.1:${DASH_LOCAL_PORT}"

tmux kill-session -t "$SESSION" 2>/dev/null || true

# Pane 0 (top-left): Cluster A (GCP Belgium)
tmux new-session -d -s "$SESSION" -n demo "ssh -i '$SSH_KEY' hi@'$A_IP'"

# Pane 1 (top-right): Cluster FRA (boxd Frankfurt)
tmux split-window -h -t "$SESSION:0.0" "BOXD_TOKEN=$(cat '$BOXD_KEY') '$BOXD_BIN' --region fra machine ssh fra-probe || bash"

# Pane 2 (bottom-left): Cluster A live stream pane
tmux split-window -v -t "$SESSION:0.0" "ssh -i '$SSH_KEY' hi@'$A_IP'"

# Pane 3 (bottom-right): Relay stats watcher on causeway-b
tmux split-window -v -t "$SESSION:0.1" "ssh -i '$SSH_KEY' hi@'$RELAY_IP' 'watch -n 1 "curl -s http://127.0.0.1:7455/stats"'"

tmux select-layout -t "$SESSION:0" tiled
tmux set-option -t "$SESSION" pane-border-status top
tmux select-pane -t "$SESSION:0.0" -T "Cluster A (GCP Belgium 34.156.6.238) | Dashboard: http://127.0.0.1:${DASH_LOCAL_PORT}"
tmux select-pane -t "$SESSION:0.1" -T "Cluster FRA (boxd Frankfurt)"
tmux select-pane -t "$SESSION:0.2" -T "Live TCP Stream / Ping (A -> FRA)"
tmux select-pane -t "$SESSION:0.3" -T "Blind Relay (causeway-b 34.14.84.190:51821)"

exec tmux attach -t "$SESSION"
