# Causeway — 3-Minute Video Demo Runbook

Exact commands, in order, to reproduce all five demo moments live across **Cluster A** (GCP Belgium, `34.156.6.238`, `10.64.0.0/10`) and **Cluster FRA** (boxd Frankfurt, `fra-probe`, `172.20.0.0/14`), with the blind UDP relay on **causeway-b** (GCP Belgium, `34.14.84.190:51821`).

## Recommended Terminal Layout (4 tmux panes)

```
+-----------------------------------+-----------------------------------+
| Pane 1 (top-left): Cluster A      | Pane 2 (top-right): Cluster FRA   |
| SSH hi@34.156.6.238               | boxd --region fra machine exec    |
| (A host / cw-1 shell)             | (FRA host / causeway path / nft)  |
+-----------------------------------+-----------------------------------+
| Pane 3 (bottom-left): Live Stream | Pane 4 (bottom-right): Relay/Logs |
| A cw-1 -> cw-1.fra.causeway       | causeway-b /stats + FRA journald  |
| (TCP counter + ping)              | (live failover & packet counters) |
+-----------------------------------+-----------------------------------+
```

Quick start: run `./demo/demo.sh` to open this exact 4-pane tmux session automatically.

---

## Live Dashboard (Open Alongside Terminals)

`./demo/demo.sh` automatically opens an SSH tunnel for the read-only live dashboard on `http://127.0.0.1:8088` (proxied to `causewayd` on `127.0.0.1:7456`). Or open it manually:

```bash
ssh -i ~/.ssh/causeway -f -N -L 8088:127.0.0.1:7456 hi@34.156.6.238
# Open http://127.0.0.1:8088 at 1920x1080
```

Keep the dashboard visible in one window (or half-screen) while running the commands below so viewers see:
- VMs appearing and vanishing live in ~16–25 ms during Moment 3
- `nftables` blocked packet counters incrementing during Moment 4
- The tunnel switching from emerald Direct UDP to amber Blind UDP Relay and back during Moment 5
- `ledger.causeway` animating from boxd Frankfurt (AMD) to GCP Belgium (Intel) with per-phase timings during Moment 6

---

## Pre-Flight Check (10 seconds before recording)

Verify all three nodes are up and the link is on the direct path:

```bash
# Pane 1 (Cluster A)
sudo wg show wg0
export VIRTAX_API=10.132.0.2 VIRTAX_API_KEY=$(cat ~/virtax-one/.virtax-state/api-key)
~/.local/bin/vx machine list

# Pane 2 (Cluster FRA)
causeway path status
export VIRTAX_API=10.33.155.74 VIRTAX_API_KEY=$(cat ~/virtax-one/.virtax-state/api-key)
~/.local/bin/vx machine list

# Pane 4 (Relay causeway-b)
curl -s http://127.0.0.1:7455/stats | jq .
```

Expected:
- `causeway path status` shows `"mode": "direct"`, `"active_endpoint": "34.156.6.238:51820"`, `"direct_rtt_ms": ~12.5`.
- `cw-1` is running on both clusters (`10.64.0.2` on A, `172.20.0.2` on FRA).

---

## Moment 1 — The Cross-Cloud Link & Status (0:00 – 0:25)

Show kernel WireGuard linking GCP Belgium and boxd Frankfurt across the internet and through boxd's NAT, with fail-closed nftables isolation and `causewayd` running on both hosts.

```bash
# Pane 1 (Cluster A — GCP Belgium)
sudo wg show wg0
curl -s http://169.254.200.1:7453/healthz | jq .

# Pane 2 (Cluster FRA — boxd Frankfurt behind NAT)
causeway path status
```

Talking point: "Two independent virtax clusters — one on Google Cloud Belgium, one on boxd Frankfurt behind NAT — linked by kernel WireGuard, with Causeway's event-driven daemon managing DNS, nftables isolation, and path failover."

---

## Moment 2 — Cross-Cloud Name Resolution & Data Path (0:25 – 0:50)

From inside `cw-1` on GCP Belgium, resolve and reach `cw-1.fra.causeway` on boxd Frankfurt by name (and verify normal internet DNS still works).

```bash
# Pane 1 (inside A's cw-1)
MCH_A=$(~/.local/bin/vx machine list | awk '$2=="cw-1"{print $1}')
~/.local/bin/vx machine exec "$MCH_A" -- sh -c '
  dig +short cw-1.fra.causeway
  ping -c 3 cw-1.fra.causeway
  dig +short example.com
'
```

Expected: `cw-1.fra.causeway` resolves to `172.20.0.2`, 3/3 pings at ~12.7 ms, `example.com` resolves normally via upstream DNS.

---

## Moment 3 — Live Event-Driven VM Discovery (~21 ms) (0:50 – 1:25)

Create a brand new VM `cw-live` on FRA attached to `cw-link`. Watch `causewayd` receive the virtax `Cluster/Events` stream, update nftables `@linked_local`/`@linked_remote`, and make `cw-live.fra.causeway` resolvable from GCP Belgium in ~21 ms with zero manual steps.

```bash
# Pane 4 (watch FRA causewayd logs live)
sudo journalctl -u causewayd -f -n 5

# Pane 2 (Cluster FRA — create new VM on cw-link)
~/.local/bin/vx machine create --name cw-live --net eth0=cw-link <BOOT_DISK_ID> -- sleep 300

# Pane 1 (Cluster A — resolve & ping the new VM immediately)
~/.local/bin/vx machine exec "$MCH_A" -- sh -c '
  dig +short cw-live.fra.causeway
  ping -c 2 cw-live.fra.causeway
'

# Cleanup after showing
MCH_LIVE=$(~/.local/bin/vx machine list | awk '$2=="cw-live"{print $1}')
~/.local/bin/vx machine stop "$MCH_LIVE" && sleep 2 && ~/.local/bin/vx machine remove "$MCH_LIVE"
```

Talking point: "No polling, no static config. virtax emits a Cluster/Events frame, causewayd pushes the update over wg0, updates nftables sets on both hosts, and the new VM is reachable by name in ~21 milliseconds."

---

## Moment 4 — Two-Way Isolation Proof (1:25 – 1:50)

Show that an unlinked VM (`cw-other` on Cluster A, NOT on `cw-link`) cannot resolve `.causeway` names and cannot reach `172.20.0.2`, with nftables `blocked_out` counters incrementing live.

```bash
# Pane 1 (Cluster A — test from unlinked cw-other)
MCH_OTHER=$(~/.local/bin/vx machine list | awk '$2=="cw-other"{print $1}')
~/.local/bin/vx machine exec "$MCH_OTHER" -- sh -c '
  dig +short +time=1 +tries=1 cw-1.fra.causeway || true
  ping -c 2 -W 1 172.20.0.2 || true
'
sudo nft list counter inet causeway blocked_out
```

Expected: 0% packet delivery (100% loss), empty DNS answer, `blocked_out` counter increments.

---

## Moment 5 — Live Path Failure, Blind Relay Failover & Automatic Failback (1:50 – 2:55)

Prove that a live TCP connection survives a real network-layer failure (simulated with an `nft` drop of direct UDP 51820 — NOT a `wg` command), fails over automatically through `causeway-relay` (`34.14.84.190:51821`), and fails back automatically when the direct path returns.

### Step 5a: Start TCP counter server inside FRA `cw-1` (Pane 2)
```bash
MCH_FRA=$(~/.local/bin/vx machine list | awk '$2=="cw-1"{print $1}')
~/.local/bin/vx machine exec "$MCH_FRA" -- python3 -u -c '
import socket, time
s = socket.socket(); s.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEADDR, 1)
s.bind(("0.0.0.0", 9999)); s.listen(1)
c, _ = s.accept(); c.setsockopt(socket.IPPROTO_TCP, socket.TCP_NODELAY, 1)
for i in range(1, 351):
    c.sendall(f"seq={i:04d}\n".encode()); time.sleep(0.1)
c.close(); s.close()
'
```

### Step 5b: Start TCP client + ping inside A `cw-1` (Pane 3)
```bash
~/.local/bin/vx machine exec "$MCH_A" -- python3 -u -c '
import socket, time
s = socket.create_connection(("cw-1.fra.causeway", 9999), timeout=10)
prev_t, prev_seq, gaps = None, 0, 0
for line in s.makefile("r"):
    now = time.monotonic(); seq = int(line.strip().split("=")[1])
    if seq != prev_seq + 1: gaps += 1
    dt = (now - prev_t)*1000 if prev_t else 0
    tag = f"  <-- PAUSE {dt:.0f}ms" if dt > 350 else ""
    if seq % 5 == 0 or tag: print(f"seq={seq:04d} gaps={gaps}{tag}", flush=True)
    prev_t, prev_seq = now, seq
print(f"DONE: {prev_seq}/350 received, gaps={gaps}")
'
```

### Step 5c: Break the direct path on FRA (Pane 2 — after ~5 seconds)
```bash
sudo nft add table inet cw_fault
sudo nft add chain inet cw_fault out '{ type filter hook output priority -100; policy accept; }'
sudo nft add chain inet cw_fault in  '{ type filter hook input  priority -100; policy accept; }'
sudo nft add rule inet cw_fault out ip daddr 34.156.6.238 udp dport 51820 drop
sudo nft add rule inet cw_fault in  ip saddr 34.156.6.238 udp sport 51820 drop
```

Watch (takes ~0.4 s):
- Pane 4 logs: `[path] FAILOVER triggered -> relay 34.14.84.190:51821 (roam+rtt=27ms)`
- Pane 1 `sudo wg show wg0` shows Cluster A roamed to `34.14.84.190:51821`
- Pane 4 `curl -s http://127.0.0.1:7455/stats` shows `packets_a_to_b` and `packets_b_to_a` climbing
- Pane 3 TCP stream pauses ~0.77 s then resumes with **0 sequence gaps**!

### Step 5d: Restore the direct path on FRA (Pane 2 — after ~10 seconds on relay)
```bash
sudo nft delete table inet cw_fault
```

Watch (within 10 s):
- Pane 4 logs: `[path] FAILBACK succeeded -> direct 34.156.6.238:51820 (rtt=12.7ms)`
- Pane 1 `sudo wg show wg0` shows Cluster A roamed back to `67.213.121.191:51820`
- Pane 3 TCP stream finishes: `DONE: 350/350 received, gaps=0` — **zero pause on failback!**

---

---

## Moment 6 — Stateful Cross-Cloud VM Move (`fra → a → fra`)

Move the stateful `ledger` service from **boxd Frankfurt (AMD)** to **GCP Belgium (Intel)** with a virtax rollback point, resumable SHA-256 verified transfer over `wg0`, and automatic roaming DNS cutover (`ledger.causeway`):

```bash
# Pane 2 (Cluster FRA — move ledger to GCP Belgium)
causeway move ledger --to a --state-path=/var/lib/state --health-port=8080

# Pane 1 (Cluster A — verify ledger is live on GCP and move it back to FRA)
causeway move ledger --to fra --state-path=/var/lib/state --health-port=8080
```

Watch the dashboard animate `ledger.causeway` across the tunnel with per-phase timings (`point`, `quiesce`, `transfer`, `restore`, `cutover`) and ~2.4 s total downtime.

---

## Wrap-Up (2:55 – 3:00)

Show `causeway path status` (`mode: "direct"`, `failover_count: 1`, `failback_count: 1`) and the repo URL.
