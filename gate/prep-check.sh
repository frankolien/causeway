#!/usr/bin/env bash
# Server prep checklist. Run ON each virtax host (worker), as a user with sudo.
# Usage: ./prep-check.sh [PEER_HOST_ADDRESS]
set -u
peer="${1:-}"
echo "== OS and arch =="
(lsb_release -ds 2>/dev/null || cat /etc/os-release | head -n 2); uname -m
echo "== Kernel (need 6.17 or later) =="
k=$(uname -r); echo "$k"
major=${k%%.*}; rest=${k#*.}; minor=${rest%%.*}
if (( major > 6 || (major == 6 && minor >= 17) )); then echo "PASS  kernel $k"; else echo "FAIL  kernel $k is older than 6.17"; fi
echo "== KVM =="
if [[ -e /dev/kvm ]]; then ls -l /dev/kvm; echo "PASS  /dev/kvm present"; else echo "FAIL  /dev/kvm missing"; fi
echo "== sudo =="
sudo -n true 2>/dev/null && echo "PASS  passwordless sudo" || echo "WARN  sudo needs a password"
echo "== Addresses and default route =="
ip -br -4 addr
ip -4 route show default
echo "== Public IP vs NAT =="
card_ip=$(ip -4 route get 1.1.1.1 2>/dev/null | awk '{for (i=1;i<=NF;i++) if ($i=="src") {print $(i+1); exit}}')
pub_ip=$(curl -fsS --max-time 5 https://api.ipify.org 2>/dev/null || true)
echo "card address: ${card_ip:-unknown}; address seen by the internet: ${pub_ip:-unknown}"
if [[ -n "$card_ip" && "$card_ip" == "$pub_ip" ]]; then
  echo "INFO  this host's card holds a public address"
elif [[ -n "$pub_ip" ]]; then
  echo "INFO  this host is behind NAT or its public address is not on the card"
else
  echo "INFO  could not learn the public address"
fi
if [[ -n "$peer" ]]; then
  echo "== Reachability to peer $peer =="
  ping -c 3 -W 2 "$peer" || echo "WARN  peer did not answer ping (may be filtered)"
  echo "== Path MTU to peer =="
  best=
  for size in 1500 1480 1460 1450 1440 1420 1400 1380 1280; do
    if ping -c 2 -M 'do' -s $((size - 28)) -W 2 "$peer" >/dev/null 2>&1; then best=$size; break; fi
  done
  if [[ -z $best ]]; then echo "WARN  could not measure it (is ping filtered?)"
  else echo "INFO  $best bytes. If the card's MTU is larger, pass UNDERLAY_MTU=$best to wg-setup.sh"; fi
fi
echo "== WireGuard, forwarding and firewall =="
command -v wg >/dev/null && echo "PASS  wg installed" || echo "FAIL  apt install wireguard-tools"
if sudo ip link add cwprobe type wireguard 2>/dev/null; then sudo ip link del cwprobe; echo "PASS  kernel WireGuard"; else echo "FAIL  kernel WireGuard missing"; fi
[[ $(sysctl -n net.ipv4.ip_forward) == 1 ]] && echo "PASS  ip_forward" || echo "FAIL  ip_forward is off"
[[ $(sysctl -n net.ipv4.conf.all.rp_filter) != 1 ]] && echo "PASS  rp_filter not strict" || echo "FAIL  net.ipv4.conf.all.rp_filter=1: virtax needs 0 or 2"
if sudo nft list ruleset 2>/dev/null | grep -q 'hook forward.*policy drop'; then echo "WARN  a forward chain has policy drop (Docker?): stage 0 will probably fail"; else echo "PASS  no forward chain drops by default"; fi
ip -br link show virtax-net0 2>/dev/null || echo "INFO  virtax-net0 not there yet (virtax not installed)"
