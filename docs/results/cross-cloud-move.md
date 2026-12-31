# Cross-Cloud VM Move — Feasibility Study & Measured Proof

Measured on **31 Dec 2026** between:
- **Cluster `fra`**: boxd Frankfurt (`fra-probe`, AMD EPYC, kernel `6.18.0-boxd7`, VM CIDR `172.20.0.0/14`, behind egress NAT `67.213.121.191`)
- **Cluster `a`**: GCP `europe-west1-b` (`causeway-a`, Intel Xeon @ 2.80 GHz, kernel `7.0.0-1022-gcp`, VM CIDR `10.64.0.0/10`, static IP `34.156.6.238`)

## 1. Feasibility Study (virtax `0.1.28`, commit `bb0563d`)

Can a virtax **Point** (memory + vCPU + device snapshot) be migrated directly between two independent virtax clusters across different clouds? **No**, for three concrete architectural reasons verified in the virtax source:

1. **No cross-cluster point/disk export or import API**:
   - `Machine/Capture` (`control/api/proto/virtax/control/machine.proto:21`) and `Point` (`control/api/proto/virtax/control/point.proto:7-15`) store three `AnyLayer` types (`disk`, `memory`, `state` — `worker/storage/proto/virtax/storage/storage.proto:30-35`) inside each worker's private log-structured segmented storage pool (`/var/lib/virtax/pool.img`, 4096-byte CRC32C blocks in `worker/storage/src/engine/format.rs:4-34`, `state.rs:47-61`), indexed by cluster Raft metadata.
   - Neither `point.proto`, `disk.proto`, nor `machine.proto` exposes any export/import RPC for points or disk contents. `Disk/FromUrl` (`disk.proto:11`) only fetches raw images from public addresses (`worker/images/src/lib.rs:542-544`).
2. **Cross-vendor KVM CPU state incompatibility (AMD EPYC <-> Intel Xeon)**:
   - Virtax exposes the host's full KVM-supported CPUID (`worker/vmm/src/vm/arch/x86_64/cpu.rs:77-80`) and captures every readable KVM MSR into `saved.Processor` (`worker/vmm/proto/virtax/vmm/saved.proto:31-45`, `worker/vmm/src/vm/arch/x86_64/state.rs:88-196`).
   - Restore checks leaf-by-leaf CPUID feature bits via `Shown::lacks` (`worker/vmm/src/vm/arch/x86_64/shown.rs:70-95`) and `msrs_carried()` vs `msrs_here()` (`state.rs:76-95`). AMD EPYC (`fra-probe`) and Intel Xeon (`causeway-a`) expose mutually incompatible CPUID bits and vendor MSRs (e.g. AMD `TSC_RATIO` `0xc000_0104`), so KVM vCPU memory state cannot be restored across these two clouds.
   - Virtax's guest kernel (`6.18.66`) also disables `CONFIG_CHECKPOINT_RESTORE` (no `/proc/sys/kernel/ns_last_pid`), ruling out guest-level CRIU.
3. **`MachineMoved` is strictly intra-cluster**:
   - `Machine/Move` (`machine.proto:22`) and `MachineMoved { machine, from, to }` (`cluster.proto:196-200`) stream worker-to-worker via `virtax.worker.Workers` (`worker/bin/proto/virtax/worker/workers.proto`) within a single cluster's Raft control plane and shared `StorageLink` pool.

## 2. Approach Built: Stateful Cross-Cloud Move (`causeway move`)

`causeway move <machine> --to <cluster>` performs an atomic, verified stateful migration across independent virtax clusters and CPU vendors over the encrypted `wg0` link:

1. **Virtax rollback Point**: Captures a real virtax Point (`vx machine capture` + `vx point wait`) on the source cluster before touching the workload, guaranteeing instant rollback if anything fails.
2. **Quiesce & Virtax `Fs/Read` extraction**: Quiesces the workload, archives `--state-path` inside the guest, and reads the tarball over virtax's `Fs/Read` vsock channel.
3. **Resumable SHA-256 chunked transfer over `wg0`**: Streams 1 MiB chunks to the peer `causewayd` (`wg0:7453`) with per-chunk `X-Chunk-SHA256`, byte-offset resume (`/move/init` + `/move/chunk`), and whole-archive SHA-256 verification on `/move/commit`.
4. **Fast target provisioning & race-free restore**: Clones a cached OCI base disk via virtax instant CoW (`vx disk copy`, ~28 ms), boots the target microVM with exact CPUs/memory/env/workdir/user/command behind a `/run/.cw-go` gate, pushes and extracts state via virtax `Fs/Write`, releases the gate so PID 1 `exec`s with state already on disk, and waits for optional `--health-port`.
5. **Roaming DNS cutover (`<name>.causeway`, TTL 1s)**: Immediately removes the source record from the store and pushes to peer (~0.1 ms local cutover), then stops and removes the source VM and its live disk while keeping the rollback Point.

## 3. Verbatim Round-Trip Proof (boxd FRA AMD EPYC -> GCP Intel Xeon -> boxd FRA AMD EPYC)

Workload: stateful HTTP counter service `ledger` (`docker.io/nicolaka/netshoot:latest`, 1 vCPU, 512 MiB) holding an in-memory + flushed counter in `/var/lib/state/ledger.json` plus a 2 MiB random binary payload `/var/lib/state/payload.bin` (SHA-256 `76482049367421411c0cea68980a3b70cd5e5af506663f8430eb595924017ac4`).

### Pre-move ticks (1..5) from GCP `cw-1` via roaming DNS `http://ledger.causeway:8080/tick`
```json
{"count": 1, "cloud": "fra", "cpu": "19/11", "hostname": "ledger", "history_len": 1}
{"count": 2, "cloud": "fra", "cpu": "19/11", "hostname": "ledger", "history_len": 2}
{"count": 3, "cloud": "fra", "cpu": "19/11", "hostname": "ledger", "history_len": 3}
{"count": 4, "cloud": "fra", "cpu": "19/11", "hostname": "ledger", "history_len": 4}
{"count": 5, "cloud": "fra", "cpu": "19/11", "hostname": "ledger", "history_len": 5}
```

### Warm Move #1: `causeway move ledger --to a --state-path=/var/lib/state --health-port=8080` (boxd FRA -> GCP)
```text
Machine:        ledger (fra -> a)
Source:         mch_6303db8018342372898f (172.20.0.4)  [rollback point: pnt_055248a139b3609e663e]
Target:         mch_33d7224f28217539ac18 (10.64.0.4)
Roaming DNS:    ledger.causeway -> 10.64.0.4
State transfer: 2097916 B (resumed from 0 B), sha256=651a5f0fc38137386bd395f08c5b755a234929700961e67911f50bdd9de962b0
Timings:
  point capture:    270.1 ms
  quiesce + pack:   233.4 ms
  wg0 transfer:     155.7 ms (107.8 Mbps)
  target disk:       27.9 ms
  target create:   1620.6 ms
  state restore:     80.1 ms
  health ready:     218.2 ms
  dns cutover:        0.1 ms
  TOTAL DOWNTIME:  2357.2 ms
  TOTAL ELAPSED:   2927.0 ms
```

### Post-move ticks (6..10) from GCP `cw-1` via `http://ledger.causeway:8080/tick` + SHA-256 check
```json
{"count": 6, "cloud": "a", "cpu": "06/55", "hostname": "ledger", "history_len": 6}
{"count": 7, "cloud": "a", "cpu": "06/55", "hostname": "ledger", "history_len": 7}
{"count": 8, "cloud": "a", "cpu": "06/55", "hostname": "ledger", "history_len": 8}
{"count": 9, "cloud": "a", "cpu": "06/55", "hostname": "ledger", "history_len": 9}
{"count": 10, "cloud": "a", "cpu": "06/55", "hostname": "ledger", "history_len": 10}
```
`payload.bin` on GCP `mch_33d7224f28217539ac18`:
`76482049367421411c0cea68980a3b70cd5e5af506663f8430eb595924017ac4  /var/lib/state/payload.bin` (exact match)

### Warm Move #2 (round-trip): `causeway move ledger --to fra --state-path=/var/lib/state --health-port=8080` (GCP -> boxd FRA)
```text
Machine:        ledger (a -> fra)
Source:         mch_33d7224f28217539ac18 (10.64.0.4)  [rollback point: pnt_66f49e72fda75c0bfa09]
Target:         mch_019410fa7d0d56c3a59a (172.20.0.4)
Roaming DNS:    ledger.causeway -> 172.20.0.4
State transfer: 2097949 B (resumed from 0 B), sha256=e13e84f33c87ad86cac032d0e433ae8cc7de2f9594d183d36e11d7b18de29089
Timings:
  point capture:   1035.7 ms
  quiesce + pack:   316.9 ms
  wg0 transfer:     138.6 ms (121.1 Mbps)
  target disk:       27.4 ms
  target create:   1738.8 ms
  state restore:     65.4 ms
  health ready:     215.1 ms
  dns cutover:        0.1 ms
  TOTAL DOWNTIME:  2518.5 ms
  TOTAL ELAPSED:   3938.9 ms
```

### Post-return ticks (11..15) from GCP `cw-1` via `http://ledger.causeway:8080/tick` + SHA-256 check
```json
{"count": 11, "cloud": "fra", "cpu": "19/11", "hostname": "ledger", "history_len": 11}
{"count": 12, "cloud": "fra", "cpu": "19/11", "hostname": "ledger", "history_len": 12}
{"count": 13, "cloud": "fra", "cpu": "19/11", "hostname": "ledger", "history_len": 13}
{"count": 14, "cloud": "fra", "cpu": "19/11", "hostname": "ledger", "history_len": 14}
{"count": 15, "cloud": "fra", "cpu": "19/11", "hostname": "ledger", "history_len": 15}
```
`payload.bin` back on boxd FRA `mch_019410fa7d0d56c3a59a`:
`76482049367421411c0cea68980a3b70cd5e5af506663f8430eb595924017ac4  /var/lib/state/payload.bin` (exact match)
