#!/usr/bin/env bash
# Causeway cross-cluster WireGuard link teardown (idempotent).
# Run as root on each virtax host.
#
# Usage:
#   sudo ./teardown.sh              remove wg0, routes, and nftables table (keeps key)
#   sudo ./teardown.sh --purge-key  also delete /etc/wireguard/causeway.key
set -euo pipefail

STATE_BLOCK=/etc/causeway/peer-block
KEY=/etc/wireguard/causeway.key

# Collect peer blocks to remove
blocks=()
if [[ -s $STATE_BLOCK ]]; then
  blocks+=("$(cat "$STATE_BLOCK")")
fi
blocks+=(10.64.0.0/10 172.16.0.0/12 172.20.0.0/14 10.128.0.0/10)

# Remove wg0 first (drops its routes automatically, then clean blackholes)
ip link del wg0 2>/dev/null || true

for b in "${blocks[@]}"; do
  ip route del "$b" dev wg0 metric 100 2>/dev/null || true
  ip route del blackhole "$b" metric 42760 2>/dev/null || true
done

nft delete table inet causeway 2>/dev/null || true
rm -f "$STATE_BLOCK"

if [[ ${1:-} == "--purge-key" ]]; then
  rm -f "$KEY"
  echo "OK    Causeway link torn down (key purged)"
else
  echo "OK    Causeway link torn down (key kept in $KEY)"
fi
