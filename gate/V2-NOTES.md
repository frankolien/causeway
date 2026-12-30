# Causeway gate, v2

Replaces `gate/` from the 30 Dec review file. Tested in a simulation only: two
hosts and four VMs as Linux namespaces, a bridge standing in for `virtax-net0`,
and userspace WireGuard. Not yet run on virtax, a real VM or kernel WireGuard.

## Order

1. Each host: `./prep-check.sh PEER_HOST`
2. From the machine with `vx`: `A_API=.. A_KEY=.. B_API=.. B_KEY=.. ./setup.sh`
3. Cluster B's host: `sudo ./stage0-delivery.sh B_VM_IP`
4. Both hosts: `sudo ./wg-setup.sh key`, swap the public keys, then the two
   `wg-setup.sh` commands that `setup.sh` printed. Open UDP 51820 between them.
5. From the machine with `vx`: `./gate.sh`
6. Clean up: `./cleanup.sh`, and `sudo ./cleanup.sh host` on each host

## What changed from v1

| v1 | v2 |
|---|---|
| Key was created only after the peer's key was demanded | `wg-setup.sh key` prints it first |
| `setup.sh` put stage 0 after the firewall, which blocked it | Stage 0 comes first, and passes after it too |
| Tunnel and route came up before the firewall; a firewall error left all VMs linked | Firewall loads first; an error stops the script with no tunnel |
| Isolation tests passed when the test itself could not run | Only "ran and got no answer" passes, with a live-link check after |
| 200 UDP datagrams in one burst overflowed the receiver | Paced |
| TCP clamp fixed at 1400, so TCP fragments on 1460-byte networks | Worked out from the MTU |
| TCP and isolation tested one way | Both ways, with an unlinked VM in each cluster |
| Firewall matched address blocks and all VM traffic | Matches `wg0` only, and blocks the peer from the host itself |

## Corrections for DESIGN.md

- **Names:** use the DNAT option, not `name_servers`. virtax forwards unknown
  names from a fresh socket of the worker's own (`worker/bin/src/dns.rs:466-476`),
  so a resolver behind it cannot tell which VM asked, and names could not be kept
  to the linked network.
- **MTU:** clamp = floor((underlay MTU - 60) / 16) * 16 - 40. That is 1400 at
  1500 and 1352 at 1460.
- **Isolation:** match on the `wg0` interface, not on address blocks.
- **Name sync over the tunnel** needs one allow rule in the `input` chain.

## Still unproven

- Delivery through virtax's own programs (stage 0 decides this)
- The default image, `nicolaka/netshoot`, booting as a virtax machine
- DNAT alongside virtax's DNS socket
