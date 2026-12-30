#!/usr/bin/env bash
# Stage 0: can the host deliver a packet from outside the cluster's block into a VM?
# Run as root on cluster B's worker. The source lives in a separate namespace:
# if the host owned it, virtax would drop the VM's reply.
# Usage: sudo ./stage0-delivery.sh 10.128.0.2
set -euo pipefail
VM_B=${1:?usage: stage0-delivery.sh VM_B_ADDRESS}
SRC=10.64.200.1
cleanup() { ip netns del cwfar 2>/dev/null || true; ip link del cwt0 2>/dev/null || true; }
trap cleanup EXIT
cleanup
ip netns add cwfar
ip link add cwt0 type veth peer name cwt1 netns cwfar
ip addr add 192.0.2.1/32 dev cwt0
ip link set cwt0 up
ip route add $SRC/32 dev cwt0
ip -n cwfar addr add $SRC/32 dev cwt1
ip -n cwfar link set cwt1 up
ip -n cwfar route add 192.0.2.1/32 dev cwt1
ip -n cwfar route add default via 192.0.2.1 dev cwt1
ip route get "$VM_B"
if ip netns exec cwfar ping -c 3 -W 2 "$VM_B"; then
  echo "PASS  stage 0: VM $VM_B answered $SRC"; exit 0
fi
echo "FAIL  stage 0: no reply from VM $VM_B. Host state:"
sysctl net.ipv4.ip_forward net.ipv4.conf.all.rp_filter net.ipv4.conf.cwt0.rp_filter net.ipv4.conf.virtax-net0.rp_filter || true
ip route show dev virtax-net0 || true
echo "-- forward chains (Docker sets policy drop):"
nft list ruleset 2>/dev/null | grep -A5 'hook forward' || true
echo "Next: tcpdump -ni virtax-net0 icmp   (request only = VM or virtax; neither = host firewall)"
exit 1
