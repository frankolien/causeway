# Causeway

**Cross-cluster networking, event-driven DNS, and sub-second blind-relay failover for [virtax](https://github.com/boxd-sh/virtax).**

Repository: [github.com/frankolien/causeway](https://github.com/frankolien/causeway) · virtax holiday hackathon entry

Causeway links independent virtax clusters across clouds and NAT boundaries without modifying virtax or guest VMs:
- **Unmodified VMs reach each other by name** (`<machine>.<cluster>.causeway`, e.g. `cw-1.fra.causeway` from GCP Belgium to boxd Frankfurt).
- **Two-way network isolation holds across clusters** — only VMs attached to the linked virtax network can resolve remote names or exchange packets; unlinked VMs are dropped at the host with fail-closed nftables sets and counters.
- **Live TCP connections survive path loss** — when the direct WireGuard path breaks, `causewayd` detects the outage in ~360 ms, switches to a blind UDP relay (`causeway-relay`) that never sees keys, roams the responder in 1 RTT, and automatically fails back when direct connectivity returns.

---

## Architecture

```mermaid
flowchart LR
  subgraph ClusterA["Cluster A (e.g. GCP Belgium, 10.64.0.0/10)"]
    VMA["VM (cw-1)
10.64.0.2"] -->|"tap"| EBPFA["virtax eBPF
bpf_redirect"]
    EBPFA --> NETA["virtax-net0
10.64.0.1"]
    NETA -->|"dns_dnat :53->:5353
(@linked_local only)"| DA["causewayd
DNS + Events + Sync"]
    NETA -->|"host route
172.20.0.0/14
nft @linked_*"| WGA["wg0 (MTU 1392)
169.254.200.1"]
    DA <-->|"HTTP /peer /ping
wg0:7453"| WGA
  end

  subgraph Underlay["Internet / NAT"]
    DIRECT["Direct UDP 51820
(12.6 ms RTT)"]
    RELAY["causeway-relay
Blind UDP 51821
(13.6 ms RTT)"]
  end

  subgraph ClusterB["Cluster FRA (e.g. boxd Frankfurt behind NAT, 172.20.0.0/14)"]
    WGB["wg0 (MTU 1392)
169.254.200.2"] -->|"host route
10.64.0.0/10
nft @linked_*"| NETB["virtax-net0
172.20.0.1"]
    NETB --> EBPFB["virtax eBPF"]
    EBPFB -->|"tap"| VMB["VM (cw-1)
172.20.0.2"]
    DB["causewayd
DNS + Events + Path"] <-->|"HTTP /peer /ping
wg0:7453"| WGB
    NETB -->|"dns_dnat :53->:5353"| DB
  end

  WGA <-->|"direct path"| DIRECT
  DIRECT <-->|"NAT traversal"| WGB
  WGA -.->|"failover path"| RELAY
  RELAY -.->|"failover path"| WGB
```

### Components

| Path | Role |
|---|---|
| `causewayd/` | Go daemon, CLI (`causeway up`, `causeway status`, `causeway path`, `causeway move`), and embedded read-only live dashboard (`causewayd/ui/` on `127.0.0.1:7456`). Watches virtax `Cluster/Events`, syncs linked VM records and live events over `wg0:7453`, updates nftables `@linked_local` / `@linked_remote`, serves `.causeway` DNS on `:5353`, and runs the active path failover controller. |
| `relay/` | `causeway-relay`: ~200-line blind UDP forwarder for WireGuard ciphertexts. Pairs two clusters without holding private keys or decrypting packets; exposes `/stats` on `127.0.0.1:7455`. |
| `scripts/install.sh` | One-command idempotent installer that builds/installs `causewayd`, symlinks `/usr/local/bin/causeway`, and invokes `causeway up <config>`. |
| `link/` | Standalone `wg-setup.sh` and `teardown.sh` scripts for manual WireGuard/nftables bring-up and cleanup. |
| `gate/` | End-to-end verification suite (Stage 0 delivery, ping, 100 MiB TCP + SHA-256, full-size UDP, isolation matrix, blackhole). |
| `demo/` | 3-minute live demo runbook (`RUNBOOK.md`) and 4-pane tmux launcher (`demo.sh`). |
| `docs/results/` | Timestamped raw outputs from live cross-cloud tests between GCP Belgium and boxd Frankfurt. |

---

## Live Dashboard

`causewayd` serves a built-in, read-only live control-plane dashboard (embedded via Go `embed`, zero runtime CDN dependencies) on `127.0.0.1:7456` (configurable with `--ui-listen`). Each host merges its own state with the peer cluster over `wg0:7453` (`/peer-state` and `/peer-event`) and streams live updates to the browser via Server-Sent Events (`/api/events`).

Open it securely through an SSH tunnel (never exposed to the public internet):

```bash
ssh -i ~/.ssh/causeway -L 8088:127.0.0.1:7456 hi@34.156.6.238
# Then open http://127.0.0.1:8088
```

All screenshots below were captured live at 1080p from the running GCP Belgium ↔ boxd Frankfurt deployment, using the redesigned dashboard (light theme variants are in [`docs/img/v2/`](docs/img/v2/)):

| Direct Link & Event Stream | Live Blind-Relay Failover |
|---|---|
| ![Causeway Direct Dashboard](docs/img/v2/dashboard-direct.png) | ![Causeway Relay Failover](docs/img/v2/dashboard-failover.png) |

| Cross-Cloud Move In Flight | Move Complete |
|---|---|
| ![Causeway Move Active](docs/img/v2/dashboard-move-active.png) | ![Causeway Move Done](docs/img/v2/dashboard-move-done.png) |

---

## Design Decisions

Every major choice follows directly from reading the virtax `0.1.28` source (commit `bb0563d`):

1. **Host route into kernel WireGuard (no virtax or guest patches).**
   virtax's tc eBPF program on each VM tap redirects allowed non-local packets to `virtax-net0` via `bpf_redirect` (`worker/ebpf/src/decision.rs:163-174`, `worker/network/src/network.rs:31`). Packets arrive in the host routing table with the VM's real source IP intact. Installing a host route for the peer cluster's VM CIDR toward `wg0` lets kernel WireGuard encrypt and forward traffic with zero guest agents and zero changes to virtax.

2. **Per-VM DNS DNAT in nftables (not upstream resolver forwarding).**
   virtax's worker DNS server forwards upstream queries from its own unbound host socket (`worker/bin/src/dns.rs:466-476`), which strips the originating VM's source IP. Instead of configuring upstream DNS globally, Causeway intercepts port 53 on `virtax-net0` in `prerouting` (`chain dns_dnat`) matched strictly on `ip saddr @linked_local` and redirects to `causewayd` on `:5353`. Linked VMs resolve `<name>.<cluster>.causeway` and fall through to host upstreams for public domains; unlinked VMs never hit `causewayd` and cannot even see remote names.

3. **Event-driven sync via `Cluster/Events` + `Machine/Get`.**
   In virtax's control API, `MachineCreated` carries only the machine ID (`control/api/proto/virtax/control/cluster.proto:163-169`). `causewayd` maintains a streaming `Cluster/Events` subscription (with automatic reconnect and event-cursor tracking), calls `Machine/Get` on `created`/`phase`/`moved` events, updates `@linked_local`, and immediately pushes a snapshot over `wg0:7453` to the peer. New VMs become resolvable and reachable across clouds in ~26 ms.

4. **Fail-closed blackholes and nftables sets.**
   Before `wg0` is brought up, Causeway installs `ip route replace blackhole <remote-cidr> metric 42760` and loads `table inet causeway` atomically. The `forward` chain only accepts traffic between `@linked_local` and `@linked_remote` across `virtax-net0 <-> wg0`, dropping everything else into explicit `blocked_out` / `blocked_in` counters. If `wg0` goes down, remote-CIDR traffic hits the blackhole instead of leaking onto the underlay.

5. **MTU and TCP MSS clamp math.**
   WireGuard adds 60 bytes of outer headers (20B IPv4 + 8B UDP + 32B WG) and pads inner payloads to 16-byte boundaries. Causeway sets `WG_MTU = floor((UNDERLAY_MTU - 60) / 16) * 16` (1392 bytes for GCP's 1460-byte VPC MTU) and clamps TCP SYN MSS symmetrically on `wg0` to `WG_MTU - 40 = 1352`. Full-MTU DF pings (1364B ICMP payload = 1392B IP) and 1350B UDP datagrams cross without fragmentation.

6. **Sub-second failover with anti-flapping hysteresis.**
   `causewayd` probes `/ping` over `wg0` every 120 ms (100 ms timeout). On a miss, it closes idle HTTP connections and fast-reprobes every 15 ms; 3 consecutive misses (~360 ms) trigger `wg set wg0 peer <pub> endpoint <relay>` followed immediately by a 3-probe burst on fresh connections so the responder roams to the relay within 1 RTT (~14 ms). Switching in <450 ms catches Linux TCP's second RTO (~645 ms), keeping live TCP streams alive with ~768 ms max pause and zero gaps. Failback requires 2 consecutive successful direct probes after a 10 s hold time, with exponential backoff (10 s -> 20 s -> 30 s) if direct remains down.

---

## Measured Results

All numbers below were measured live between **Cluster A** (GCP `europe-west1-b`, `n2-standard-2`, `10.64.0.0/10`) and **Cluster FRA** (boxd Frankfurt behind egress NAT, `6.18.0-boxd7`, `172.20.0.0/14`), with `causeway-relay` on a GCP `e2-small` (`34.14.84.190:51821`). Raw timestamped logs are in [`docs/results/`](docs/results/).

There are two live takes. The table directly below is the **30 December** gate and continuity run. On **31 December** the demo video was re-recorded against the same clusters with the redesigned dashboard, and the video cites that take. Both are reported here; neither replaces the other. Full 31 December numbers: [`docs/results/rerecord-2026-12-31.md`](docs/results/rerecord-2026-12-31.md).

| Test | Measured Result | Log |
|---|---|---|
| Cross-cloud VM-to-VM ping (direct, 10 pkts each way) | **12.75 ms** avg (A -> FRA), **12.76 ms** avg (FRA -> A), 0% loss | [`gate-regression.txt`](docs/results/gate-regression.txt) |
| Relayed RTT overhead (via `causeway-relay`) | **13.6 ms** relayed vs **12.6 ms** direct (~1.0 ms overhead) | [`failover-continuity.txt`](docs/results/failover-continuity.txt) |
| DF MTU ping (1364B payload = 1392B IP = `wg0` MTU) | **3/3 pass** both ways, 0% loss, no fragmentation | [`gate-regression.txt`](docs/results/gate-regression.txt) |
| 100 MiB TCP transfer + SHA-256 (A -> FRA) | **541.2 Mbps** (1.478 s), SHA-256 exact match | [`gate-regression.txt`](docs/results/gate-regression.txt) |
| 100 MiB TCP transfer + SHA-256 (FRA -> A) | **795.9 Mbps** (1.005 s), SHA-256 exact match | [`gate-regression.txt`](docs/results/gate-regression.txt) |
| Full-size UDP (200 x 1350B datagrams, both ways) | **200/200** (270,000 B) received both ways, 0% loss | [`gate-regression.txt`](docs/results/gate-regression.txt) |
| Isolation matrix (unlinked VM -> remote & remote -> unlinked) | **100% blocked** both ways; DNS empty for unlinked VM; `blocked_out` incremented | [`gate-regression.txt`](docs/results/gate-regression.txt) |
| Fail-closed blackhole (`wg0` down) | `blackhole 172.20.0.0/14 metric 42760` catches 100% of packets; 0 underlay leaks | [`gate-regression.txt`](docs/results/gate-regression.txt) |
| Event-driven VM create propagation (FRA -> A) | **25.9 ms** from virtax event to remote DNS + nftables ready | [`namesync-propagation.txt`](docs/results/namesync-propagation.txt) |
| Event-driven VM delete propagation (FRA -> A) | **33.3 ms** from virtax event to remote DNS + nftables removal | [`namesync-propagation.txt`](docs/results/namesync-propagation.txt) |
| Live TCP failover + failback (350 msgs @ 100 ms, `nft` drop) | **350/350 received, 0 gaps**, **767.8 ms** max pause on failover, **0 ms** pause on failback | [`failover-continuity.txt`](docs/results/failover-continuity.txt) |

### 31 December re-record (demo video take)

| Test | 31 Dec re-record | 30 Dec take |
|---|---|---|
| Cross-cloud VM-to-VM ping (direct) | **11.19 ms** avg, 5/5, 0% loss | 12.75 ms avg |
| Dashboard RTT on relay | direct **11.4 ms**, relay **12.5 ms** | 12.6 ms direct, 13.6 ms relayed |
| Event-driven VM create propagation (FRA -> A) | **25.9 ms** (dashboard event timeline) | 25.9 ms |
| Event-driven VM delete propagation (FRA -> A) | **23.3 ms** (dashboard event timeline) | 33.3 ms |
| Live TCP failover (`nft` drop) | **330/330 received, 0 gaps**, **776 ms** (0.78 s) max pause, automatic failback | 350/350, 0 gaps, 767.8 ms pause |
| Failback pause | not measured separately in this take | **0 ms** |
| `causeway move` downtime, FRA -> GCP | **2511.1 ms** (2.51 s) | 2357.2 ms (2.36 s) |
| `causeway move` downtime, GCP -> FRA | **2631.2 ms** (2.63 s) | 2518.5 ms (2.52 s) |
| Ledger counter across the round trip | **39 -> 40 -> 43** (continued to 45 on FRA) | 5 -> 6 -> 15 |

The 0 ms failback pause quoted in the demo comes from the 30 December take. Throughput (541.2 / 795.9 Mbps TCP, 200/200 UDP) was measured in the 30 December gate run and was not re-measured on 31 December.

---

## How to Run

### Prerequisites
- Two Linux hosts running **virtax `0.1.28+`** (kernel 6.17+ with KVM) configured with **non-overlapping VM CIDRs** (e.g. `10.64.0.0/10` on Cluster A and `172.20.0.0/14` on Cluster B).
- `wireguard-tools` (`wg`), `nftables` (`nft`), `iproute2`, `systemd`, and Go 1.22+ (to build from source).
- A virtax network with the same name (e.g. `cw-link`) created on both clusters.
- UDP port `51820` reachable on at least one host (the responder), or a third host running `causeway-relay` on UDP `51821` if both clusters are behind NAT.

### 1. Generate WireGuard keys on both hosts

```bash
sudo ./scripts/install.sh key
```

Copy each host's printed public key to the other host's config file.

### 2. Create `/etc/causeway/causeway.conf` on each host

See [`causeway.conf.example`](causeway.conf.example). Minimal example for the initiator (behind NAT):

```ini
CLUSTER=fra
PEER_CLUSTER=a
REMOTE_CIDR=10.64.0.0/10
WG_LOCAL_IP=169.254.200.2/30
WG_PEER_IP=169.254.200.1
WG_PORT=51820
WG_KEY_FILE=/etc/wireguard/causeway.key
PEER_PUBKEY=<cluster-a-public-key>
PEER_ENDPOINT=<cluster-a-public-ip>:51820
RELAY_ENDPOINT=<relay-public-ip>:51821   # optional
UNDERLAY_MTU=1460                        # optional; auto-detected if omitted
LINKED_NETWORK=cw-link
VIRTAX_API=10.33.155.74:7400
VIRTAX_API_KEY_FILE=/path/to/virtax/.virtax-state/api-key
```

On the responder (Cluster A), omit `PEER_ENDPOINT` and `RELAY_ENDPOINT` so WireGuard accepts roaming from the initiator's NAT or relay address.

### 3. Bring up both clusters (one command, idempotent)

```bash
sudo ./scripts/install.sh /etc/causeway/causeway.conf
# After install, re-running at any time is just:
sudo causeway up /etc/causeway/causeway.conf
```

`causeway up` preserves existing WireGuard keys and active nftables linked-VM sets, reloads `table inet causeway` atomically, installs the fail-closed blackhole route before `wg0`, writes `/etc/systemd/system/causewayd.service`, starts `causewayd`, and prints live status.

### 4. Inspect status & control paths

```bash
causeway status              # peers, path mode, RTT, handshake age, linked VMs on both sides
causeway status --json       # machine-readable status
causeway path status         # detailed path controller counters
causeway path relay          # force relay path manually
causeway path direct         # force direct path manually
causeway path auto           # return to automatic failover/failback
```

### 5. Optional: Run the blind UDP relay

On a small third host with UDP `51821` open:

```bash
cd relay && go build -o /usr/local/bin/causeway-relay .
/usr/local/bin/causeway-relay --listen=:51821 --stats=127.0.0.1:7455
```

### 6. Move a running stateful microVM across clouds

```bash
causeway move ledger --to a --state-path=/var/lib/state --health-port=8080
```

Causeway moves a running microVM between independent virtax clusters — even across different clouds and CPU vendors (boxd Frankfurt AMD EPYC <-> GCP Belgium Intel Xeon) — over the encrypted `wg0` tunnel:

1. **Virtax rollback Point**: Captures a virtax Point (`vx machine capture`) on the source before quiescing, leaving an instant point-in-time rollback if anything fails.
2. **State extraction via Virtax `Fs/Read`**: Quiesces the workload, archives `--state-path`, and pulls it over virtax's vsock `Fs/Read` channel.
3. **Resumable SHA-256 chunked transfer**: Streams 1 MiB chunks over `wg0:7453` with per-chunk and whole-archive SHA-256 verification and byte-offset resume (`--transfer-id`).
4. **Instant CoW disk clone & race-free restore**: Clones a cached OCI base disk via `vx disk copy` (~28 ms), boots the target VM with identical CPUs/memory/env/workdir/command behind a `/run/.cw-go` gate, pushes state via `Fs/Write`, releases the gate, and waits for `--health-port`.
5. **Roaming DNS (`<name>.causeway`, TTL 1s)**: Immediately flips `<name>.causeway` to the target cluster's IP (~0.1 ms) and cleans up the source VM.

**Why stateful move instead of raw KVM memory migration?** We audited virtax `0.1.28` (`bb0563d`): points live inside each cluster's private segmented `pool.img` + Raft state with no export/import RPC (`point.proto`, `storage.proto`), `MachineMoved` is strictly intra-cluster (`cluster.proto:196-200`), and virtax exposes full host CPUID/MSRs (`worker/vmm/src/vm/arch/x86_64/cpu.rs:77-80`, `shown.rs:70-95`, `state.rs:88-196`), which makes KVM memory state incompatible between AMD EPYC and Intel Xeon.

**Measured round-trip results, 30 December take** (2.1 MB state + live HTTP counter, full log in [`docs/results/cross-cloud-move.md`](docs/results/cross-cloud-move.md)). The 31 December re-record measured 2511.1 ms FRA -> GCP and 2631.2 ms back, with the counter continuing 39 -> 40 -> 43 ([`rerecord-2026-12-31.md`](docs/results/rerecord-2026-12-31.md)):

| Direction | Point Capture | `wg0` Transfer (2.1 MB) | Target CoW Disk | VM Boot + Restore | Total Downtime | State Continuity |
| --- | --- | --- | --- | --- | --- | --- |
| **boxd FRA (AMD EPYC) -> GCP (Intel Xeon)** | 270.1 ms | 155.7 ms (107.8 Mbps) | 27.9 ms | 1,700.7 ms | **2.36 s** | Counter `1..5 -> 6..10`, SHA-256 exact match |
| **GCP (Intel Xeon) -> boxd FRA (AMD EPYC)** | 1,035.7 ms | 138.6 ms (121.1 Mbps) | 27.4 ms | 1,804.2 ms | **2.52 s** | Counter `6..10 -> 11..15`, SHA-256 exact match |

---

## What's New

All code in this repository (`causewayd/`, `relay/`, `scripts/`, `link/`, `gate/`, `demo/`) was written from scratch during the virtax holiday hackathon (30-31 December 2026) on top of **virtax `0.1.28`** (commit `bb0563d`). No earlier code was reused.

What Causeway adds on top of virtax:

- **Cross-cluster WireGuard link** (`link/`, `causeway up`) between two virtax clusters in different clouds, including one behind egress NAT, with fail-closed nftables sets, a blackhole route for the peer CIDR, and MTU/MSS clamping.
- **Event-driven cross-cluster name sync** (`causewayd`): streams virtax `Cluster/Events`, fetches machine state with `Machine/Get`, and pushes DNS records and nftables membership to the peer, so `<machine>.<cluster>.causeway` names resolve across clouds in about 26 ms.
- **Per-VM DNS interception** with nftables DNAT, so only linked VMs reach the `.causeway` resolver and upstream DNS keeps working.
- **Blind UDP relay and automatic failover/failback** (`relay/`, `causewayd` path controller) that keeps live TCP streams alive when the direct path breaks.
- **Stateful cross-cloud move** (`causeway move`) of a running microVM between clusters on different clouds and CPU vendors, with a virtax rollback Point, SHA-256 verified resumable transfer, and roaming `<name>.causeway` DNS.
- **Operator CLI**: `causeway up`, `causeway status [--json]`, `causeway path status|relay|direct|auto`, `causeway move`.
- **Embedded live dashboard** served by `causewayd` on `127.0.0.1:7456`, with peer state merged over the tunnel, Server-Sent Events, and a persistent light/dark theme.
- **Verification suite and recorded results** (`gate/`, `docs/results/`) from live runs between GCP Belgium and boxd Frankfurt.

Causeway builds on:
- **Kernel WireGuard** and **nftables** for encrypted data-plane transport, MSS clamping, fail-closed isolation, and per-VM DNS DNAT.
- **`github.com/miekg/dns`** for the embedded authoritative `.causeway` DNS server and upstream forwarder.
- Prior art in overlay networking and blind relaying, including **Tailscale** (DERP-style key-blind relaying and seamless endpoint roaming) and **`dengjzy/braid`** (multi-cluster VM networking).

---

## Limitations & Future Work

- **Two-cluster topology today**: `causewayd` currently tracks one local cluster and one peer cluster. Extending to N clusters requires a peer table in `causeway.conf`, per-peer WireGuard `AllowedIPs` / blackhole routes, and a fan-out push loop (or gossip).
- **Non-overlapping VM CIDRs required**: because Causeway routes directly without NATting VM IPs, linked clusters must use disjoint subnets.
- **Virtax integration points**: when virtax exposes placement plugins or eBPF extension hooks, Causeway can enforce cross-cluster policy directly in eBPF and bias placement toward clusters with warm links.
- **Metadata & service discovery**: adding cross-cluster SRV records, health-checked service names, and a lightweight host/guest metadata endpoint on top of the existing `Cluster/Events` stream.
- **Sync transport auth**: the `wg0:7453` HTTP sync endpoint is currently authenticated by WireGuard peer identity plus nftables source-IP filtering; adding per-cluster tokens or mTLS would harden multi-peer deployments.

---

## License

Apache License 2.0 — see [`LICENSE`](LICENSE).
