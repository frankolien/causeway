#!/usr/bin/env bash
# Create the gate VMs: one linked and one unlinked VM in each cluster.
# Run from the machine where vx can reach both clusters.
#   A_API, A_KEY   cluster A (default block 10.64.0.0/10)
#   B_API, B_KEY   cluster B (installed with addresses = "10.128.0.0/10")
#   IMAGE          image with ping, socat, sha256sum, python3
#                  (default nicolaka/netshoot; not yet booted on virtax)
# Every id is written to state.env as soon as it exists, so cleanup.sh works
# after a partial failure.
set -euo pipefail
here=$(cd "$(dirname "$0")" && pwd)
source "$here/common.sh"
need vx; need jq
: "${A_API:?}" "${B_API:?}"
IMAGE=${IMAGE:-docker.io/nicolaka/netshoot:latest}
state=$here/state.env
[[ -e $state ]] && die "$state exists: run cleanup.sh first"
: > "$state"
keep() { [[ -n $2 && $2 != null ]] || die "no value for $1"; echo "$1=$2" >> "$state"; echo "  $1=$2"; }

# make SIDE PREFIX NETWORK_NAME VM_NAME DNS_NAME
make() {
  local side=$1 p=$2 net disk m ip
  net=$(on "$side" network create --name "$3" --json | jq -er .id);            keep "${p}_NET" "$net"
  disk=$(on "$side" disk from-image "$IMAGE" --name "$4-boot" --json | jq -er .id); keep "${p}_DISK" "$disk"
  on "$side" disk wait "$disk" >/dev/null
  m=$(on "$side" machine create "$disk" --name "$4" --memory 1G --net "eth0=$net" \
        --known-as "eth0=$5" --wait --json --command sleep -- 86400 | jq -er .id); keep "${p}_VM" "$m"
  ip=$(vm_ip "$side" "$m");                                                   keep "${p}_IP" "$ip"
}
make a A       cw-a-link  cw-a-1 a1
make a A_OTHER cw-a-other cw-a-2 a2
make b B       cw-b-link  cw-b-1 b1
make b B_OTHER cw-b-other cw-b-2 b2
source "$state"
cat <<EOF

Next, in this order:
 1. on B:     sudo ./stage0-delivery.sh $B_IP
 2. on both:  sudo ./wg-setup.sh key            (prints that host's public key)
 3. on A:     sudo ROLE=a PEER_ENDPOINT=<B host>:51820 PEER_PUBKEY=<B key> LINKED_LOCAL=$A_IP LINKED_REMOTE=$B_IP ./wg-setup.sh
    on B:     sudo ROLE=b PEER_ENDPOINT=<A host>:51820 PEER_PUBKEY=<A key> LINKED_LOCAL=$B_IP LINKED_REMOTE=$A_IP ./wg-setup.sh
 4. here:     ./gate.sh
EOF
