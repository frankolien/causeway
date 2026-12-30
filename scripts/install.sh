#!/usr/bin/env bash
# Causeway one-command idempotent installer & configurator.
# Usage:
#   sudo ./scripts/install.sh <config-file>
#   sudo ./scripts/install.sh key      # generate /etc/wireguard/causeway.key if absent and print pubkey
set -euo pipefail

REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"

if [[ ${1:-} == "key" ]]; then
  mkdir -p /etc/wireguard
  chmod 700 /etc/wireguard
  if [[ ! -s /etc/wireguard/causeway.key ]]; then
    (umask 077; wg genkey > /etc/wireguard/causeway.key)
  fi
  wg pubkey < /etc/wireguard/causeway.key
  exit 0
fi

if [[ $# -lt 1 ]]; then
  echo "Usage: sudo $0 <causeway.conf>" >&2
  echo "       sudo $0 key" >&2
  exit 2
fi

CFG="$1"
[[ -f "$CFG" ]] || { echo "ERROR: config file not found: $CFG" >&2; exit 2; }
[[ $EUID -eq 0 ]] || { echo "ERROR: must run as root (try sudo $0 $CFG)" >&2; exit 1; }

# Build causewayd if Go is available and source is present
if [[ ! -x /usr/local/bin/causewayd ]] || { command -v go >/dev/null && [[ -d "$REPO_ROOT/causewayd" ]]; }; then
  if command -v go >/dev/null && [[ -d "$REPO_ROOT/causewayd" ]]; then
    echo "[install.sh] building causewayd..."
    (cd "$REPO_ROOT/causewayd" && go build -o /usr/local/bin/causewayd .)
  elif [[ -x "$REPO_ROOT/causewayd/causewayd" ]]; then
    install -m 0755 "$REPO_ROOT/causewayd/causewayd" /usr/local/bin/causewayd
  else
    echo "ERROR: /usr/local/bin/causewayd not found and Go is not installed" >&2
    exit 1
  fi
fi

ln -sf /usr/local/bin/causewayd /usr/local/bin/causeway
exec /usr/local/bin/causeway up "$CFG"
