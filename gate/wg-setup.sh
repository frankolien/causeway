#!/usr/bin/env bash
# One side of the Causeway tunnel. Run as root on each worker.
#   sudo ./wg-setup.sh key     create the key if needed and print the public key
#   sudo ROLE=a|b PEER_ENDPOINT=HOST:51820 PEER_PUBKEY=KEY \
#        LINKED_LOCAL=ip[,ip] LINKED_REMOTE=ip[,ip] ./wg-setup.sh
# Optional: PORT (51820), UNDERLAY_MTU (default: the MTU towards the peer),
#           VIRTAX_DEV (virtax-net0)
# Order matters and fails closed: firewall, blackhole, tunnel, route.
set -euo pipefail
KEY=/etc/causeway/wg.key
command -v wg >/dev/null || { echo "install wireguard-tools first" >&2; exit 2; }
mkdir -p /etc/causeway; chmod 700 /etc/causeway
[[ -s $KEY ]] || (umask 077; wg genkey > "$KEY")
if [[ ${1:-} == key ]]; then wg pubkey < "$KEY"; exit 0; fi

: "${ROLE:?ROLE=a or ROLE=b}" "${PEER_PUBKEY:?}" "${PEER_ENDPOINT:?}" "${LINKED_LOCAL:?}" "${LINKED_REMOTE:?}"
PORT=${PORT:-51820}; VIRTAX_DEV=${VIRTAX_DEV:-virtax-net0}
case $ROLE in
  a) PEER_BLOCK=10.128.0.0/10 ;;
  b) PEER_BLOCK=10.64.0.0/10 ;;
  *) echo "ROLE must be a or b" >&2; exit 2 ;;
esac
if [[ -z ${UNDERLAY_MTU:-} ]]; then
  peer=$(getent ahostsv4 "${PEER_ENDPOINT%:*}" | awk 'NR==1{print $1}')
  dev=$(ip -4 route get "$peer" | grep -oP 'dev \K\S+' | head -n1)
  UNDERLAY_MTU=$(cat "/sys/class/net/$dev/mtu")
fi
# 60 bytes of outer headers; WireGuard pads the inner packet to 16 bytes.
MSS=$(( (UNDERLAY_MTU - 60) / 16 * 16 - 40 ))
(( MSS > 1410 )) && MSS=1410
echo "underlay MTU $UNDERLAY_MTU, TCP MSS clamp $MSS"

# 1. Firewall, replaced in one transaction. Whatever enters or leaves by wg0 is
#    dropped unless both ends are linked, whatever its addresses are.
nft -f - <<EOF
table inet causeway {}
delete table inet causeway
table inet causeway {
  counter blocked_out {}
  counter blocked_in {}
  set linked_local  { type ipv4_addr; elements = { $LINKED_LOCAL } }
  set linked_remote { type ipv4_addr; elements = { $LINKED_REMOTE } }
  chain forward {
    type filter hook forward priority filter - 10; policy accept;
    oifname "wg0" tcp flags syn tcp option maxseg size > $MSS tcp option maxseg size set $MSS
    iifname "wg0" tcp flags syn tcp option maxseg size > $MSS tcp option maxseg size set $MSS
    iifname "$VIRTAX_DEV" oifname "wg0" ip saddr @linked_local ip daddr @linked_remote accept
    iifname "wg0" oifname "$VIRTAX_DEV" ip saddr @linked_remote ip daddr @linked_local accept
    oifname "wg0" counter name blocked_out drop
    iifname "wg0" counter name blocked_in drop
  }
  # Nothing in the peer's cluster may reach this host itself through the tunnel.
  # Name sync will need one exception here.
  chain input {
    type filter hook input priority filter - 10; policy accept;
    iifname "wg0" counter name blocked_in drop
  }
}
EOF
# 2. Without wg0, traffic to the peer block dies here and never leaves in the clear.
ip route replace blackhole "$PEER_BLOCK" metric 42760
# 3. Tunnel. MTU 1450 = VM MTU; full-size UDP fragments outside.
ip link del wg0 2>/dev/null || true
ip link add wg0 type wireguard
ip link set wg0 mtu 1450
wg set wg0 private-key "$KEY" listen-port "$PORT" \
  peer "$PEER_PUBKEY" allowed-ips "$PEER_BLOCK" persistent-keepalive 25 endpoint "$PEER_ENDPOINT"
ip link set wg0 up
# 4. Route, last.
ip route replace "$PEER_BLOCK" dev wg0 metric 100
ip route show "$PEER_BLOCK"
echo "OK    tunnel configured; UDP $PORT must be open between the hosts"
