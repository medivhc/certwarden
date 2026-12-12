/* certwarden dashboard prototype.
 * Reads status.json (protocol.Snapshot) and renders it without external
 * dependencies. All data is inserted with textContent; no HTML from the
 * snapshot is ever evaluated.
 */
(() => {
  "use strict";

  const STATUS_URL = "status.json";
  const REFRESH_MS = 60 * 1000;
  const FETCH_TIMEOUT_MS = 10 * 1000;
  const STALE_MS = 10 * 60 * 1000;
  const OFFLINE_MS = 12 * 60 * 60 * 1000;
  const THEME_KEY = "certwarden.dashboard.theme";

  const STATE_LABELS = {
    ok: "健康",
    warning: "关注",
    critical: "严重",
    expired: "已过期",
    revoked: "已吊销",
  };

  const SORT_LABELS = {
    urgency: "紧急程度",
    days: "剩余天数",
    domain: "域名",
    expiry: "到期时间",
    issuer: "签发者",
  };

  const RELOAD_LABELS = {
    ok: "成功",
    success: "成功",
    succeeded: "成功",
    failed: "失败",
    error: "失败",
    skipped: "跳过",
    unknown: "未知",
    "": "未知",
  };

  const view = {
    data: null,
    filter: "all",
    query: "",
    sort: "urgency",
    expanded: new Set(),
    loading: false,
    lastFetch: 0,
  };

  const el = (tag, className, text) => {
    const node = document.createElement(tag);
    if (className) node.className = className;
    if (text !== undefined && text !== null) node.textContent = String(text);
    return node;
  };

  const $ = (id) => document.getElementById(id);

  const ui = {};

  function cacheUI() {
    ui.banner = $("banner");
    ui.refreshBtn = $("refresh-btn");
    ui.themeBtn = $("theme-btn");
    ui.search = $("search-input");
    ui.sort = $("sort-select");
    ui.certBody = $("cert-body");
    ui.certEmpty = $("cert-empty");
    ui.certTableWrap = $("cert-table-wrap");
    ui.agentBody = $("agent-body");
    ui.agentEmpty = $("agent-empty");
    ui.agentTableWrap = $("agent-table-wrap");
    ui.certCaption = $("cert-caption");
    ui.dataAge = $("data-age");
    ui.generatedAt = $("generated-at");
    ui.footerState = $("footer-state");
    ui.stat = {
      all: $("stat-total"),
      ok: $("stat-ok"),
      warning: $("stat-warning"),
      critical: $("stat-critical"),
      expired: $("stat-expired"),
      revoked: $("stat-revoked"),
      drift: $("stat-drift"),
    };
    ui.chip = {
      all: $("chip-all"),
      ok: $("chip-ok"),
      warning: $("chip-warning"),
      critical: $("chip-critical"),
      expired: $("chip-expired"),
      revoked: $("chip-revoked"),
      drift: $("chip-drift"),
    };
    ui.filters = Array.from(document.querySelectorAll("[data-filter]"));
  }

  /* ---------- formatting ---------- */

  function parseTime(value) {
    if (value === null || value === undefined || value === "") return null;
    if (typeof value === "number") {
      const ms = value < 1e12 ? value * 1000 : value;
      return Number.isFinite(ms) ? ms : null;
    }
    const ms = Date.parse(value);
    return Number.isNaN(ms) ? null : ms;
  }

  function clampInt(value, fallback = 0) {
    const n = Number(value);
    return Number.isFinite(n) ? Math.trunc(n) : fallback;
  }

  function formatDate(ms) {
    if (!ms) return "—";
    const d = new Date(ms);
    const y = d.getFullYear();
    const m = String(d.getMonth() + 1).padStart(2, "0");
    const day = String(d.getDate()).padStart(2, "0");
    return `${y}-${m}-${day}`;
  }

  function formatDateTime(ms) {
    if (!ms) return "—";
    const d = new Date(ms);
    const hh = String(d.getHours()).padStart(2, "0");
    const mm = String(d.getMinutes()).padStart(2, "0");
    return `${formatDate(ms)} ${hh}:${mm}`;
  }

  function formatRelative(ms) {
    if (!ms) return "从未";
    const diff = ms - Date.now();
    const abs = Math.abs(diff);
    const suffix = diff < 0 ? "前" : "后";
    if (abs < 15 * 1000) return "刚刚";
    if (abs < 60 * 1000) return `${Math.round(abs / 1000)} 秒${suffix}`;
    if (abs < 60 * 60 * 1000) return `${Math.round(abs / 60000)} 分钟${suffix}`;
    if (abs < 24 * 60 * 60 * 1000) return `${Math.round(abs / 3600000)} 小时${suffix}`;
    if (abs < 30 * 24 * 60 * 60 * 1000) return `${Math.round(abs / 86400000)} 天${suffix}`;
    return formatDate(ms);
  }

  function daysText(days) {
    if (days < 0) return `已过期 ${Math.abs(days)} 天`;
    if (days === 0) return "今天到期";
    return `剩余 ${days} 天`;
  }

  function normalizeState(value, days) {
    const state = String(value || "").toLowerCase();
    if (STATE_LABELS[state]) return state;
    if (state === "warn") return "warning";
    if (state === "healthy") return "ok";
    if (state === "revoke") return "revoked";
    if (days <= 0) return "expired";
    if (days <= 7) return "critical";
    if (days <= 30) return "warning";
    return "ok";
  }

  function normalizeReload(value) {
    const status = String(value || "").toLowerCase();
    return RELOAD_LABELS[status] !== undefined ? status : status || "unknown";
  }

  function reloadLabel(value) {
    const status = normalizeReload(value);
    return RELOAD_LABELS[status] || status;
  }

  function reloadFailed(value) {
    const status = normalizeReload(value);
    return status === "failed" || status === "error";
  }

  function uniqueStrings(values) {
    if (!Array.isArray(values)) return [];
    const seen = new Set();
    const out = [];
    for (const value of values) {
      const s = String(value || "").trim();
      if (s && !seen.has(s)) {
        seen.add(s);
        out.push(s);
      }
    }
    return out;
  }

  /* ---------- normalization ---------- */

  function normalizeAgentStatus(raw) {
    if (!raw || typeof raw !== "object") return null;
    const lastSeen = parseTime(raw.last_seen);
    return {
      id: String(raw.agent_id || ""),
      name: String(raw.agent_name || raw.agent_id || "unknown"),
      lastSeen,
      installedVersion: clampInt(raw.installed_version, 0),
      fingerprint: String(raw.fingerprint || ""),
      reloadStatus: normalizeReload(raw.reload_status),
      reloadError: String(raw.reload_error || ""),
      drift: raw.drift === true || raw.drift === "true" || raw.drift === 1,
    };
  }

  function normalizeRenewal(raw) {
    if (!raw || typeof raw !== "object") return null;
    return {
      id: String(raw.id || ""),
      trigger: String(raw.trigger || ""),
      status: String(raw.status || "").toLowerCase(),
      scheduledAt: parseTime(raw.scheduled_at),
      startedAt: parseTime(raw.started_at),
      finishedAt: parseTime(raw.finished_at),
      error: String(raw.error || ""),
    };
  }

  function normalizeCert(raw, index) {
    if (!raw || typeof raw !== "object") return null;
    const primaryDomain = String(raw.primary_domain || raw.id || `cert-${index + 1}`);
    const names = uniqueStrings(raw.names);
    if (names.length === 0) names.push(primaryDomain);
    const notAfter = parseTime(raw.not_after);
    const fallbackDays = notAfter
      ? Math.ceil((notAfter - Date.now()) / 86400000)
      : 0;
    const daysLeft = clampInt(raw.days_left, fallbackDays);
    const state = normalizeState(raw.state, daysLeft);
    const agents = (Array.isArray(raw.agents) ? raw.agents : [])
      .map(normalizeAgentStatus)
      .filter(Boolean);
    const drift = agents.some((a) => a.drift) || agents.some((a) => reloadFailed(a.reloadStatus));
    const id = String(raw.id || primaryDomain);
    return {
      id,
      primaryDomain,
      names,
      issuer: String(raw.issuer || "未知签发者"),
      notAfter,
      daysLeft,
      state,
      currentVersion: clampInt(raw.current_version, 0),
      lastRenewal: normalizeRenewal(raw.last_renewal),
      agents,
      drift,
      searchText: [
        id,
        primaryDomain,
        names.join(" "),
        String(raw.issuer || ""),
        agents.map((a) => `${a.name} ${a.id}`).join(" "),
      ].join(" ").toLowerCase(),
    };
  }

  function normalizeAgent(raw, index) {
    if (!raw || typeof raw !== "object") return null;
    const id = String(raw.id || raw.name || `agent-${index + 1}`);
    return {
      id,
      name: String(raw.name || id),
      version: String(raw.version || "unknown"),
      lastSeen: parseTime(raw.last_seen),
      installedCertificates: clampInt(raw.installed_certificates, 0),
      lastReloadStatus: normalizeReload(raw.last_reload_status),
    };
  }

  function normalize(raw) {
    if (!raw || typeof raw !== "object" || Array.isArray(raw)) {
      throw new Error("status.json 顶层必须是 JSON 对象");
    }
    const certificates = (Array.isArray(raw.certificates) ? raw.certificates : [])
      .map(normalizeCert)
      .filter(Boolean)
      .sort((a, b) => a.primaryDomain.localeCompare(b.primaryDomain));
    const agents = (Array.isArray(raw.agents) ? raw.agents : [])
      .map(normalizeAgent)
      .filter(Boolean);
    return {
      generatedAt: parseTime(raw.generated_at),
      certificates,
      agents,
      summary: computeSummary(certificates),
    };
  }

  function computeSummary(certificates) {
    const summary = { total: certificates.length, ok: 0, warning: 0, critical: 0, expired: 0, revoked: 0, drift: 0 };
    for (const cert of certificates) {
      summary[cert.state] += 1;
      if (cert.drift) summary.drift += 1;
    }
    return summary;
  }

  /* ---------- filtering / sorting ---------- */

  function matchesFilter(cert, filter) {
    if (filter === "all") return true;
    if (filter === "drift") return cert.drift;
    return cert.state === filter;
  }

  function matchesQuery(cert, query) {
    if (!query) return true;
    return query
      .split(/\s+/)
      .filter(Boolean)
      .every((token) => cert.searchText.includes(token));
  }

  function visibleCertificates() {
    const query = view.query.trim().toLowerCase();
    const list = view.data
      ? view.data.certificates.filter(
          (c) => matchesFilter(c, view.filter) && matchesQuery(c, query),
        )
      : [];
    const byDomain = (a, b) => a.primaryDomain.localeCompare(b.primaryDomain);
    switch (view.sort) {
      case "days":
        list.sort((a, b) => a.daysLeft - b.daysLeft || byDomain(a, b));
        break;
      case "domain":
        list.sort(byDomain);
        break;
      case "expiry":
        list.sort((a, b) => (a.notAfter || Infinity) - (b.notAfter || Infinity) || byDomain(a, b));
        break;
      case "issuer":
        list.sort((a, b) => a.issuer.localeCompare(b.issuer) || byDomain(a, b));
        break;
      case "urgency":
      default: {
        const rank = { expired: 0, critical: 1, warning: 2, ok: 3, revoked: 4 };
        list.sort(
          (a, b) =>
            (rank[a.state] ?? 9) - (rank[b.state] ?? 9) ||
            a.daysLeft - b.daysLeft ||
            byDomain(a, b),
        );
      }
    }
    return list;
  }

  /* ---------- rendering ---------- */

  function statePill(state) {
    return el("span", `pill state-${state}`, STATE_LABELS[state] || state);
  }

  function renderSummary(data) {
    const s = data ? data.summary : null;
    const values = {
      all: s ? s.total : null,
      ok: s ? s.ok : null,
      warning: s ? s.warning : null,
      critical: s ? s.critical : null,
      expired: s ? s.expired : null,
      revoked: s ? s.revoked : null,
      drift: s ? s.drift : null,
    };
    for (const [key, node] of Object.entries(ui.stat)) {
      if (node) node.textContent = values[key] === null ? "—" : values[key];
    }
    for (const [key, node] of Object.entries(ui.chip)) {
      if (node) node.textContent = values[key] === null ? 0 : values[key];
    }
    updateFilterUI();
  }

  function updateFilterUI() {
    for (const button of ui.filters) {
      const active = button.dataset.filter === view.filter;
      if (button.classList.contains("chip")) {
        button.classList.toggle("is-active", active);
        button.setAttribute("aria-pressed", String(active));
      } else {
        button.setAttribute("aria-pressed", String(active));
      }
    }
  }

  function renderCertificates() {
    const list = visibleCertificates();
    ui.certBody.replaceChildren();

    if (!view.data) {
      ui.certTableWrap.hidden = false;
      ui.certEmpty.hidden = true;
      const tr = el("tr", "placeholder-row");
      const td = el("td", null, "等待 status.json…");
      td.colSpan = 8;
      tr.append(td);
      ui.certBody.append(tr);
      ui.certCaption.textContent = "按紧急程度排序 · 点击行展开分发详情";
      return;
    }

    if (list.length === 0) {
      ui.certTableWrap.hidden = true;
      ui.certEmpty.hidden = false;
    } else {
      ui.certTableWrap.hidden = false;
      ui.certEmpty.hidden = true;
      list.forEach((cert, index) => {
        const detailID = `cert-detail-${index}`;
        ui.certBody.append(buildCertRow(cert, detailID));
        ui.certBody.append(buildDetailRow(cert, detailID));
      });
    }

    const total = view.data.certificates.length;
    const filterLabel = view.filter === "all" ? "全部" : STATE_LABELS[view.filter] || "漂移";
    ui.certCaption.textContent =
      `${list.length} / ${total} 张证书 · ${filterLabel} · 按${SORT_LABELS[view.sort] || "紧急程度"}排序 · 点击行展开`;
  }

  function buildCertRow(cert, detailID) {
    const tr = el("tr", `cert-row state-${cert.state}`);
    tr.dataset.state = cert.state;

    /* certificate */
    const tdCert = el("td");
    const toggle = el("button", "row-toggle");
    toggle.type = "button";
    toggle.setAttribute("aria-expanded", String(view.expanded.has(cert.id)));
    toggle.setAttribute("aria-controls", detailID);
    const chevron = el("span", "chevron");
    chevron.setAttribute("aria-hidden", "true");
    const names = el("span");
    names.append(el("span", "domain-name", cert.primaryDomain));
    names.append(
      el(
        "span",
        "san-count",
        cert.names.length > 1 ? `${cert.names.length} 个域名` : "单域名证书",
      ),
    );
    toggle.append(chevron, names);
    tdCert.append(toggle);

    /* state */
    const tdState = el("td");
    tdState.append(statePill(cert.state));

    /* days left */
    const tdDays = el("td", "days-cell");
    if (cert.state === "revoked") {
      tdDays.append(el("span", "days-num", "—"));
      tdDays.append(el("span", "days-unit", "已吊销"));
    } else {
      const days = el("span", "days-num", cert.daysLeft < 0 ? `-${Math.abs(cert.daysLeft)}` : cert.daysLeft);
      const unit = el("span", "days-unit", "天");
      tdDays.append(days, unit);
      const meter = document.createElement("progress");
      meter.className = `meter state-${cert.state}`;
      meter.max = 30;
      meter.value = Math.max(0, Math.min(cert.daysLeft, 30));
      meter.setAttribute("aria-label", daysText(cert.daysLeft));
      tdDays.append(meter);
    }

    /* expiry */
    const tdExpiry = el("td", "date-cell");
    tdExpiry.append(document.createTextNode(formatDate(cert.notAfter)));
    const rel = el("small", null, cert.notAfter ? daysText(cert.daysLeft) : "未知到期日");
    tdExpiry.append(rel);
    if (cert.notAfter) tdExpiry.title = new Date(cert.notAfter).toISOString();

    /* issuer */
    const tdIssuer = el("td");
    tdIssuer.append(el("span", "issuer", cert.issuer));
    tdIssuer.title = cert.issuer;

    /* version */
    const tdVersion = el("td");
    tdVersion.append(el("span", "version", `v${cert.currentVersion}`));

    /* distribution */
    const tdDist = el("td");
    const dist = el("div", "dist");
    if (cert.agents.length === 0) {
      dist.append(el("span", "dist-count is-zero", "未分发"));
    } else {
      const failed = cert.agents.filter((a) => reloadFailed(a.reloadStatus)).length;
      const label = failed > 0
        ? `${cert.agents.length} 节点 · ${failed} 重载失败`
        : `${cert.agents.length} 节点`;
      dist.append(el("span", "dist-count", label));
    }
    if (cert.agents.some((a) => a.drift)) {
      dist.append(el("span", "badge badge-drift", "版本漂移"));
    }
    if (cert.agents.some((a) => reloadFailed(a.reloadStatus))) {
      dist.append(el("span", "badge badge-fail", "重载失败"));
    }
    tdDist.append(dist);

    /* latest renewal */
    const tdRenewal = el("td");
    tdRenewal.append(buildRenewalSummary(cert.lastRenewal));

    tr.append(tdCert, tdState, tdDays, tdExpiry, tdIssuer, tdVersion, tdDist, tdRenewal);

    toggle.addEventListener("click", () => {
      const expanded = !view.expanded.has(cert.id);
      if (expanded) view.expanded.add(cert.id);
      else view.expanded.delete(cert.id);
      toggle.setAttribute("aria-expanded", String(expanded));
      const detail = document.getElementById(detailID);
      if (detail) detail.hidden = !expanded;
    });

    return tr;
  }

  function buildRenewalSummary(renewal) {
    const wrap = el("div", "renewal");
    if (!renewal) {
      wrap.append(el("span", "renewal-status is-none", "无记录"));
      return wrap;
    }
    const kind = renewalKind(renewal.status);
    wrap.append(el("span", `renewal-status is-${kind}`, renewalStatusLabel(renewal.status)));
    const parts = [];
    if (renewal.trigger) parts.push(renewal.trigger);
    if (renewal.scheduledAt) parts.push(formatRelative(renewal.scheduledAt));
    wrap.append(el("span", "renewal-meta", parts.join(" · ") || "—"));
    if (renewal.error) wrap.title = renewal.error;
    return wrap;
  }

  function renewalKind(status) {
    switch (String(status || "").toLowerCase()) {
      case "success":
      case "succeeded":
      case "ok":
      case "completed":
        return "success";
      case "failed":
      case "error":
        return "failed";
      case "running":
      case "in_progress":
      case "processing":
        return "running";
      case "scheduled":
      case "pending":
      case "queued":
        return "pending";
      default:
        return "none";
    }
  }

  function renewalStatusLabel(status) {
    switch (renewalKind(status)) {
      case "success": return "成功";
      case "failed": return "失败";
      case "running": return "进行中";
      case "pending": return "已计划";
      default: return status || "未知";
    }
  }

  function buildDetailRow(cert, detailID) {
    const tr = el("tr", "detail-row");
    tr.id = detailID;
    tr.hidden = !view.expanded.has(cert.id);
    const td = el("td");
    td.colSpan = 8;

    const grid = el("div", "detail-grid");

    const namesBlock = el("div", "detail-block");
    namesBlock.append(el("h3", null, `覆盖域名 · ${cert.names.length}`));
    const chips = el("div", "name-chips");
    for (const name of cert.names) chips.append(el("span", "name-chip", name));
    namesBlock.append(chips);

    const metaBlock = el("div", "detail-block");
    metaBlock.append(el("h3", null, "证书与续期"));
    const dl = el("dl", "kv-list");
    appendKV(dl, "证书 ID", cert.id);
    appendKV(dl, "当前版本", `v${cert.currentVersion}`);
    appendKV(dl, "到期时间", cert.notAfter ? `${formatDateTime(cert.notAfter)}（${daysText(cert.daysLeft)}）` : "未知");
    appendKV(dl, "签发者", cert.issuer);
    if (cert.lastRenewal) {
      appendKV(dl, "最近续期", `${renewalStatusLabel(cert.lastRenewal.status)}${cert.lastRenewal.trigger ? ` · ${cert.lastRenewal.trigger}` : ""}`);
      if (cert.lastRenewal.startedAt) appendKV(dl, "开始时间", formatDateTime(cert.lastRenewal.startedAt));
      if (cert.lastRenewal.finishedAt) appendKV(dl, "结束时间", formatDateTime(cert.lastRenewal.finishedAt));
      if (cert.lastRenewal.error) appendKV(dl, "错误", cert.lastRenewal.error, true);
    } else {
      appendKV(dl, "最近续期", "无记录");
    }
    metaBlock.append(dl);

    const agentsBlock = el("div", "agent-mini-grid");
    if (cert.agents.length === 0) {
      agentsBlock.append(el("span", "renewal-meta", "尚无 agent 安装该证书。"));
    } else {
      for (const agent of cert.agents) agentsBlock.append(buildAgentMini(agent));
    }

    grid.append(namesBlock, metaBlock, agentsBlock);
    td.append(grid);
    tr.append(td);
    return tr;
  }

  function appendKV(dl, key, value, isError = false) {
    dl.append(el("dt", null, key));
    const dd = el("dd", isError ? "is-error" : null, value);
    dd.title = String(value);
    dl.append(dd);
  }

  function buildAgentMini(agent) {
    const box = el("div", "agent-mini");
    const top = el("div", "agent-mini-top");
    top.append(el("span", "agent-mini-name", agent.name));
    if (agent.drift) {
      top.append(el("span", "badge badge-drift", "版本漂移"));
    } else if (reloadFailed(agent.reloadStatus)) {
      top.append(el("span", "badge badge-fail", "重载失败"));
    } else {
      top.append(el("span", "pill state-ok", "一致"));
    }
    box.append(top);

    const meta = el("div", "agent-mini-meta");
    meta.append(el("span", null, `安装 v${agent.installedVersion}`));
    meta.append(el("span", null, `上报 ${formatRelative(agent.lastSeen)}`));
    meta.append(el("span", null, `重载 ${reloadLabel(agent.reloadStatus)}`));
    if (agent.id) meta.append(el("code", null, agent.id));
    box.append(meta);
    if (agent.reloadError) box.title = agent.reloadError;
    return box;
  }

  function renderAgents() {
    const agents = view.data ? view.data.agents.slice().sort((a, b) => a.name.localeCompare(b.name)) : [];
    ui.agentBody.replaceChildren();
    if (agents.length === 0) {
      if (view.data) {
        ui.agentTableWrap.hidden = true;
        ui.agentEmpty.hidden = false;
      } else {
        ui.agentTableWrap.hidden = false;
        ui.agentEmpty.hidden = true;
        const tr = el("tr", "placeholder-row");
        const td = el("td", null, "等待 status.json…");
        td.colSpan = 5;
        tr.append(td);
        ui.agentBody.append(tr);
      }
      return;
    }
    ui.agentTableWrap.hidden = false;
    ui.agentEmpty.hidden = true;

    for (const agent of agents) {
      const offline = !agent.lastSeen || Date.now() - agent.lastSeen > OFFLINE_MS;
      const tr = el("tr", `agent-row${offline ? " is-offline" : ""}`);

      const tdName = el("td");
      const name = el("div", "agent-name");
      name.append(el("strong", null, agent.name));
      name.append(el("code", null, agent.id));
      tdName.append(name);

      const tdVersion = el("td");
      tdVersion.append(el("span", "agent-version", agent.version));

      const tdSeen = el("td");
      const seen = el("div", "last-seen");
      seen.append(el("span", null, agent.lastSeen ? formatRelative(agent.lastSeen) : "从未上报"));
      if (agent.lastSeen) seen.append(el("small", null, formatDateTime(agent.lastSeen)));
      if (offline) seen.title = "超过 12 小时未上报";
      tdSeen.append(seen);

      const tdCount = el("td");
      tdCount.append(el("span", "cert-count", agent.installedCertificates));

      const tdReload = el("td");
      const state = reloadFailed(agent.lastReloadStatus)
        ? "critical"
        : agent.lastReloadStatus === "ok" || agent.lastReloadStatus === "success" || agent.lastReloadStatus === "succeeded"
          ? "ok"
          : "unknown";
      tdReload.append(el("span", `pill state-${state}`, reloadLabel(agent.lastReloadStatus)));

      tr.append(tdName, tdVersion, tdSeen, tdCount, tdReload);
      ui.agentBody.append(tr);
    }
  }

  function renderGenerated() {
    if (!view.data) {
      ui.dataAge.textContent = "等待数据…";
      ui.dataAge.classList.remove("is-stale");
      ui.generatedAt.textContent = "generated_at —";
      return;
    }
    const generated = view.data.generatedAt;
    ui.generatedAt.textContent = generated ? `generated_at ${formatDateTime(generated)}` : "generated_at —";
    ui.generatedAt.title = generated ? new Date(generated).toISOString() : "";
    updateDataAge();
    document.title = `certwarden · ${view.data.summary.total} 张证书`;
    ui.footerState.textContent = `status.json 已加载 · 自动刷新 ${Math.round(REFRESH_MS / 1000)}s`;
  }

  function updateDataAge() {
    if (!view.data) return;
    const generated = view.data.generatedAt;
    if (!generated) {
      ui.dataAge.textContent = `${view.data.summary.total} 张证书 · 无生成时间`;
      ui.dataAge.classList.remove("is-stale");
      return;
    }
    const age = Date.now() - generated;
    let text;
    if (age < 0) text = "生成时间在未来";
    else if (age < 60 * 1000) text = "数据刚刚生成";
    else if (age < 60 * 60 * 1000) text = `数据 ${Math.round(age / 60000)} 分钟前生成`;
    else if (age < 24 * 60 * 60 * 1000) text = `数据 ${Math.round(age / 3600000)} 小时前生成`;
    else text = `数据 ${Math.round(age / 86400000)} 天前生成`;
    ui.dataAge.textContent = text;
    ui.dataAge.classList.toggle("is-stale", age > STALE_MS);
  }

  function renderAll() {
    renderSummary(view.data);
    renderCertificates();
    renderAgents();
    renderGenerated();
  }

  /* ---------- data loading ---------- */

  async function fetchStatus() {
    const controller = new AbortController();
    const timer = window.setTimeout(() => controller.abort(), FETCH_TIMEOUT_MS);
    try {
      const response = await fetch(`${STATUS_URL}?ts=${Date.now()}`, {
        cache: "no-store",
        signal: controller.signal,
        headers: { Accept: "application/json" },
      });
      if (!response.ok) throw new Error(`HTTP ${response.status} ${response.statusText}`);
      const raw = await response.json();
      return normalize(raw);
    } catch (error) {
      if (error && error.name === "AbortError") throw new Error("请求超时");
      throw error;
    } finally {
      window.clearTimeout(timer);
    }
  }

  async function loadStatus(manual = false) {
    if (view.loading) return;
    view.loading = true;
    ui.refreshBtn.classList.add("is-busy");
    ui.refreshBtn.disabled = true;
    if (manual) ui.footerState.textContent = "正在刷新 status.json…";

    try {
      const data = await fetchStatus();
      view.data = data;
      view.lastFetch = Date.now();
      hideBanner();
      renderAll();
    } catch (error) {
      const message = error instanceof Error ? error.message : String(error);
      if (view.data) {
        showBanner(
          "warn",
          "刷新失败，继续显示上次成功加载的数据",
          `${message}。请检查 status.json 是否可访问。`,
        );
        updateDataAge();
        ui.footerState.textContent = "刷新失败 · 显示缓存数据";
      } else {
        const isFile = window.location.protocol === "file:";
        showBanner(
          "error",
          "无法读取 status.json",
          isFile
            ? "浏览器禁止 file:// 页面读取本地 JSON。请在 dashboard/ 目录启动静态服务器后访问："
            : `${message}。请确认 status.json 与 index.html 在同一目录，或由 warden-server dashboard publish 生成。`,
          isFile ? "python3 -m http.server 8080" : null,
        );
        renderAll();
        ui.footerState.textContent = "未加载数据";
      }
    } finally {
      view.loading = false;
      ui.refreshBtn.classList.remove("is-busy");
      ui.refreshBtn.disabled = false;
    }
  }

  /* ---------- banner ---------- */

  function showBanner(kind, title, detail, code) {
    ui.banner.replaceChildren();
    ui.banner.hidden = false;
    ui.banner.className = `banner${kind === "error" ? " is-error" : ""}`;

    const box = el("div");
    box.append(el("strong", null, title));
    if (detail) box.append(el("span", null, detail));
    if (code) box.append(el("code", null, code));
    ui.banner.append(box);
  }

  function hideBanner() {
    ui.banner.hidden = true;
    ui.banner.replaceChildren();
  }

  /* ---------- theme ---------- */

  function readStoredTheme() {
    try {
      return window.localStorage.getItem(THEME_KEY);
    } catch {
      return null;
    }
  }

  function storeTheme(theme) {
    try {
      window.localStorage.setItem(THEME_KEY, theme);
    } catch {
      /* localStorage can be unavailable in private/sandboxed contexts. */
    }
  }

  function applyTheme(theme) {
    document.documentElement.dataset.theme = theme;
    ui.themeBtn.setAttribute("aria-label", theme === "dark" ? "切换到浅色主题" : "切换到深色主题");
  }

  function initTheme() {
    const stored = readStoredTheme();
    const prefersLight =
      window.matchMedia && window.matchMedia("(prefers-color-scheme: light)").matches;
    applyTheme(stored === "light" || stored === "dark" ? stored : prefersLight ? "light" : "dark");
  }

  /* ---------- events ---------- */

  function init() {
    cacheUI();
    initTheme();

    ui.refreshBtn.addEventListener("click", () => loadStatus(true));
    ui.themeBtn.addEventListener("click", () => {
      const next = document.documentElement.dataset.theme === "dark" ? "light" : "dark";
      applyTheme(next);
      storeTheme(next);
    });

    ui.search.addEventListener("input", () => {
      view.query = ui.search.value;
      renderCertificates();
    });

    ui.sort.addEventListener("change", () => {
      view.sort = ui.sort.value;
      renderCertificates();
    });

    for (const button of ui.filters) {
      button.addEventListener("click", () => {
        view.filter = button.dataset.filter || "all";
        updateFilterUI();
        renderCertificates();
      });
    }

    document.addEventListener("keydown", (event) => {
      const target = event.target;
      const typing =
        target instanceof HTMLElement &&
        (target.tagName === "INPUT" || target.tagName === "SELECT" || target.tagName === "TEXTAREA" || target.isContentEditable);
      if (event.key === "/" && !typing) {
        event.preventDefault();
        // Focus after the default key action so the "/" is never inserted
        // into the newly focused search box.
        window.requestAnimationFrame(() => ui.search.focus());
      } else if ((event.key === "r" || event.key === "R") && !typing && !event.metaKey && !event.ctrlKey) {
        loadStatus(true);
      } else if (event.key === "Escape") {
        if (typing && ui.search.value) {
          ui.search.value = "";
          view.query = "";
          renderCertificates();
        } else if (view.expanded.size > 0) {
          view.expanded.clear();
          renderCertificates();
        }
      }
    });

    document.addEventListener("visibilitychange", () => {
      if (!document.hidden && Date.now() - view.lastFetch > REFRESH_MS) loadStatus(false);
    });

    window.setInterval(() => {
      if (!document.hidden) loadStatus(false);
    }, REFRESH_MS);

    window.setInterval(updateDataAge, 1000);

    loadStatus(true);
  }

  init();
})();
