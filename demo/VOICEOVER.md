# Causeway: Demo Video Narration Script

This is the narration of the submitted demo video (v3, 2:55, 1920x1080). The
voice is HeyGen "Annie - Lifelike". The footage is the live dashboard recorded
on 31 December 2026 against the GCP Belgium and boxd Frankfurt clusters; the
numbers for that take are in
[`docs/results/rerecord-2026-12-31.md`](../docs/results/rerecord-2026-12-31.md).
Every number spoken or shown in the video matches that footage, except where a
line says otherwise.

Repository: https://github.com/frankolien/causeway

| Scene | Time | Content |
|---|---|---|
| 1. Hook | 0:00 - 0:17 | Title card with headline numbers from the 31 Dec take |
| 2. Problem | 0:17 - 0:31 | Two virtax clusters with no shared reachability |
| 3. Architecture | 0:31 - 0:53 | Packet path grounded in the virtax source |
| 4. Name sync | 0:53 - 1:14 | Live recording: `cw-live` created and removed on FRA |
| 5. Isolation and speed | 1:14 - 1:42 | Live recording: direct path, isolation; gate throughput |
| 6. Failover | 1:42 - 2:08 | Live recording: firewall drop, relay failover, failback |
| 7. Move | 2:08 - 2:42 | Live recording: `causeway move` FRA to GCP and back |
| 8. Close | 2:42 - 2:55 | Results card and repository URL |

---

## Scene 1: Hook (0:00 - 0:17)

**Visual:** Title card. Link stats: RTT 11.19 ms, TCP 796 Mbps (gate result).
Headline stats: name sync 25.9 ms, failover pause 0.78 s, cross-cloud move 2.51 s,
leaked packets 0.

> Causeway links two independent virtax clusters across different clouds and NAT into one encrypted, fail-closed network, with automatic failover and live cross-cloud VM moves. Everything you are about to see is real, measured live between boxd Frankfurt and Google Cloud Belgium.

## Scene 2: Problem (0:17 - 0:31)

**Visual:** Cluster FRA (172.20.0.0/14, behind egress NAT) and Cluster A
(10.64.0.0/10), with separate Raft planes, private CIDRs, no shared DNS.

> A single virtax cluster is fast and clean, but two clusters in different clouds cannot see each other. They have separate Raft control planes, separate private CIDRs, no shared DNS, and at least one side sits behind egress NAT.

## Scene 3: Architecture (0:31 - 0:53)

**Visual:** Packet path from the guest VM tap through virtax eBPF
(`bpf_redirect`) to `virtax-net0`, host routing into `wg0`, and the peer
cluster. DNS DNAT and event sync notes with virtax source references.

> Reading the virtax source shows where to hook in. Allowed VM packets end with a BPF redirect onto virtax-net0 on the host. So Causeway does not touch the guest or fork virtax. A Linux host route sends the peer block straight into kernel WireGuard, and DNS uses DNAT on the worker because virtax forwards queries from its own socket.

## Scene 4: Name Sync (0:53 - 1:14)

**Visual:** Live dashboard recording. FRA creates `cw-live` (172.20.0.5); the
event timeline shows the remote sync at 25.9 ms. After removal, the delete sync
shows 23.3 ms. Chips: create 25.9 ms, delete 23.3 ms, resolved record 172.20.0.5.

> Name sync is event-driven. Causeway watches virtax Cluster Events. Because MachineCreated carries only an ID, it fetches the machine over Machine Get and pushes the record across the tunnel. A new VM on boxd Frankfurt becomes resolvable from Google Cloud in 25.9 milliseconds, and disappears in 23.3 milliseconds when deleted.

## Scene 5: Isolation and Speed (1:14 - 1:42)

**Visual:** Live dashboard on the direct path. Chips: unlinked VM 100% drop,
tunnel-down blackhole 0 leaked, 100 MiB TCP 795.9 Mbps, full-size UDP 200/200.
The throughput and UDP figures are from the 30 December gate run
([`docs/results/gate-regression.txt`](../docs/results/gate-regression.txt)).

> Only machines on the linked virtax network cross the tunnel. Unlinked VMs are dropped by nftables with live drop counters and receive no remote DNS. If WireGuard goes down, a blackhole route stops any packet from leaking onto the underlay. Across the link, 100 megabyte TCP transfers verify SHA-256 at up to 796 megabits per second, and full-size UDP passes 200 of 200 datagrams.

## Scene 6: Failover (1:42 - 2:08)

**Visual:** Live dashboard recording. An nftables drop on FRA moves the path to
the blind UDP relay (amber), then automatic failback to direct. Chips: 330/330,
failover pause 0.78 s, failback pause 0 ms, RTT overhead +1.1 ms. The 0 ms
failback pause comes from the 30 December take
([`docs/results/failover-continuity.txt`](../docs/results/failover-continuity.txt));
the 31 December re-record did not measure it separately.

> When the direct path breaks, Causeway fails over automatically to a blind UDP relay that forwards encrypted WireGuard packets without ever seeing the keys. Under a live firewall drop, a 330-message TCP stream survived with zero gaps and a single 0.78 second pause. Direct round-trip time is 11.4 milliseconds; the relay adds just 1.1 milliseconds, and failback pauses for zero milliseconds.

## Scene 7: Move (2:08 - 2:42)

**Visual:** Live dashboard recording of `causeway move ledger` from FRA to GCP
and back. The dashboard shows downtime 2.51 s and 2.63 s. Chips: total downtime
2.51 s, state continuity 39 -> 40 -> 43, 2 MiB SHA-256, private pool + CPUID.

> Finally, causeway move migrates a running stateful service across clouds and CPU vendors, from AMD on boxd Frankfurt to Intel on Google Cloud and back. Because virtax Points stay in each cluster's private storage and AMD and Intel KVM states are incompatible, Causeway captures a virtax Point for rollback, ships the guest state SHA-256 verified over WireGuard, and flips ledger dot causeway in 0.1 milliseconds. Total downtime is 2.51 seconds, and the counter picks up at 40 right where it left off at 39.

## Scene 8: Close (2:42 - 2:55)

**Visual:** Results card: cross-cloud RTT 11.19 ms (12.5 ms via relay), TCP
795.9 Mbps, name sync 25.9 ms create and 23.3 ms delete, relay failover 0.78 s
(330/330), stateful move 2.51 s, fail-closed leaks 0 packets. Repository
`github.com/frankolien/causeway`.

> One command brings the mesh up, with a live dashboard backed by real kernel counters and virtax events. Two clouds, two CPU vendors, zero leaked packets. Causeway, built on virtax.
