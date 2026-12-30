#!/usr/bin/env bash
# Thursday gate, direct path only. Run after setup.sh, stage 0 and wg-setup.sh.
set -uo pipefail
here=$(cd "$(dirname "$0")" && pwd)
source "$here/common.sh"
need vx; need jq
: "${A_API:?}" "${B_API:?}"
source "$here/state.env" || die "run setup.sh first"
: "${A_VM:?}" "${A_IP:?}" "${B_VM:?}" "${B_IP:?}" "${A_OTHER_VM:?}" "${A_OTHER_IP:?}" "${B_OTHER_VM:?}" "${B_OTHER_IP:?}"

info "Preflight: every VM answers exec and has the tools"
for x in "a $A_VM" "a $A_OTHER_VM" "b $B_VM" "b $B_OTHER_VM"; do
  read -r side m <<<"$x"
  vm "$side" "$m" sh -c 'command -v ping socat python3 sha256sum' >/dev/null || die "VM $m does not answer, or lacks ping, socat, python3 or sha256sum"
done

info "Stage 1: ping"
if vm a "$A_VM" ping -c 5 -W 2 "$B_IP"; then pass "ping A -> B"; else fail "ping A -> B"; fi
if vm b "$B_VM" ping -c 5 -W 2 "$A_IP"; then pass "ping B -> A"; else fail "ping B -> A"; fi

# tcp FROM_SIDE FROM_VM TO_SIDE TO_VM TO_IP LABEL
tcp() {
  local src dst
  info "Stage 2: 100 MB TCP $6"
  vm "$3" "$4" sh -c 'pkill socat; rm -f /tmp/recv.bin; nohup timeout 120 socat -u TCP-LISTEN:9000,reuseaddr OPEN:/tmp/recv.bin,creat,trunc </dev/null >/tmp/socat.log 2>&1 &'
  sleep 1
  src=$(vm "$1" "$2" sh -c 'dd if=/dev/urandom of=/tmp/send.bin bs=1M count=100 2>/dev/null; sha256sum </tmp/send.bin' | cut -c1-64)
  if ! vm "$1" "$2" timeout 100 socat -u OPEN:/tmp/send.bin "TCP:$5:9000"; then fail "100 MB TCP $6 did not complete"; return; fi
  sleep 2
  dst=$(vm "$3" "$4" sh -c 'sha256sum </tmp/recv.bin' | cut -c1-64)
  echo "sent $src"; echo "got  $dst"
  if [[ ${#src} -eq 64 && $src == "$dst" ]]; then pass "100 MB TCP $6, sha256 matches"; else fail "100 MB TCP $6, sha256 differs"; fi
}
tcp a "$A_VM" b "$B_VM" "$B_IP" "A -> B"
tcp b "$B_VM" a "$A_VM" "$A_IP" "B -> A"

info "Stage 3: 200 full-size UDP datagrams (1422 + 28 = 1450 bytes), paced"
vm b "$B_VM" sh -c 'pkill socat; rm -f /tmp/udp.bin; nohup timeout 20 socat -u UDP-RECV:9001 OPEN:/tmp/udp.bin,creat,trunc </dev/null >/tmp/udp.log 2>&1 &'
sleep 1
vm a "$A_VM" python3 -c "
import socket, time
s = socket.socket(socket.AF_INET, socket.SOCK_DGRAM)
for _ in range(200):
    s.sendto(bytes(1422), ('$B_IP', 9001)); time.sleep(0.005)"
sleep 2
got=$(vm b "$B_VM" sh -c 'wc -c </tmp/udp.bin' | tr -dc 0-9)
if [[ ${got:-0} -eq 284400 ]]; then pass "full-size UDP, 200 of 200"; else fail "full-size UDP, $(( ${got:-0} / 1422 )) of 200"; fi
if vm a "$A_VM" ping -c 3 -M 'do' -s 1422 -W 2 "$B_IP"; then pass "1450-byte DF ping"; else fail "1450-byte DF ping"; fi

info "Stage 4: isolation"
# ping exits 1 only when it ran and nobody answered. Any other failure proves nothing.
blocked() {
  vm "$1" "$2" ping -c 2 -W 2 "$3" >/dev/null 2>&1
  case $? in 1) pass "blocked: $4" ;; 0) fail "REACHED: $4" ;; *) fail "test did not run: $4" ;; esac
}
blocked a "$A_OTHER_VM" "$B_IP"       "unlinked A -> linked B"
blocked b "$B_VM"       "$A_OTHER_IP" "linked B -> unlinked A"
blocked a "$A_VM"       "$B_OTHER_IP" "linked A -> unlinked B"
blocked b "$B_OTHER_VM" "$A_IP"       "unlinked B -> linked A"
blocked a "$A_OTHER_VM" "$B_OTHER_IP" "unlinked A -> unlinked B"
if vm a "$A_VM" ping -c 1 -W 2 "$B_IP" >/dev/null; then pass "link still up after the blocked tests"; else fail "link went down: the blocked results prove nothing"; fi
summary
