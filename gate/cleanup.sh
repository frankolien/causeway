#!/usr/bin/env bash
# Remove whatever setup.sh recorded in state.env.
# On each host as well:  sudo ./cleanup.sh host
set -uo pipefail
here=$(cd "$(dirname "$0")" && pwd)
if [[ ${1:-} == host ]]; then
  ip link del wg0 2>/dev/null
  for b in 10.64.0.0/10 10.128.0.0/10; do ip route del blackhole "$b" metric 42760 2>/dev/null; done
  nft delete table inet causeway 2>/dev/null
  echo "host cleaned (key kept in /etc/causeway)"; exit 0
fi
source "$here/common.sh"
: "${A_API:?}" "${B_API:?}"
source "$here/state.env" || exit 1
bad=0
for x in "a A" "a A_OTHER" "b B" "b B_OTHER"; do
  read -r side p <<<"$x"
  m=${p}_VM; d=${p}_DISK; n=${p}_NET
  if [[ -n ${!m:-} ]]; then on "$side" machine stop "${!m}" --force --wait; on "$side" machine remove "${!m}" --disks all || bad=1
  elif [[ -n ${!d:-} ]]; then on "$side" disk remove "${!d}" || bad=1; fi
  if [[ -n ${!n:-} ]]; then on "$side" network remove "${!n}" || bad=1; fi
done
if [[ $bad -eq 0 ]]; then rm -f "$here/state.env"; else echo "something was not removed: state.env kept" >&2; exit 1; fi
