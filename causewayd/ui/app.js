(() => {
  const $ = (id) => document.getElementById(id);

  function fmtBytes(b) {
    if (!b || b < 0) return "0 B";
    if (b >= 1073741824) return (b / 1073741824).toFixed(2) + " GiB";
    if (b >= 1048576) return (b / 1048576).toFixed(1) + " MiB";
    if (b >= 1024) return (b / 1024).toFixed(1) + " KiB";
    return b + " B";
  }

  function fmtAge(sec) {
    if (sec === undefined || sec === null || sec < 0) return "never";
    if (sec < 60) return sec + "s ago";
    if (sec < 3600) return Math.floor(sec / 60) + "m" + String(sec % 60).padStart(2, "0") + "s";
    return Math.floor(sec / 3600) + "h" + Math.floor((sec % 3600) / 60) + "m";
  }

  function fmtMs(ms) {
    if (!ms || ms <= 0) return "";
    if (ms >= 1000) return (ms / 1000).toFixed(2) + " s";
    if (ms >= 10) return ms.toFixed(1) + " ms";
    return ms.toFixed(2) + " ms";
  }

  function fmtTime(iso) {
    if (!iso) return "--:--:--";
    const d = new Date(iso);
    if (isNaN(d.getTime())) return "--:--:--";
    const hh = String(d.getHours()).padStart(2, "0");
    const mm = String(d.getMinutes()).padStart(2, "0");
    const ss = String(d.getSeconds()).padStart(2, "0");
    const ms = String(d.getMilliseconds()).padStart(3, "0");
    return hh + ":" + mm + ":" + ss + "." + ms;
  }

  function esc(s) {
    return String(s || "").replace(/[&<>"']/g, (c) => ({
      "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;", "'": "&#39;"
    }[c]));
  }

  function kindLabel(k) {
    switch (k) {
      case "vm_created": return "VM UP";
      case "vm_removed": return "VM DEL";
      case "vm_synced": return "VM SYNC";
      case "failover": return "FAILOVER";
      case "failback": return "FAILBACK";
      case "path_manual": return "PATH";
      case "move_phase": return "MOVE";
      case "move_done": return "MOVED";
      case "move_error": return "MOVE ERR";
      case "isolation": return "BLOCKED";
      default: return k.toUpperCase();
    }
  }

  function renderCluster(c, move) {
    const prefix = c.cluster === "a" ? "a" : "fra";
    const dot = $(prefix + "-online-dot");
    if (dot) dot.className = "status-dot " + (c.online ? "online" : "offline");

    const label = $(prefix + "-label");
    if (label && c.label) label.textContent = c.label;

    const meta = $(prefix + "-meta");
    if (meta) meta.textContent = (c.subnet || "") + " · wg0 " + (c.wg_ip || "");

    const vms = c.machines || [];
    const linkedCount = vms.filter((v) => v.linked).length;
    const countEl = $(prefix + "-count");
    if (countEl) countEl.textContent = linkedCount + " linked / " + vms.length + " VMs";

    const listEl = $(prefix + "-vms");
    if (listEl) {
      if (vms.length === 0) {
        listEl.innerHTML = '<div class="muted" style="padding:12px 4px;font-size:12px;">No VMs running</div>';
      } else {
        listEl.innerHTML = vms.map((v) => {
          const isMoving = move && move.active && move.machine === v.name && move.from_cluster === c.cluster;
          const cls = isMoving ? "moving" : (v.linked ? "linked" : "unlinked");
          const badge = isMoving
            ? '<span class="vm-badge moving">MOVING → ' + esc(move.to_cluster.toUpperCase()) + '</span>'
            : (v.linked
                ? '<span class="vm-badge linked">LINKED</span>'
                : '<span class="vm-badge unlinked">UNLINKED</span>');
          const fqdn = v.linked ? esc(v.fqdn || (v.name + "." + c.cluster + ".causeway")) : "isolated (non-cw-link)";
          return (
            '<div class="vm-card ' + cls + '">' +
              '<div class="vm-row-1">' +
                '<div class="vm-name-wrap">' +
                  '<span class="vm-name mono">' + esc(v.name) + '</span>' +
                '</div>' +
                badge +
              '</div>' +
              '<div class="vm-row-2">' +
                '<span class="vm-ip mono">' + esc(v.ip) + '</span>' +
                '<span class="vm-fqdn mono">' + fqdn + '</span>' +
              '</div>' +
            '</div>'
          );
        }).join("");
      }
    }

    const nft = c.nft || {};
    const nftEl = $(prefix + "-nft");
    if (nftEl) {
      nftEl.textContent = "out " + (nft.blocked_out_packets || 0) + " · in " + (nft.blocked_in_packets || 0) + " pkts";
    }
    const wgMini = $(prefix + "-wg-mini");
    if (wgMini && c.wireguard) {
      wgMini.textContent = (c.wireguard.iface || "wg0") + " :" + (c.wireguard.listen_port || 51820);
    }
  }

  function renderTunnel(t, move) {
    const isRelay = t.mode === "relay";
    const rttText = t.rtt_ms > 0 ? t.rtt_ms.toFixed(2) + " ms" : "-- ms";

    // Top bar path pill
    const pathPill = $("path-pill");
    pathPill.className = "pill pill-path " + (isRelay ? "relay" : "direct");
    $("path-pill-text").textContent = (isRelay ? "RELAY FAILOVER · " : "DIRECT · ") + rttText;

    $("active-endpoint").textContent = "active: " + (t.active_endpoint || "--");

    // SVG Direct vs Relay lines
    const directFlow = $("direct-flow");
    const relayFlowL = $("relay-flow-l");
    const relayFlowR = $("relay-flow-r");
    const relayNode = $("relay-node");
    const directBg = document.querySelector("#direct-badge .svg-pill-bg");
    const directTxt = $("direct-badge-text");

    if (isRelay) {
      directFlow.setAttribute("class", "path-flow direct-down");
      relayFlowL.setAttribute("class", "path-flow relay-active");
      relayFlowR.setAttribute("class", "path-flow relay-active");
      relayNode.setAttribute("class", "relay-node active");
      directBg.setAttribute("class", "svg-pill-bg down");
      directTxt.setAttribute("class", "svg-pill-text down");
      directTxt.textContent = "DIRECT PATH LOST";
      $("relay-state-text").textContent = "ACTIVE · " + rttText + " · ZERO KEYS";
    } else {
      directFlow.setAttribute("class", "path-flow direct-active");
      relayFlowL.setAttribute("class", "path-flow relay-idle");
      relayFlowR.setAttribute("class", "path-flow relay-idle");
      relayNode.setAttribute("class", "relay-node standby");
      directBg.setAttribute("class", "svg-pill-bg direct");
      directTxt.setAttribute("class", "svg-pill-text direct");
      directTxt.textContent = "DIRECT UDP · " + rttText;
      $("relay-state-text").textContent = "STANDBY · ZERO KEYS";
    }

    if (t.relay_endpoint) {
      $("relay-ep-text").textContent = t.relay_endpoint;
    }

    // Metrics cards
    $("m-rtt").textContent = rttText;
    const dRtt = t.direct_rtt_ms > 0 ? t.direct_rtt_ms.toFixed(1) + "ms" : "--";
    const rRtt = t.relay_rtt_ms > 0 ? t.relay_rtt_ms.toFixed(1) + "ms" : "--";
    $("m-rtt-sub").textContent = "direct " + dRtt + " · relay " + rRtt;

    const totalMbps = (t.rx_mbps || 0) + (t.tx_mbps || 0);
    $("m-rate").textContent = totalMbps >= 10
      ? totalMbps.toFixed(1) + " Mbps"
      : totalMbps.toFixed(2) + " Mbps";
    $("m-bytes").textContent = "rx " + fmtBytes(t.rx_bytes) + " · tx " + fmtBytes(t.tx_bytes);

    $("m-hs").textContent = fmtAge(t.handshake_age_sec);
    $("m-hs-sub").textContent = "ctrl: " + (t.controller || "fra") + (t.auto ? " (auto)" : " (manual)");

    $("m-fo").textContent = (t.failover_count || 0) + " / " + (t.failback_count || 0);
    $("m-fo-sub").textContent = t.last_switch_reason || "direct stable";

    // Moving VM pill animation on SVG
    const pill = $("move-pill");
    if (move && (move.active || (move.phase === "done" && Date.now() - (move.updated_unix_ms || 0) < 25000))) {
      const order = { inspect: 0.08, point: 0.20, quiesce: 0.38, transfer: 0.62, restore: 0.82, cutover: 0.94, done: 1.0 };
      const frac = order[move.phase] !== undefined ? order[move.phase] : 0.5;
      const fromLeft = move.from_cluster === "a";
      const x = fromLeft ? (145 + frac * 470) : (615 - frac * 470);
      const y = isRelay ? 115 : 94;
      pill.style.opacity = "1";
      pill.style.transition = "transform 0.45s ease-out, opacity 0.3s";
      pill.setAttribute("transform", "translate(" + x.toFixed(1) + ", " + y + ")");
      $("move-pill-text").textContent = (move.machine || "vm") + ".causeway";
    } else {
      pill.style.opacity = "0";
    }
  }

  function renderMove(move) {
    const card = $("move-card");
    const badge = $("move-vm-badge");
    const stats = $("move-stats");
    const phases = ["point", "quiesce", "transfer", "restore", "cutover"];

    if (!move || !move.machine) {
      card.className = "move-card";
      badge.textContent = "IDLE";
      stats.textContent = "Ready · causeway move <vm> --to <cluster>";
      phases.forEach((p) => {
        const el = document.querySelector('.phase-step[data-phase="' + p + '"]');
        if (el) el.className = "phase-step";
        const msEl = $("ph-" + p);
        if (msEl) msEl.textContent = "--";
      });
      return;
    }

    const dir = (move.from_cluster || "?").toUpperCase() + " → " + (move.to_cluster || "?").toUpperCase();
    card.className = "move-card " + (move.active ? "active" : (move.phase === "done" ? "done" : ""));
    badge.textContent = move.machine + ".causeway (" + dir + ")";

    if (move.active) {
      stats.textContent = (move.phase || "").toUpperCase() + " · " + (move.message || "in progress...");
    } else if (move.phase === "done") {
      const dt = move.downtime_ms ? "downtime " + fmtMs(move.downtime_ms) : "done";
      const hash = move.sha256 ? " · sha256 " + move.sha256.slice(0, 10) : "";
      const ips = (move.source_ip && move.target_ip) ? " · " + move.source_ip + " → " + move.target_ip : "";
      stats.textContent = dt + ips + hash;
    } else if (move.error) {
      stats.textContent = "ERROR: " + move.error;
    }

    const idxMap = { inspect: -1, point: 0, quiesce: 1, transfer: 2, restore: 3, cutover: 4, done: 5 };
    const curIdx = idxMap[move.phase] !== undefined ? idxMap[move.phase] : -1;
    const pms = move.phase_ms || {};

    phases.forEach((p, idx) => {
      const el = document.querySelector('.phase-step[data-phase="' + p + '"]');
      if (!el) return;
      if (move.phase === "done" || idx < curIdx) {
        el.className = "phase-step done";
      } else if (idx === curIdx && move.active) {
        el.className = "phase-step active";
      } else {
        el.className = "phase-step";
      }
      const msEl = $("ph-" + p);
      if (msEl) {
        msEl.textContent = pms[p] ? fmtMs(pms[p]) : (idx === curIdx && move.active ? "..." : "--");
      }
    });
  }

  function renderEvents(events) {
    const list = $("event-list");
    $("event-count").textContent = (events ? events.length : 0) + " events";
    if (!events || events.length === 0) {
      list.innerHTML = '<div class="event-empty muted">Listening for Cluster/Events, path transitions, and cross-cloud moves...</div>';
      return;
    }
    list.innerHTML = events.slice(0, 30).map((ev) => {
      const dur = ev.duration_ms > 0 ? fmtMs(ev.duration_ms) : "";
      const durCls = (ev.kind === "failover" || ev.kind === "move_done") ? "ev-dur warn" : "ev-dur";
      return (
        '<div class="event-row">' +
          '<span class="ev-ts mono">' + fmtTime(ev.ts) + '</span>' +
          '<span class="ev-cl mono">' + esc(ev.cluster || "-") + '</span>' +
          '<span class="ev-kind ' + esc(ev.kind) + '">' + esc(kindLabel(ev.kind)) + '</span>' +
          '<span class="ev-msg"><span class="ev-title">' + esc(ev.title) + '</span>' +
            (ev.detail ? '<span class="ev-detail mono">' + esc(ev.detail) + '</span>' : '') +
          '</span>' +
          '<span class="' + durCls + ' mono">' + esc(dur) + '</span>' +
        '</div>'
      );
    }).join("");
  }

  function renderIsolation(iso, clusters, tunnel) {
    const total = iso.total_blocked_packets || 0;
    const pill = $("iso-pill");
    pill.className = "pill pill-iso" + (total > 0 ? " has-drops" : "");
    $("iso-pill-val").textContent = total + " pkts";

    const totalEl = $("iso-total-pkts");
    totalEl.textContent = String(total);
    totalEl.className = "iso-stat-val mono" + (total > 0 ? " rose" : "");
    $("iso-total-bytes").textContent = fmtBytes(iso.total_blocked_bytes || 0) + " dropped";
    $("iso-split").textContent = (iso.blocked_out_packets || 0) + " / " + (iso.blocked_in_packets || 0);

    for (const c of (clusters || [])) {
      const n = c.nft || {};
      const el = $("iso-" + c.cluster + "-detail");
      if (el) {
        el.textContent = "out " + (n.blocked_out_packets || 0) + " pkts (" + fmtBytes(n.blocked_out_bytes || 0) + ") · in " +
          (n.blocked_in_packets || 0) + " pkts (" + fmtBytes(n.blocked_in_bytes || 0) + ")";
      }
    }
    $("iso-mode-detail").textContent = (tunnel.mode || "direct") + (tunnel.auto ? " (auto)" : " (manual)");
  }

  function applyState(st) {
    if (!st) return;
    $("net-name").textContent = st.network || "cw-link";
    $("served-by").textContent = st.served_by || "--";

    for (const c of (st.clusters || [])) {
      renderCluster(c, st.move);
    }
    renderTunnel(st.tunnel || {}, st.move);
    renderMove(st.move);
    renderEvents(st.events || []);
    renderIsolation(st.isolation || {}, st.clusters || [], st.tunnel || {});
  }

  function connectSSE() {
    const es = new EventSource("/api/events");
    es.onopen = () => {
      $("sse-label").textContent = "LIVE · SSE";
    };
    es.addEventListener("state", (e) => {
      try {
        applyState(JSON.parse(e.data));
      } catch (_) {}
    });
    es.onerror = () => {
      $("sse-label").textContent = "RECONNECTING...";
    };
  }

  // Fetch initial snapshot immediately, then attach SSE
  fetch("/api/state")
    .then((r) => r.json())
    .then(applyState)
    .catch(() => {});
  connectSSE();
})();
