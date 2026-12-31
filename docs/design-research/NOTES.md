# Causeway Dashboard v2 — Design Research & Specification

## 1. Critique of v1 (What We Are Moving Away From)
Reviewing `docs/img/dashboard-*.png`:
- **Navy + neon palette**: Dark blue-navy background with glowing neon green/cyan/amber borders and drop-shadows screams generic AI-generated ("vibe-coded") dashboard.
- **Pill soup**: Every VM, cluster header, top bar item, and event row is wrapped in brightly colored rounded pill badges competing for attention.
- **Visual collisions**: In the topology SVG, the glowing `ledger.causeway` pill overlaps the relay curve, and the thick dashed green line looks toy-like.
- **Card-inside-card cramping**: Machines are rendered as chunky stacked cards in narrow sidebars instead of a scannable, dense table.
- **Unstyled native scrollbar**: Bright white default scrollbar cuts through the dark event feed.
- **Monospace overuse**: Too much UI chrome is rendered in monospace, hurting typographic hierarchy.

---

## 2. Judges' Design Language (boxd & virtax)
Extracted directly from live captures in `docs/design-research/`:

### virtax.dev & docs.virtax.dev
- **Marketing & docs palette**: Pure obsidian dark `#0a0a0b` (`rgb(10, 10, 11)`), elevated surface `#141416` (`rgb(20, 20, 22)`), hairline borders `#2a2a2d` (`rgb(42, 42, 45)`), warm off-white primary text `#f2f2ee`, muted secondary `#9b9b96`.
- **Virtax's own web console** (`virtax-console-real.png`, captured from `docs.virtax.dev`):
  - Clean, quiet left navigation rail + wide main workspace.
  - Page header with bold title + muted item count (`Machines 2`) and a single-line description.
  - Flat, borderless-row **data table** (`Name`, `Phase`, `Kind`, `Processors`, `Memory`, `Address`, `Worker`, `Made`) with subtle hairline row dividers and tiny status dot badges (`● running`).
  - Zero neon glow, zero gradients, generous breathing room, crisp tabular numerals for IPs and counts.
- **Typography**: `Inter` for UI and body; `JetBrains Mono` for code, IPs, and technical identifiers; uppercase tracked-out micro-labels (`0.08em`) for section headers.

### boxd.sh & docs.boxd.sh
- **Palette**: Deep neutral charcoal `#0a0c12`, primary text `#f4f4f5` / `#ffffff`, muted `#a1a1aa` / `#a5a5a6`, hairline borders `#27272a` (`rgba(255,255,255,0.08)`).
- **Fonts**: `Inter` + `JetBrains Mono` (self-hosted `Inter-latin.woff2`).
- **Components**: 6px radius on controls, 8–10px on cards, flat surfaces, restrained monochrome hierarchy.

---

## 3. Best-in-Class Infra Console References
- **Tailscale Admin Console**: Machines presented as a single scannable table with status dot, machine name, FQDN, IP in tabular monospace, region/cluster tag, and linked/isolated state. Quiet neutral chrome so status anomalies (like relay failover) stand out immediately.
- **Vercel Observability** (`vercel-observability.png`): Crisp 1px bordered metric cards with subtle area sparklines, minimal axis labels, inline dot legends, and clean tabular numbers.
- **Linear** (`linear-home.png`): Ultra-refined obsidian dark surface hierarchy (`#09090b` → `#111113` → `#18181b`), hairline `rgba(255,255,255,0.08)` borders, quiet 12–13px metadata, tight optical alignment, zero visual noise.
- **Cloudflare Zero Trust Tunnels**: Clear tunnel health header (status dot, active connector/endpoint, latency), clean failover state indicator without alarmist neon boxes.
- **Railway** (`railway-home.png`): Minimal canvas-style topology with clean rectangular node cards connected by smooth 1.5px neutral paths; only the active data path gets subtle motion.
- **Grafana**: Compact time-series sparklines with live current value + min/avg context so operators see latency and throughput trends at a glance.

### Common Principles Across All Great Consoles
1. **95% neutral grayscale**: Let color mean something. Status colors (green = healthy/direct, amber = relay/moving, red = dropped/blocked) appear only on 6px dots, thin accents, and subtle tinted text.
2. **No glow, no gradients**: Depth comes strictly from 2–3 subtle surface steps and crisp 1px hairline borders.
3. **Clear typographic hierarchy**: `Inter` for labels, titles, and prose; `JetBrains Mono` with `font-variant-numeric: tabular-nums` strictly for IPs, FQDNs, RTT, throughput, packet counters, hashes, and timestamps.
4. **Tables over card stacks**: Machines belong in a single structured table (filterable by cluster) rather than duplicated sidebar card lists.
5. **Generous whitespace & 1920×1080 proportion**: Designed for crisp readability at 1080p with zero clipping and custom subtle scrollbars.

---

## 4. Concrete Design Spec (Causeway v2)

### Themes
- **Default: Obsidian Dark** (matches `virtax.dev`, `docs.virtax.dev`, `boxd.sh`, `docs.boxd.sh`, and Linear).
- **Alternate: Virtax Console Light** (matches `virtax-console-real.png` and Vercel Observability), switchable via top-bar toggle or `?theme=light`.

### Color Tokens (Obsidian Dark — Default)
- `--bg-canvas`: `#09090b`
- `--bg-surface`: `#111113`
- `--bg-elevated`: `#18181b`
- `--bg-hover`: `#1c1c20`
- `--border-subtle`: `#232327`
- `--border-strong`: `#323238`
- `--text-primary`: `#f4f4f5`
- `--text-secondary`: `#a1a1aa`
- `--text-muted`: `#71717a`
- `--accent`: `#3b82f6` (single restrained accent)
- `--status-ok`: `#22c55e` (soft tint `rgba(34,197,94,0.10)`)
- `--status-warn`: `#f59e0b` (soft tint `rgba(245,158,11,0.10)`)
- `--status-err`: `#ef4444` (soft tint `rgba(239,68,68,0.10)`)

### Color Tokens (Virtax Console Light)
- `--bg-canvas`: `#fafafa`
- `--bg-surface`: `#ffffff`
- `--bg-elevated`: `#f4f4f5`
- `--bg-hover`: `#f4f4f5`
- `--border-subtle`: `#e4e4e7`
- `--border-strong`: `#d4d4d8`
- `--text-primary`: `#09090b`
- `--text-secondary`: `#52525b`
- `--text-muted`: `#71717a`
- `--accent`: `#2563eb`
- `--status-ok`: `#16a34a`
- `--status-warn`: `#d97706`
- `--status-err`: `#dc2626`

### Typography (Self-Hosted, Zero CDN)
- UI Sans: `Inter` variable (`ui/fonts/inter-var.woff2`), weights 400–600
- Mono: `JetBrains Mono` variable (`ui/fonts/jetbrains-mono-var.woff2`), weights 400–500
- Scale:
  - Page title / breadcrumb: `14px` / `500`
  - Section heading: `12px` / `600`, `letter-spacing: 0.04em`, uppercase muted
  - KPI primary value: `22px` / `600`, `tabular-nums`, tight tracking `-0.02em`
  - Table cell / body: `13px` / `400` (names `500`)
  - Metadata / timestamps / axis: `11.5px` / `400`

### Layout Grid (1920×1080, zero overflow)
- **Top Header Bar (48px)**: Minimal geometric Causeway mark + breadcrumb (`causeway / cw-link / overview`), right-aligned quiet status summary (live SSE dot, active path mode + RTT, served-by node, theme toggle).
- **Row 1 — Overview Band (2 columns: 62% Topology & Path | 38% Live Telemetry & Isolation)**:
  - **Left (Topology Canvas)**: Clean dot-grid subtle canvas showing two cluster nodes (`GCP Belgium · a` and `boxd Frankfurt · fra`) with subnet/WG IP/NAT metadata, the standby/active `Blind UDP Relay` node below, and clean 1.5px paths with subtle animated dash ONLY on the currently active path. Inline active endpoint + MTU + handshake metadata in the panel footer.
  - **Right (2×2 KPI + Sparklines + Isolation)**:
    - Card 1: **Tunnel RTT** (current ms, direct/relay breakdown, live 120-sample SVG area sparkline)
    - Card 2: **Throughput (wg0)** (current Mbps, Rx/Tx totals, live 120-sample SVG area sparkline)
    - Card 3: **Failover & Handshake** (handshake age, controller, failover/failback counts, last switch reason)
    - Card 4: **Fail-Closed Isolation (nftables)** (blocked packets & bytes, per-cluster out/in breakdown, enforced status dot)
- **Conditional / Persistent Move Stepper Strip (compact 68px bar when active or last completed)**:
  - Clean horizontal 5-step stepper (`1. Point` → `2. Quiesce` → `3. Transfer` → `4. Restore` → `5. Cutover`) with per-phase measured durations, workload name (`ledger.causeway`), route (`fra → a`), downtime, and sha256 checksum. Compact and quiet when idle/last-move, clearly highlighted in amber when in-flight.
- **Row 2 — Operational Band (2 columns: 58% Machines Table | 42% Live Event Timeline)**:
  - **Left (Machines Table — Tailscale/Virtax Console style)**: Filter tabs (`All`, `GCP Belgium (a)`, `boxd Frankfurt (fra)`, `Linked`), columns: `Machine`, `FQDN`, `Address`, `Cluster`, `Network`, `Status`. Clean 1px row dividers, subtle dot status (`● Running`, `● Moving`), `Linked` vs `Isolated` quiet tag, zero card clutter.
  - **Right (Live Event Timeline)**: Vertical timeline with relative timestamps (`2s ago`, `14s ago`, plus exact `HH:MM:SS` tooltip), quiet monochrome/semantic kind label, cluster tag, message, and right-aligned duration in tabular mono. Smooth custom dark/light scrollbar.
