#!/usr/bin/env bash
# Shared helpers for the Causeway gate. Source this file.
# vx flags and JSON fields checked against virtax bb0563d (cli/src, worker/try).
RESULTS=()
pass() { echo "PASS  $*"; RESULTS+=("PASS  $*"); }
fail() { echo "FAIL  $*"; RESULTS+=("FAIL  $*"); }
info() { echo "INFO  $*"; }
die()  { echo "ERROR $*" >&2; exit 2; }
summary() {
  echo; echo "===== Causeway gate summary ====="
  local bad=0 r
  for r in "${RESULTS[@]}"; do echo "$r"; [[ "$r" == FAIL* ]] && bad=1; done
  if [[ $bad -eq 0 ]]; then echo "GATE: PASS"; else echo "GATE: FAIL"; fi
  return $bad
}
need() { command -v "$1" >/dev/null 2>&1 || die "missing command: $1"; }
# on a|b ARGS...   run vx against one cluster
on() {
  local side=$1; shift
  if [[ $side == a ]]; then VIRTAX_API=$A_API VIRTAX_API_KEY=${A_KEY:-} vx "$@"
  else VIRTAX_API=$B_API VIRTAX_API_KEY=${B_KEY:-} vx "$@"; fi
}
# vm a|b MACHINE CMD...   run a command inside a VM
vm() { local side=$1 machine=$2; shift 2; on "$side" machine exec --no-terminal "$machine" -- "$@"; }
vm_ip() {
  on "$1" machine get "$2" --json |
    jq -er '.shape.devices[] | select(.kind == "net" and .name == "eth0") | .address'
}
