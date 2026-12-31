(function () {
  "use strict";

  const $ = (id) => document.getElementById(id);

  function saveTheme(theme) {
    try { localStorage.setItem("causeway-theme", theme); } catch (_) {}
  }

  function initTheme() {
    const params = new URLSearchParams(window.location.search);
    const paramTheme = params.get("theme");
    let saved = null;
    try { saved = localStorage.getItem("causeway-theme"); } catch (_) {}
    const explicit = paramTheme === "light" || paramTheme === "dark";
    const theme = explicit ? paramTheme : (saved === "light" || saved === "dark" ? saved : "dark");
    if (explicit) saveTheme(theme);
    applyTheme(theme);

    const btn = $("theme-toggle");
    if (btn) {
      btn.addEventListener("click", (e) => {
        const option = e.target.closest("[data-set-theme]");
        if (!option) return;
        const next = option.getAttribute("data-set-theme");
        saveTheme(next);
        applyTheme(next);
        const url = new URL(window.location.href);
        if (url.searchParams.has("theme")) {
          url.searchParams.delete("theme");
          window.history.replaceState(null, "", url);
        }
      });
    }
    window.addEventListener("storage", (e) => {
      if (e.key === "causeway-theme" && (e.newValue === "light" || e.newValue === "dark")) applyTheme(e.newValue);
    });
  }

  function applyTheme(theme) {
    document.documentElement.setAttribute("data-theme", theme);
    document.querySelectorAll("[data-set-theme]").forEach((b) => {
      b.setAttribute("aria-pressed", String(b.getAttribute("data-set-theme") === theme));
    });
  }

  const CLUSTER_INFO = {
    a: { country: "Belgium", provider: "Google Cloud" },
    fra: { country: "Germany", provider: "boxd" }
  };

  function clusterMark(kind, id) {
    const info = CLUSTER_INFO[id];
    if (!info) return "";
    const flag = kind === "flag";
    const label = flag ? info.country : info.provider;
    return '<svg class="mark mark-' + kind + '" viewBox="' + (flag ? "0 0 15 11" : "0 0 16 16") +
      '" role="img" aria-label="' + label + '"><title>' + label + '</title><use href="#mark-' + kind + '-' + id + '" ' +
      (flag ? "" : 'width="16" height="16"') + '/></svg>'.replace("</svg>", (flag ? '<rect x=".35" y=".35" width="14.3" height="10.3" rx="1" class="flag-edge"/>' : "") + "</svg>");
  }

  function clusterLabel(id, name) {
    const label = String(name == null ? "" : name)
      .replace(/&/g, "&amp;").replace(/</g, "&lt;").replace(/>/g, "&gt;").replace(/"/g, "&quot;");
    if (!CLUSTER_INFO[id]) return label;
    return '<span class="cluster-label">' + clusterMark("provider", id) + '<span>' + label + '</span>' + clusterMark("flag", id) + '</span>';
  }

  function positionTopologyFlags() {
    for (const id of ["a", "fra"]) {
      const title = $("node-" + id + "-title");
      const flag = document.querySelector('[data-topo-flag="' + id + '"]');
      if (title && flag) {
        const x = Number(title.getAttribute("x")) + title.getComputedTextLength() + 6;
        flag.setAttribute("x", x.toFixed(2));
      }
    }
  }

  let activeFilter = "all";
  let lastState = null;

  function initFilters() {
    const container = $("cluster-filter");
    if (!container) return;
    container.addEventListener("click", (e) => {
      const btn = e.target.closest(".seg-btn");
      if (!btn) return;
      activeFilter = btn.getAttribute("data-filter") || "all";
      container.querySelectorAll(".seg-btn").forEach((b) => {
        b.classList.toggle("active", b === btn);
      });
      if (lastState) renderMachinesTable(lastState.clusters || [], lastState.move);
    });
  }

  const MAX_SAMPLES = 120;
  const rttHistory = [];
  const tputHistory = [];

  function pushSample(arr, val) {
    if (typeof val !== "number" || !isFinite(val) || val < 0) return;
    arr.push(val);
    if (arr.length > MAX_SAMPLES) arr.shift();
  }

  function renderSparkline(opts) {
    const line = $(opts.lineId);
    const area = $(opts.areaId);
    const tip = $(opts.tipId);
    const data = opts.data;
    if (!line || !area || data.length === 0) return;

    const pts = data.length === 1 ? [data[0], data[0]] : data;
    const W = 260, H = 52, padTop = 6, padBot = 4;
    const rawMin = Math.min(...pts);
    const rawMax = Math.max(...pts);

    let min, max;
    if (opts.anchorZero) {
      min = 0;
      max = Math.max(opts.minCeiling || 1.0, rawMax * 1.25);
    } else {
      min = rawMin;
      max = rawMax;
      if (max - min < 0.8) {
        const mid = (max + min) / 2;
        min = Math.max(0, mid - 0.5);
        max = mid + 0.5;
      } else {
        const pad = (max - min) * 0.15;
        min = Math.max(0, min - pad);
        max = max + pad;
      }
    }

    const span = max - min || 1;
    const coords = pts.map((v, i) => {
      const x = (i / (pts.length - 1)) * (W - 4);
      const y = H - padBot - ((v - min) / span) * (H - padTop - padBot);
      return [x, y];
    });

    const dLine = coords.map((p, i) => (i === 0 ? "M" : "L") + p[0].toFixed(1) + " " + p[1].toFixed(1)).join(" ");
    const last = coords[coords.length - 1];
    const dArea = dLine + " L " + last[0].toFixed(1) + " " + H + " L 0 " + H + " Z";
    line.setAttribute("d", dLine);
    area.setAttribute("d", dArea);

    if (tip) {
      tip.setAttribute("cx", last[0].toFixed(1));
      tip.setAttribute("cy", last[1].toFixed(1));
      tip.style.display = "block";
    }

    if (opts.colorMode) {
      line.setAttribute("class", "spark-line spark-line-" + opts.colorMode);
      area.setAttribute("class", "spark-area spark-area-" + opts.colorMode);
      if (tip) tip.setAttribute("class", "spark-tip spark-tip-" + opts.colorMode);
    }

    const minEl = $(opts.minId);
    const maxEl = $(opts.maxId);
    const d = opts.decimals != null ? opts.decimals : 1;
    if (minEl) minEl.textContent = (opts.anchorZero ? "0.00 " : "min " + rawMin.toFixed(d) + " ") + opts.unit;
    if (maxEl) maxEl.textContent = "peak " + rawMax.toFixed(d) + " " + opts.unit;
  }

  function esc(s) {
    return String(s == null ? "" : s)
      .replace(/&/g, "&amp;")
      .replace(/</g, "&lt;")
      .replace(/>/g, "&gt;")
      .replace(/"/g, "&quot;");
  }

  function fmtBytes(b) {
    if (!b || b <= 0) return "0 B";
    const u = ["B", "KiB", "MiB", "GiB", "TiB"];
    let i = 0, v = b;
    while (v >= 1024 && i < u.length - 1) { v /= 1024; i++; }
    return (i === 0 ? v.toFixed(0) : v.toFixed(1)) + " " + u[i];
  }

  function fmtAge(sec) {
    if (sec == null || sec < 0) return "never";
    if (sec < 60) return sec + "s ago";
    const m = Math.floor(sec / 60);
    const s = sec % 60;
    return m + "m " + s + "s ago";
  }

  function fmtMs(ms) {
    if (ms == null || ms <= 0) return "--";
    if (ms >= 1000) return (ms / 1000).toFixed(2) + " s";
    if (ms >= 100) return ms.toFixed(0) + " ms";
    return ms.toFixed(1) + " ms";
  }

  function fmtRelTime(ts, unixMs) {
    const t = unixMs && unixMs > 0 ? unixMs : (ts ? new Date(ts).getTime() : NaN);
    if (!isFinite(t)) return "--";
    const diff = Math.max(0, Math.floor((Date.now() - t) / 1000));
    if (diff < 2) return "just now";
    if (diff < 60) return diff + "s ago";
    const m = Math.floor(diff / 60);
    if (m < 60) return m + "m ago";
    const h = Math.floor(m / 60);
    return h + "h ago";
  }

  function fmtExactTime(ts, unixMs) {
    const d = unixMs && unixMs > 0 ? new Date(unixMs) : (ts ? new Date(ts) : null);
    if (!d || !isFinite(d.getTime())) return ts || "";
    const p = (n, w) => String(n).padStart(w || 2, "0");
    return p(d.getHours()) + ":" + p(d.getMinutes()) + ":" + p(d.getSeconds()) + "." + p(d.getMilliseconds(), 3);
  }

  function kindMeta(k) {
    switch (k) {
      case "vm_created":
      case "vm_create":  return { label: "Created",  cls: "create", dot: "dot-ok" };
      case "vm_removed":
      case "vm_delete":  return { label: "Removed",  cls: "del",    dot: "dot-muted" };
      case "vm_synced":
      case "sync":       return { label: "Synced",   cls: "sync",   dot: "dot-muted" };
      case "failover":   return { label: "Failover", cls: "warn",   dot: "dot-warn" };
      case "failback":   return { label: "Failback", cls: "create", dot: "dot-ok" };
      case "blocked":    return { label: "Blocked",  cls: "err",    dot: "dot-err" };
      case "move_phase":
      case "move":       return { label: "Move",     cls: "warn",   dot: "dot-warn" };
      case "move_done":  return { label: "Moved",    cls: "create", dot: "dot-ok" };
      default:           return { label: k || "Event", cls: "sync", dot: "dot-muted" };
    }
  }

  function shortClusterName(c) {
    if (c === "a") return "GCP · a";
    if (c === "fra") return "boxd · fra";
    return c || "--";
  }

  function renderClusterNodes(clusters) {
    for (const c of clusters) {
      const id = c.cluster === "a" ? "a" : "fra";
      const dot = $("node-" + id + "-dot");
      if (dot) dot.setAttribute("class", "node-dot " + (c.online ? "ok" : "offline"));

      const title = $("node-" + id + "-title");
      if (title && c.label) {
        title.textContent = c.label.split(" (")[0];
      }

      const code = $("node-" + id + "-code");
      if (code) {
        const arch = (c.arch || "").toLowerCase().includes("amd") ? "AMD" : "INTEL";
        code.textContent = c.cluster.toUpperCase() + " · " + arch + (c.behind_nat ? " · NAT" : "");
      }

      const subnet = $("node-" + id + "-subnet");
      if (subnet) subnet.textContent = c.subnet || "--";

      const wg = $("node-" + id + "-wg");
      if (wg) {
        const port = (c.wireguard && c.wireguard.listen_port) || 51820;
        wg.textContent = (c.wg_ip || "--") + " :" + port;
      }

      const vms = c.machines || [];
      const linked = vms.filter((v) => v.linked).length;
      const vmEl = $("node-" + id + "-vms");
      if (vmEl) vmEl.textContent = linked + " linked / " + vms.length + " total";
    }
  }

  function renderTunnel(t, move) {
    const isRelay = t.mode === "relay";
    const rttVal = t.rtt_ms > 0 ? t.rtt_ms : 0;
    const rttText = rttVal > 0 ? rttVal.toFixed(2) + " ms" : "-- ms";

    const pathDot = $("path-dot");
    if (pathDot) pathDot.className = "dot " + (isRelay ? "dot-warn" : "dot-ok");
    $("path-mode-label").textContent = isRelay ? "Relay Failover" : "Direct";
    $("path-rtt-label").textContent = rttText;

    $("topo-mtu").textContent = "MTU " + (t.mtu || 1392);
    $("active-endpoint").textContent = t.active_endpoint || "--";

    const directFlow = $("direct-flow");
    const relayFlowL = $("relay-flow-l");
    const relayFlowR = $("relay-flow-r");
    const relayNode = $("relay-node");
    const relayDot = $("relay-dot");
    const directBg = $("direct-label-bg");
    const directDot = $("direct-label-dot");
    const directTxt = $("direct-label-text");

    if (isRelay) {
      directFlow.setAttribute("class", "path-flow direct-down");
      relayFlowL.setAttribute("class", "path-flow relay-active");
      relayFlowR.setAttribute("class", "path-flow relay-active");
      relayNode.setAttribute("class", "relay-node active");
      relayDot.setAttribute("class", "node-dot warn");
      directBg.setAttribute("class", "svg-label-bg down");
      directDot.setAttribute("class", "node-dot idle");
      directTxt.setAttribute("class", "svg-label-text down");
      directTxt.textContent = "Direct path unreachable";
      $("relay-badge-text").textContent = "ACTIVE · " + (rttVal > 0 ? rttVal.toFixed(1) + " ms" : "--");
      $("relay-state-text").textContent = "Zero keys";
    } else {
      directFlow.setAttribute("class", "path-flow direct-active");
      relayFlowL.setAttribute("class", "path-flow relay-idle");
      relayFlowR.setAttribute("class", "path-flow relay-idle");
      relayNode.setAttribute("class", "relay-node");
      relayDot.setAttribute("class", "node-dot idle");
      directBg.setAttribute("class", "svg-label-bg");
      directDot.setAttribute("class", "node-dot ok");
      directTxt.setAttribute("class", "svg-label-text");
      directTxt.textContent = "Direct UDP · " + rttText;
      $("relay-badge-text").textContent = "STANDBY";
      $("relay-state-text").textContent = "Zero keys";
    }

    if (t.relay_endpoint) {
      $("relay-ep-text").textContent = t.relay_endpoint;
    }

    const moveChip = $("move-chip");
    if (move && move.active && move.machine) {
      moveChip.style.display = "block";
      const arrow = (move.from_cluster || "?").toLowerCase() + " → " + (move.to_cluster || "?").toLowerCase();
      $("move-chip-text").textContent = move.machine + ".causeway · " + arrow;
    } else {
      moveChip.style.display = "none";
    }

    const dRtt = t.direct_rtt_ms > 0 ? t.direct_rtt_ms.toFixed(1) + " ms" : "--";
    const rRtt = t.relay_rtt_ms > 0 ? t.relay_rtt_ms.toFixed(1) + " ms" : "--";
    $("ft-direct-rtt").textContent = dRtt;
    $("ft-relay-rtt").textContent = rRtt;
    $("ft-hs").textContent = fmtAge(t.handshake_age_sec);
    $("ft-ctrl").textContent = (t.controller || "fra") + (t.auto ? " (auto)" : " (manual)");

    $("m-rtt").textContent = rttVal > 0 ? rttVal.toFixed(2) : "--";
    $("m-rtt-sub").textContent = "direct " + dRtt + " · relay " + rRtt;
    const rttTag = $("kpi-rtt-mode");
    rttTag.textContent = isRelay ? "Relay" : "Direct";
    rttTag.className = "kpi-tag" + (isRelay ? " warn" : "");

    const totalMbps = (t.rx_mbps || 0) + (t.tx_mbps || 0);
    $("m-tput").textContent = totalMbps.toFixed(2);
    $("m-bytes").textContent = "rx " + fmtBytes(t.rx_bytes) + " · tx " + fmtBytes(t.tx_bytes);

    $("m-hs").textContent = fmtAge(t.handshake_age_sec);
    $("m-auto-tag").textContent = t.auto ? "Auto" : "Manual";
    $("m-fo").textContent = (t.failover_count || 0) + " / " + (t.failback_count || 0);
    const reasonEl = $("m-fo-sub");
    reasonEl.textContent = t.last_switch_reason || "direct stable";
    reasonEl.title = t.last_switch_reason || "direct stable";

    if (rttVal > 0) pushSample(rttHistory, rttVal);
    pushSample(tputHistory, totalMbps);
    renderSparkline({
      lineId: "spark-rtt-line", areaId: "spark-rtt-area", tipId: "spark-rtt-tip",
      minId: "spark-rtt-min", maxId: "spark-rtt-max",
      data: rttHistory, unit: "ms", decimals: 1, anchorZero: false,
      colorMode: isRelay ? "warn" : "ok"
    });
    renderSparkline({
      lineId: "spark-tput-line", areaId: "spark-tput-area", tipId: "spark-tput-tip",
      minId: "spark-tput-min", maxId: "spark-tput-max",
      data: tputHistory, unit: "Mbps", decimals: 2, anchorZero: true, minCeiling: 1.0,
      colorMode: "accent"
    });
  }

  function renderIsolation(iso, clusters) {
    $("iso-total").textContent = String(iso.total_blocked_packets || 0);
    $("iso-total-bytes").textContent = fmtBytes(iso.total_blocked_bytes || 0) + " dropped";

    for (const c of (clusters || [])) {
      const n = c.nft || {};
      const el = $("iso-" + c.cluster + "-detail");
      if (el) {
        el.textContent = "out " + (n.blocked_out_packets || 0) + " · in " + (n.blocked_in_packets || 0);
      }
    }
  }

  function renderMove(move) {
    const panel = $("move-panel");
    const badge = $("move-target-badge");
    const stats = $("move-stats");
    const phases = ["point", "quiesce", "transfer", "restore", "cutover"];

    if (!move || !move.machine) {
      panel.className = "panel move-panel";
      badge.textContent = "Idle";
      badge.removeAttribute("data-html");
      stats.textContent = "No active move — run causeway move <vm> --to <cluster>";
      for (const p of phases) {
        const el = document.querySelector('.step[data-phase="' + p + '"]');
        if (el) {
          el.className = "step";
          el.querySelector(".step-ms").textContent = "--";
        }
      }
      return;
    }

    const dir = (move.from_cluster || "?").toLowerCase() + " → " + (move.to_cluster || "?").toLowerCase();
    panel.className = "panel move-panel" + (move.active ? " active" : (move.phase === "done" ? " done" : ""));
    const from = (move.from_cluster || "?").toLowerCase();
    const to = (move.to_cluster || "?").toLowerCase();
    const badgeHtml = '<span>' + esc(move.machine) + '.causeway</span><span class="move-sep">·</span>' +
      clusterLabel(from, from) + '<span class="move-sep">→</span>' + clusterLabel(to, to);
    if (badge.getAttribute("data-html") !== badgeHtml) {
      badge.innerHTML = badgeHtml;
      badge.setAttribute("data-html", badgeHtml);
    }

    if (move.active) {
      stats.textContent = (move.phase || "").toUpperCase() + " — " + (move.message || "in progress…");
    } else if (move.phase === "done") {
      const parts = [];
      if (move.downtime_ms) parts.push("downtime " + fmtMs(move.downtime_ms));
      if (move.source_ip && move.target_ip) parts.push(move.source_ip + " → " + move.target_ip);
      if (move.sha256) parts.push("sha256 " + move.sha256.slice(0, 10));
      stats.textContent = parts.join(" · ") || "Complete";
    } else if (move.error) {
      stats.textContent = "Error: " + move.error;
    }

    const idxMap = { inspect: 0, point: 0, quiesce: 1, transfer: 2, restore: 3, cutover: 4, done: 5 };
    const curIdx = idxMap[move.phase] !== undefined ? idxMap[move.phase] : -1;
    const pms = move.phase_ms || {};

    phases.forEach((p, idx) => {
      const el = document.querySelector('.step[data-phase="' + p + '"]');
      if (!el) return;
      let cls = "step";
      if (move.phase === "done" || idx < curIdx) cls += " done";
      else if (idx === curIdx && move.active) cls += " active";
      el.className = cls;
      el.querySelector(".step-ms").textContent = pms[p] ? fmtMs(pms[p]) : (idx === curIdx && move.active ? "…" : "--");
    });
  }

  function renderMachinesTable(clusters, move) {
    const tbody = $("machines-tbody");
    const rows = [];

    for (const c of clusters) {
      for (const v of (c.machines || [])) {
        rows.push({
          ...v,
          cluster: c.cluster,
          clusterLabel: shortClusterName(c.cluster),
        });
      }
    }

    rows.sort((x, y) => {
      if (x.linked !== y.linked) return x.linked ? -1 : 1;
      if (x.cluster !== y.cluster) return x.cluster.localeCompare(y.cluster);
      return (x.name || "").localeCompare(y.name || "");
    });

    const linkedCount = rows.filter((r) => r.linked).length;
    $("vm-total-count").textContent = String(rows.length);
    const sub = $("vm-linked-sub");
    if (sub) sub.textContent = linkedCount + " linked · " + (rows.length - linkedCount) + " isolated";

    const filtered = rows.filter((r) => {
      if (activeFilter === "a") return r.cluster === "a";
      if (activeFilter === "fra") return r.cluster === "fra";
      if (activeFilter === "linked") return !!r.linked;
      return true;
    });

    if (filtered.length === 0) {
      tbody.innerHTML = '<tr><td colspan="6" class="empty-cell">No machines match this filter</td></tr>';
      return;
    }

    tbody.innerHTML = filtered.map((v) => {
      const isMoving = move && move.active && move.machine === v.name && move.from_cluster === v.cluster;
      const phaseLower = (v.phase || "running").toLowerCase();
      let statusHtml;
      if (isMoving) {
        statusHtml = '<span class="status-chip moving"><span class="dot dot-warn"></span>Moving → ' + esc((move.to_cluster || "").toLowerCase()) + '</span>';
      } else if (phaseLower === "running" || phaseLower === "started" || phaseLower === "") {
        statusHtml = '<span class="status-chip running"><span class="dot dot-ok"></span>Running</span>';
      } else {
        statusHtml = '<span class="status-chip other"><span class="dot dot-muted"></span>' + esc(v.phase) + '</span>';
      }

      const fqdn = v.linked
        ? '<span class="mono">' + esc(v.fqdn || (v.name + "." + v.cluster + ".causeway")) + '</span>'
        : '<span class="muted">—</span>';

      const linkTag = v.linked
        ? '<span class="link-tag">Linked</span>'
        : '<span class="link-tag isolated">Isolated</span>';

      const shortId = v.id ? '<span class="vm-id mono">' + esc(v.id.slice(0, 14)) + '</span>' : "";

      return (
        '<tr class="' + (isMoving ? "row-moving" : "") + '">' +
          '<td><span class="vm-name">' + esc(v.name || v.id) + '</span>' + shortId + '</td>' +
          '<td>' + statusHtml + '</td>' +
          '<td class="mono">' + esc(v.ip || "—") + '</td>' +
          '<td>' + fqdn + '</td>' +
          '<td class="cluster-cell">' + clusterLabel(v.cluster, v.clusterLabel) + '</td>' +
          '<td class="col-right">' + linkTag + '</td>' +
        '</tr>'
      );
    }).join("");
  }

  function renderEvents(events) {
    const list = $("event-list");
    $("event-count").textContent = String(events ? events.length : 0);

    if (!events || events.length === 0) {
      list.innerHTML = '<div class="empty-cell">Listening for cluster events, path transitions, and moves…</div>';
      return;
    }

    list.innerHTML = events.slice(0, 35).map((ev) => {
      const km = kindMeta(ev.kind);
      const dur = ev.duration_ms && ev.duration_ms > 0 ? fmtMs(ev.duration_ms) : "";
      const titleText = ev.title || ev.message || "";
      const detailHtml = ev.detail ? '<span class="ev-detail">' + esc(ev.detail) + '</span>' : "";
      const exact = fmtExactTime(ev.ts, ev.unix_ms);
      const rel = fmtRelTime(ev.ts, ev.unix_ms);
      return (
        '<div class="event-row">' +
          '<span class="ev-time mono" title="' + esc(exact) + '">' + esc(rel) + '</span>' +
          '<span class="ev-cluster mono">' + esc(ev.cluster || "--") + '</span>' +
          '<span class="ev-kind ' + km.cls + '"><span class="dot ' + km.dot + '"></span>' + esc(km.label) + '</span>' +
          '<span class="ev-msg" title="' + esc(titleText + (ev.detail ? " — " + ev.detail : "")) + '">' + esc(titleText) + detailHtml + '</span>' +
          '<span class="ev-dur mono">' + esc(dur) + '</span>' +
        '</div>'
      );
    }).join("");
  }

  function applyState(st) {
    if (!st) return;
    lastState = st;
    $("net-name").textContent = st.network || "cw-link";
    $("served-by").textContent = st.served_by || "--";
    renderClusterNodes(st.clusters || []);
    positionTopologyFlags();
    renderTunnel(st.tunnel || {}, st.move);
    renderIsolation(st.isolation || {}, st.clusters || []);
    renderMove(st.move);
    renderMachinesTable(st.clusters || [], st.move);
    renderEvents(st.events || []);
  }

  function setSSEStatus(ok, text) {
    $("sse-dot").className = "dot " + (ok ? "dot-ok" : "dot-warn");
    $("sse-text").textContent = text;
  }

  function connect() {
    fetch("/api/state")
      .then((r) => r.json())
      .then(applyState)
      .catch(() => {});

    const es = new EventSource("/api/events");
    es.onopen = () => setSSEStatus(true, "Live");
    es.addEventListener("state", (e) => {
      try { applyState(JSON.parse(e.data)); } catch (_) {}
    });
    es.onerror = () => setSSEStatus(false, "Reconnecting");
  }

  initTheme();
  initFilters();
  positionTopologyFlags();
  if (document.fonts && document.fonts.ready) document.fonts.ready.then(positionTopologyFlags);
  connect();
})();
