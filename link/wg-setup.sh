#!/usr/bin/env bash
# Causeway cross-cluster WireGuard link setup (idempotent, fail-closed, NAT-aware).
# Run as root on each virtax host.
#
# Usage:
#   sudo ./wg-setup.sh key
#       Generate /etc/wireguard/causeway.key if absent and print its public key.
#
#   sudo ROLE=a|b PEER_PUBKEY=KEY [PEER_ENDPOINT=HOST:51820] \
#        PEER_BLOCK=CIDR LINKED_LOCAL=ip[,ip] LINKED_REMOTE=ip[,ip] ./wg-setup.sh
#
# Optional env vars:
#   PEER_BLOCK     CIDR routed through wg0 (default: a=172.16.0.0/12, b=10.64.0.0/10)
#   PEER_ENDPOINT  Peer HOST:PORT; omit for dynamic NAT responder mode
#   KEEPALIVE      PersistentKeepalive seconds (default: 25 when PEER_ENDPOINT set, 0 otherwise)
#   PORT           WireGuard UDP listen port (default: 51820)
#   WG_MTU         wg0 interface MTU (default: derived from UNDERLAY_MTU, capped at 1450)
#   UNDERLAY_MTU   Underlay path MTU toward peer (default: auto-detected from route)
#   VIRTAX_DEV     Host virtax net device (default: virtax-net0)
#   WG_LOCAL_IP    Host /30 address on wg0 for causewayd peer sync (e.g. 169.254.200.1/30)
#   WG_PEER_IP     Peer host IP on wg0 (e.g. 169.254.200.2)
#   SYNC_PORT      causewayd sync HTTP port over wg0 (default: 7453)
#   VIRTAX_GW      virtax gateway/DNS IP for DNAT (auto-detected from VIRTAX_DEV if unset)
#   DNS_DNAT_PORT  causewayd local DNS port (default: 5353; set 0 to disable DNAT)
set -euo pipefail

KEY=/etc/wireguard/causeway.key
STATE_BLOCK=/etc/causeway/peer-block

command -v wg  >/dev/null || { echo "ERROR: wireguard-tools (wg) not installed" >&2; exit 2; }
command -v nft >/dev/null || { echo "ERROR: nftables (nft) not installed" >&2; exit 2; }

mkdir -p /etc/causeway /etc/wireguard
chmod 700 /etc/causeway /etc/wireguard
if [[ ! -s $KEY && -s /etc/causeway/wg.key ]]; then
  mv /etc/causeway/wg.key "$KEY"
  chmod 600 "$KEY"
fi
if [[ ! -s $KEY ]]; then
  (umask 077; wg genkey > "$KEY")
fi

if [[ ${1:-} == "key" ]]; then
  wg pubkey < "$KEY"
  exit 0
fi

: "${ROLE:?ROLE=a or ROLE=b}"
: "${PEER_PUBKEY:?PEER_PUBKEY required}"
: "${LINKED_LOCAL:?LINKED_LOCAL=ip[,ip] required}"
: "${LINKED_REMOTE:?LINKED_REMOTE=ip[,ip] required}"

PEER_ENDPOINT=${PEER_ENDPOINT:-}
PORT=${PORT:-51820}
VIRTAX_DEV=${VIRTAX_DEV:-virtax-net0}
WG_LOCAL_IP=${WG_LOCAL_IP:-}
WG_PEER_IP=${WG_PEER_IP:-}
SYNC_PORT=${SYNC_PORT:-7453}
DNS_DNAT_PORT=${DNS_DNAT_PORT:-5353}

if [[ -z ${PEER_BLOCK:-} ]]; then
  case $ROLE in
    a) PEER_BLOCK=172.16.0.0/12 ;;
    b) PEER_BLOCK=10.64.0.0/10 ;;
    *) echo "ERROR: ROLE must be a or b" >&2; exit 2 ;;
  esac
fi

if [[ -z ${VIRTAX_GW:-} ]]; then
  VIRTAX_GW=$(ip -4 -o addr show dev "$VIRTAX_DEV" 2>/dev/null | awk 'NR==1{split($4,a,"/"); print a[1]}')
fi

if [[ -z ${UNDERLAY_MTU:-} ]]; then
  if [[ -n $PEER_ENDPOINT ]]; then
    peer_host=${PEER_ENDPOINT%:*}
    peer_ip=$(getent ahostsv4 "$peer_host" | awk 'NR==1{print $1}')
    [[ -n $peer_ip ]] || { echo "ERROR: cannot resolve $peer_host" >&2; exit 2; }
    dev=$(ip -4 route get "$peer_ip" | grep -oP 'dev \K\S+' | head -n1)
  else
    dev=$(ip -4 route show default | grep -oP 'dev \K\S+' | head -n1)
  fi
  [[ -n $dev ]] || { echo "ERROR: cannot determine underlay route device" >&2; exit 2; }
  UNDERLAY_MTU=$(cat "/sys/class/net/$dev/mtu")
fi

# 60 bytes outer headers (IPv4 20 + UDP 8 + WireGuard 32); WG pads inner packet to 16 bytes.
MAX_WG_MTU=$(( (UNDERLAY_MTU - 60) / 16 * 16 ))
if [[ -z ${WG_MTU:-} ]]; then
  WG_MTU=$MAX_WG_MTU
  (( WG_MTU > 1450 )) && WG_MTU=1450
fi
MSS=$(( (UNDERLAY_MTU - 60) / 16 * 16 - 40 ))
MAX_MSS=$(( WG_MTU - 40 ))
(( MSS > MAX_MSS )) && MSS=$MAX_MSS

if [[ -z ${KEEPALIVE:-} ]]; then
  if [[ -n $PEER_ENDPOINT ]]; then
    KEEPALIVE=25
  else
    KEEPALIVE=0
  fi
fi

echo "INFO  role=$ROLE peer_block=$PEER_BLOCK underlay_mtu=$UNDERLAY_MTU wg_mtu=$WG_MTU tcp_mss=$MSS endpoint=${PEER_ENDPOINT:-dynamic} keepalive=$KEEPALIVE wg_local=${WG_LOCAL_IP:-none} virtax_gw=${VIRTAX_GW:-none}"

# Build optional input allow rule for causewayd peer sync over wg0
SYNC_ALLOW=""
if [[ -n $WG_LOCAL_IP && -n $WG_PEER_IP ]]; then
  WG_LOCAL_PLAIN=${WG_LOCAL_IP%/*}
  SYNC_ALLOW="    iifname \"wg0\" ip saddr $WG_PEER_IP ip daddr $WG_LOCAL_PLAIN ct state established,related accept
    iifname \"wg0\" ip saddr $WG_PEER_IP ip daddr $WG_LOCAL_PLAIN tcp dport $SYNC_PORT accept"
fi

# Build optional DNS DNAT chain for linked VMs
DNS_DNAT_CHAIN=""
if [[ -n $VIRTAX_GW && $DNS_DNAT_PORT != "0" ]]; then
  DNS_DNAT_CHAIN="
  chain dns_dnat {
    type nat hook prerouting priority dstnat - 10; policy accept;
    iifname "$VIRTAX_DEV" ip saddr @linked_local ip daddr $VIRTAX_GW udp dport 53 dnat ip to $VIRTAX_GW:$DNS_DNAT_PORT
    iifname "$VIRTAX_DEV" ip saddr @linked_local ip daddr $VIRTAX_GW tcp dport 53 dnat ip to $VIRTAX_GW:$DNS_DNAT_PORT
  }"
fi

# 1. Firewall loaded atomically BEFORE tunnel comes up.
RULES=/etc/causeway/rules.nft
cat > "$RULES" <<EOF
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

  chain input {
    type filter hook input priority filter - 10; policy accept;
$SYNC_ALLOW
    iifname "wg0" counter name blocked_in drop
  }
$DNS_DNAT_CHAIN
}
EOF
chmod 600 "$RULES"
nft -f "$RULES"

# If Docker is running (iptables FORWARD policy DROP), allow wg0 <-> VIRTAX_DEV in DOCKER-USER.
if command -v iptables >/dev/null && iptables -n -L DOCKER-USER >/dev/null 2>&1; then
  iptables -C DOCKER-USER -i "$VIRTAX_DEV" -o wg0 -j ACCEPT 2>/dev/null || iptables -I DOCKER-USER 1 -i "$VIRTAX_DEV" -o wg0 -j ACCEPT
  iptables -C DOCKER-USER -i wg0 -o "$VIRTAX_DEV" -j ACCEPT 2>/dev/null || iptables -I DOCKER-USER 1 -i wg0 -o "$VIRTAX_DEV" -j ACCEPT
fi

# 2. Blackhole fallback route so peer block never leaks out underlay when wg0 is down.
echo "$PEER_BLOCK" > "$STATE_BLOCK"
ip route replace blackhole "$PEER_BLOCK" metric 42760

# 3. Kernel WireGuard interface.
ALLOWED="$PEER_BLOCK"
if [[ -n $WG_PEER_IP ]]; then
  ALLOWED="$ALLOWED,$WG_PEER_IP/32"
fi

ip link del wg0 2>/dev/null || true
ip link add wg0 type wireguard
ip link set wg0 mtu "$WG_MTU"
if [[ -n $WG_LOCAL_IP ]]; then
  ip addr add "$WG_LOCAL_IP" dev wg0
fi
wg_args=(wg set wg0 private-key "$KEY" listen-port "$PORT" peer "$PEER_PUBKEY" allowed-ips "$ALLOWED")
if [[ $KEEPALIVE -gt 0 ]]; then
  wg_args+=(persistent-keepalive "$KEEPALIVE")
fi
if [[ -n $PEER_ENDPOINT ]]; then
  wg_args+=(endpoint "$PEER_ENDPOINT")
fi
"${wg_args[@]}"
ip link set wg0 up

# 4. Active route through wg0, installed last.
ip route replace "$PEER_BLOCK" dev wg0 metric 100

echo "INFO  routes for $PEER_BLOCK:"
ip route show "$PEER_BLOCK"
echo "OK    Causeway tunnel wg0 up (UDP $PORT -> ${PEER_ENDPOINT:-dynamic})"
