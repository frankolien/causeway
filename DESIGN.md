# Causeway design (revised 30 Dec 2026, 20:17 WAT, against virtax source bb0563d)

Deadline: Sat 2 Jan 2027, 23:59 CET (same clock as Lagos). Submit by about 20:00 WAT on 2 Jan.

Causeway links one named virtax network in cluster A to one named virtax network in cluster B. Unmodified VMs reach each other by private address and by name, nothing is installed inside either VM, and every unlinked network stays blocked in both directions. The virtax-specific core is live name sync, two-way isolation, and connections that survive a path failure.

This revision replaces the earlier hook design. That design attached a Causeway program last on each VM tap. It cannot work: virtax's tap program ends allowed outbound packets with a redirect, which ends the tcx chain (see below).

Source paths are relative to the virtax repository at commit bb0563d. Anything not confirmed in the source is marked **unverified**. Nothing here has been run on a live cluster.

## What the source says

| Finding | Where |
| - | - |
| Allowed outbound packets end as `Decision::Host`, which calls `bpf_redirect(config.device, BPF_F_INGRESS)`. Redirects to another tap use `bpf_redirect`. Both end the tcx chain, so a program attached after virtax's on the tap never sees those packets. | worker/ebpf/src/decision.rs:57-63, 162-165, 172-175; deliver.rs:57-63, 92-95 |
| `config.device` is `virtax-net0` (`DEVICE`). | worker/network/src/network.rs:31 |
| A packet a machine sends to an address that is not a net in this cluster, not the gateway and not a node goes through the egress rules and then `deliver::to_the_host`. | worker/ebpf/src/machine.rs:154-178, 179-207, 215-218, 263 |
| For a packet that opens a connection (TCP SYN, ICMP), virtax looks up the host route from virtax-net0. If the host owns the address or has no route, the packet is dropped as a node. Otherwise it goes on. | worker/ebpf/src/machine.rs:208-213; worker/ebpf/src/nodes.rs:108-132 |
| UDP is treated as `MayAnswer`, not `Opens`, so the route lookup above is only for openings. | worker/ebpf/src/nodes.rs:27-33 |
| Egress: no entry means deny; `everything` allows; rules use first match, and unmatched traffic is allowed. So a default VM may send to 10.128.0.0/10 unless its rules deny it. | worker/ebpf/src/egress.rs:27-49 |
| Masquerade applies only on the outside card: `oifname "{card}" ip saddr @nets masquerade`. Traffic leaving by wg0 is not masqueraded. | worker/network/src/outside.rs:31, 130-143 |
| Each VM address has a host route such as `10.64.0.2 dev virtax-net0 proto 157 scope link`. virtax marks its own routes with protocol 157. | worker/network/src/netlink.rs:23-25, 569-581; installer/src/one_host_tests.rs:19 |
| `from_this_host` is attached on egress of virtax-net0, last. | worker/network/src/network.rs:603-606 |
| `from_this_host` drops non-IPv4, looks up the destination in the nets map (drop if missing), records node-opened flows, and delivers to the net. It does not check the source address or the source network. | worker/ebpf/src/from_this_host.rs:12-46 |
| Delivery rewrites the Ethernet destination to the VM's MAC and the source to the gateway's MAC, then redirects to the VM tap. | worker/ebpf/src/deliver.rs:81-96 |
| The installer turns on IPv4 forwarding. | installer/src/forward_tests.rs:51-56 |
| `MachineCreated` carries only `string machine = 1`. `Cluster.Events` is a stream. | control/api/proto/virtax/control/cluster.proto:20, 139, 163-165 |
| The worker answers DNS at the gateway on port 53. A name of the asker's own network is answered; any other name is forwarded to the cluster's name servers. Answers use TTL 5. | worker/bin/src/dns.rs:23-24, 262-293, 712-727, 984-1007 |
| Guest init writes the name servers it is given into resolv.conf, and the worker gives each net its gateway. | guest/init/src/nets/mod.rs:931-946; worker/bin/src/inside.rs:197 |
| Kernel WireGuard sets `skb->ignore_df = 1` and passes df 0 to `udp_tunnel_xmit_skb`, so outer packets are not marked DF and can be fragmented. Its default MTU is 1500 minus overhead. | Linux drivers/net/wireguard/socket.c:84-87; drivers/net/wireguard/device.c:296; net/ipv4/ip_tunnel_core.c:89 |

## Goals

1. A VM on the linked network in A can ping, run TCP and send full-size UDP to a VM on the linked network in B, and back.
2. A VM on any other network cannot reach, or be reached from, the linked network on the other side. The demo shows this block both ways.
3. virtax's egress rules and node guard still apply to traffic leaving a VM.
4. A VM created in B is reachable by name from A within seconds, with nothing installed in the VMs.
5. A TCP connection survives the direct path failing and traffic moving to a relay.

## Non-goals

- Changing virtax, its kernel module or its eBPF programs.
- Custom eBPF or offload handling in the MVP.
- IPv6.
- Live-migration survival across clusters (stretch; needs a third server).

## Data path

Cluster A keeps the default machine block 10.64.0.0/10. Cluster B is installed with `addresses = "10.128.0.0/10"`, so its gateway and DNS are 10.128.0.1.

```mermaid
flowchart LR
  VMA["VM A on linked network"] --> TAP["virtax tap program: egress rules, node guard"]
  TAP -- "redirect to virtax-net0 ingress" --> N0A["virtax-net0 on A"]
  N0A --> RT["host route 10.128.0.0/10 dev wg0"]
  RT --> WG["kernel WireGuard wg0"]
  WG -- "encrypted UDP" --> WGB["wg0 on B"]
  WGB --> RTB["host route to VM B dev virtax-net0"]
  RTB --> FH["from_this_host on virtax-net0 egress"]
  FH --> VMB["VM B on linked network"]
```

### A to B, step by step

1. VM A sends to 10.128.x.x. virtax's tap program sees a destination that is not a net in A, not the gateway and not a node, checks A's egress rules, and redirects the packet to virtax-net0 ingress (machine.rs:215-218, 263; decision.rs:57-63).
2. The host routes it. With `10.128.0.0/10 dev wg0` it goes to wg0. Without that route it would follow the default route and be masqueraded on the outside card.
3. wg0 encrypts and sends it to B. If the encrypted packet is larger than the underlay MTU, it is fragmented, because WireGuard does not set DF.
4. On B, wg0 decrypts it. The host route for VM B's address sends it out virtax-net0.
5. `from_this_host` on virtax-net0 egress finds VM B in the nets map and delivers it to B's tap (from_this_host.rs:26-45).

B to A is the same in reverse.

### The key question: outbound to the other block, and inbound from wg0

- **Outbound NAT:** masquerade only matches the outside card (outside.rs:130-143), so packets routed to wg0 keep VM A's source address. Confirmed in source.
- **Egress:** a VM with default egress may send to 10.128.0.0/10 (egress.rs:27-35). A VM with rules is judged by them. Confirmed in source.
- **Node guard on openings:** ping and TCP SYN to the peer block are dropped if the host has no route for that block, because the lookup then treats the destination as the host's own (nodes.rs:108-132; machine.rs:208-213). So the route to the peer block must exist before the gate. A blackhole route also counts as a route, but then drops the packet. **Unverified** on a live host.
- **Inbound from wg0:** `from_this_host` checks only the destination (from_this_host.rs:22-28). A source in 10.64.0.0/10 arriving on B, whose own block is 10.128.0.0/10, is not rejected by that program. Confirmed in source. Whether the kernel drops it earlier (rp_filter on wg0 or virtax-net0) or a FORWARD policy drops it is **unverified**. Stage 0 tests this.

**New top risk:** stage 0 fails because of host forwarding, rp_filter, or a FORWARD drop policy (for example Docker's), not because of virtax. Second risk: the node guard drops openings to the peer block when the route is missing.

## Tunnel and MTU

- Kernel WireGuard for the gate. boringtun only if NAT traversal later needs userspace.
- wg0 MTU 1450, equal to the VM MTU, so full-size VM packets are not rejected by the tunnel. The outer packet is about 1450 + 60 = 1510 bytes on IPv4 and fragments. Source shows WireGuard does not set DF, so fragmentation is allowed. Fragments can be dropped by some networks; say so in the README.
- TCP MSS clamp at 1400 on the forward path, both directions, with nftables `tcp flags syn tcp option maxseg size set 1400`. TCP then stays under the outer limit and is not fragmented.
- No custom eBPF and no offload work in the MVP. Kernel forwarding and WireGuard handle segmentation and checksums. **Unverified** on a live host.

## Isolation (both directions, our job)

`from_this_host` does not check networks, so a packet from A delivered on B is not checked against B's networks. Causeway adds an nftables table `inet causeway` with a forward chain:

- Allow from the linked VM addresses in A to the linked VM addresses in B, and the reverse.
- Drop everything else between the two blocks, in both directions.
- Use address sets filled from the link config and kept current by the control plane.

The sets hold VM addresses, so a new VM on the linked network is added when it appears, and a removed VM is taken out.

Leak protection: add `blackhole 10.128.0.0/10 metric 42760` on A and `blackhole 10.64.0.0/10 metric 42760` on B. The wg route has a lower metric. If wg0 goes down and its route disappears, the blackhole drops the traffic instead of letting it leave by the default route unencrypted.

## Names

- Watch `Cluster.Events` on each cluster. `MachineCreated` carries only the machine id (cluster.proto:163-165), so call `Machine.Get` (or `vx machine get --json`) afterwards to learn its network, addresses and names. Do the same on phase changes, moves and removals.
- Each daemon sends its linked network's members (address and names) to the peer over the tunnel.
- VMs send DNS to their gateway (inside.rs:197). The gateway answers names of the asker's own network and forwards other names to the cluster's name servers (dns.rs:262-293).
- Plan: run Causeway's resolver on each worker and set it as the cluster's `name_servers`, so forwarded questions for remote names reach it. Problem: forwarded questions leave from the worker, so the resolver may not see which VM asked, and per-network isolation of names is then hard. **Unverified** what source address forwarded questions carry.
- Alternative: nftables DNAT of DNS questions to the gateway, port 53, to a Causeway resolver port, which sees the VM's own source address, answers remote names only for askers on the linked network, and forwards everything else to the gateway unchanged. **Unverified** whether this works alongside virtax's DNS socket.
- Target: new VM in B reachable by name from A within a few seconds. virtax's own answers use TTL 5 (dns.rs:24).

## NAT traversal and relay (last)

- If both servers have public addresses, put one behind a test NAT with a network namespace and nftables masquerade, and say so in the README.
- WireGuard roams to a peer's new endpoint when it receives an authenticated packet from it. Use that for path changes.
- Relay: a UDP forwarder that forwards encrypted WireGuard packets. It cannot read them.
- Measure whether a TCP connection survives the switch.

## Failure modes

| Failure | Effect | Handling |
| - | - | - |
| No route to peer block | Openings dropped by node guard | Add wg route and blackhole before testing |
| FORWARD policy drop or rp_filter | Stage 0 fails | Check `nft list ruleset`, `sysctl net.ipv4.conf.all.rp_filter` and per-device rp_filter |
| wg0 down | Traffic could leak | Blackhole route |
| Unlinked VM reaches peer | Isolation broken | nftables sets; test both directions |
| Event missed | Stale names | Re-list machines every few seconds |
| Fragments dropped on path | Full-size UDP lost | Report; TCP works through MSS clamp |

## Stack

For the gate: kernel WireGuard, iproute2, nftables, bash. For the control plane: Rust with the virtax Rust SDK or gRPC for Events and Machine.Get, and a small DNS responder.

## Work order

| When (WAT) | Work | Done when |
| - | - | - |
| Wed 30 Dec night | Request servers; install A default, B with `addresses = "10.128.0.0/10"` | A VM boots in each |
| Thu 31 Dec morning | Stage 0 netns delivery test on B | VM B answers ping from 10.64.200.1 |
| Thu 31 Dec afternoon | wg0, routes, blackhole, nftables isolation, MSS clamp | Tunnel up |
| Thu 31 Dec evening | Gate: ping, 100 MB TCP sha256, full-size UDP, DF ping, blocked networks both ways | All PASS, or fallback |
| Fri 1 Jan | Event-driven name sync, isolation with new and removed VMs | New VM in B reachable by name from A within seconds |
| Fri 1 Jan night | Test NAT, relay, path failure | TCP survives path change |
| Sat 2 Jan | Benchmarks, README, video, submit by about 20:00 | Submitted |

## Fallback if Thursday fails

UDP only: capture UDP, including UDX, take rolling points before the traffic window, fork the latest earlier point onto an isolated network, and replay the datagrams into the fork with a measured reproduction rate. Leave TCP out, because a fork's old TCP connections have no other end. virtax-cut already preserves in-flight UDP across forks, so the difference must be replaying recorded external UDP and decoding UDX.

## Prior art

dengjzy/braid is a P2P overlay that gives each device one private IP and can switch paths when a link fails. Tailscale and WireGuard provide encrypted tunnels and relays. Causeway's difference is virtax integration: named-network linking, virtax's checks kept in force, two-way isolation, and names synced from each cluster's API.

---

## Locked corrections (30 Dec, after a simulated two-cluster test)

These win over anything above that disagrees. The gate scripts are v2: all 12 checks passed three times in a row in the simulation. See `gate/V2-NOTES.md`.

- **Names:** DNAT the VMs' DNS queries on the worker, and don't register Causeway as a `name_servers` upstream. virtax forwards unknown names from a fresh socket of the worker's own (`worker/bin/src/dns.rs:466-476`), so a resolver behind it can't tell which VM asked or keep names private to the linked network.
- **MSS clamp:** floor((underlay MTU - 60) / 16) * 16 - 40. That gives 1400 on a 1500-byte link and 1352 on a 1460-byte one (GCP).
- **Isolation:** match on the `wg0` interface, not address blocks. Block the peer from reaching the host itself, and add one `input` allow rule for name sync over the tunnel.
- **Order:** firewall first, then the tunnel and routes. A firewall error stops setup with no tunnel up. Stage 0 runs before wg-setup.
- **Still unproven on real virtax:** stage 0 delivery, `nicolaka/netshoot` booting as a machine, and DNAT alongside virtax's DNS socket.

---

## Live cross-cloud deployment, blind relay, and path failover (30 Dec, verified)

### Live topology

| Role | Host | Region / Cloud | External IP | Internal IP | Virtax Block | Tunnel IP (`wg0`) |
| - | - | - | - | - | - | - |
| Cluster A (responder) | `causeway-a` (`n2-standard-2`) | GCP `europe-west1-b` (Belgium) | `34.156.6.238` (static) | `10.132.0.2` | `10.64.0.0/10` | `169.254.200.1/30` |
| Cluster B (initiator, behind NAT) | `fra-probe` (boxd, `6.18.0-boxd7`) | boxd `fra` (Frankfurt) | `67.213.121.191` (egress NAT) | `10.33.155.74` | `172.20.0.0/14` | `169.254.200.2/30` |
| Blind UDP Relay | `causeway-b` (`e2-small`) | GCP `europe-west1-b` (Belgium) | `34.14.84.190` (static) | `10.132.0.3` | — | — |

- `wg0` MTU is `1392` (MSS clamp `1352`), BBR enabled on both hosts.
- Note for boxd-to-boxd peers: `boxd machine proxy add --raw --udp --vm <vm> --port 51820` allocates a public UDP forward (`<vm>.boxd.sh:<port>`), so two boxd clusters can connect directly without a relay. `causeway-relay` remains necessary for arbitrary dual-NAT peers and as an automatic failover path when a direct path drops.

### Blind UDP relay (`relay/causeway-relay`)

- Listens on UDP `51821` (GCP firewall `causeway-relay` restricts ingress strictly to `67.213.121.191/32` and `34.156.6.238/32`, plus `--allow-ips` in-process).
- Completely blind to WireGuard keys and payloads: forwards raw UDP datagrams between Peer A and Peer B slots without inspecting or decrypting WireGuard frames.
- Supports both pre-seeded static endpoints (`--peer-a=34.156.6.238:51820`) with dynamic NAT-port learning for Peer B, and a non-colliding `CWREG|<A|B>|<token>` registration handshake on the same UDP port for dual-NAT setups (WireGuard headers always start with `0x01..0x04, 0x00, 0x00, 0x00`).
- Exposes `GET http://127.0.0.1:7455/stats` with live packet/byte counters and learned endpoints.

### Automatic path failover & failback (`causewayd/path.go` + `causeway path`)

- Runs on the initiating peer (`fra-probe`) inside `causewayd`, probing `GET http://169.254.200.1:7453/ping` over `wg0` every `500ms` (`450ms` timeout) — reusing the existing `tcp dport 7453` nftables rule.
- Reads `wg show wg0 dump` for live kernel endpoint, latest handshake age, and rx/tx byte counters; exposes `GET /path` and `POST /path/switch?mode=direct|relay|auto` on `127.0.0.1:7454` with CLI `causeway path <status|direct|relay|auto>`.
- **Failover:** after 4 consecutive missed probes (~2.0 s), switches the peer endpoint via `wg set wg0 peer <pubkey> endpoint 34.14.84.190:51821` and fires an immediate probe. Kernel WireGuard roaming on `causeway-a` automatically updates its endpoint from `67.213.121.191:51820` to `34.14.84.190:51821` within one RTT (~27 ms).
- **Failback:** every `10s` while on relay, probes the direct endpoint. Crucially, after a probe succeeds, `causewayd` verifies via `wg show wg0 dump` that the kernel endpoint is actually pinned to the direct endpoint (preventing false failback when an in-flight relayed packet from the responder causes WireGuard to roam back to the relay).
- **Live proof (30 Dec):** 350-message TCP counter stream (100 ms interval) from `cw-1` (boxd FRA) to `cw-1` (GCP Belgium) over `cw-1.fra.causeway` survived an `nft` drop of UDP 51820 with **350/350 messages delivered, 0 sequence gaps**, a single **3448.1 ms** pause on failover (including TCP RTO), and **zero pause (>350 ms) / zero dropped pings** on automatic failback. Direct RTT: `12.3–12.8 ms`; relayed RTT: `13.2–13.8 ms`.
