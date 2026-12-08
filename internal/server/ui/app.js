/* loadline panel: routing, data and the pages. */
(function () {
  "use strict";

  const C = window.Chart;
  const esc = C.esc;
  const $ = (s, r) => (r || document).querySelector(s);
  const pageEl = $("#page");

  const PAGES = {
    live: { render: livePage },
    runs: { render: runsPage },
  };

  const state = { meta: null, live: null, route: null, seq: 0 };

  /* ---------- token and API ---------- */
  const params = new URLSearchParams(location.search);
  let token = "";
  try {
    if (params.get("token")) sessionStorage.setItem("loadline-token", params.get("token"));
    token = sessionStorage.getItem("loadline-token") || "";
  } catch (e) {
    token = params.get("token") || "";
  }
  const auth = () => (token ? { Authorization: "Bearer " + token } : {});

  async function api(path, opts) {
    opts = opts || {};
    const headers = Object.assign({}, auth(), opts.headers || {});
    if (opts.method && opts.method !== "GET") headers["X-Loadline-Action"] = "1";
    if (opts.body) headers["Content-Type"] = "application/json";
    const res = await fetch(path, { method: opts.method || "GET", headers, body: opts.body });
    if (!res.ok) {
      let msg = res.status + " " + res.statusText;
      try { msg = (await res.json()).error || msg; } catch (e) { /* not JSON */ }
      throw new Error(msg);
    }
    return res.status === 204 ? null : res.json();
  }

  /* ---------- helpers ---------- */
  function when(iso) {
    const d = new Date(iso);
    const days = Math.floor((startOfDay(new Date()) - startOfDay(d)) / 864e5);
    const time = d.toLocaleTimeString([], { hour: "2-digit", minute: "2-digit" });
    if (days === 0) return "today " + time;
    if (days === 1) return "yesterday " + time;
    if (days < 7) return d.toLocaleDateString([], { weekday: "long" }) + " " + time;
    return d.toLocaleDateString([], { day: "numeric", month: "short" }) + " " + time;
  }
  function startOfDay(d) { return new Date(d.getFullYear(), d.getMonth(), d.getDate()).getTime(); }
  function verdict(r) {
    if (r.stopped) return ["stopped", "Stopped"];
    return r.pass ? ["pass", "Pass"] : ["fail", "Fail"];
  }
  function levelWord(model) { return model === "closed" ? "users" : "/s"; }
  function rowLinks(root) {
    root.querySelectorAll("tr[data-href]").forEach((tr) => {
      tr.tabIndex = 0;
      tr.addEventListener("click", () => { location.hash = tr.dataset.href; });
      tr.addEventListener("keydown", (e) => { if (e.key === "Enter") location.hash = tr.dataset.href; });
    });
  }
  function figure(value, label, cls) {
    return `<div class="fig ${cls || ""}"><b>${value}</b><small>${esc(label)}</small></div>`;
  }
  function limitFor(checks) {
    // The p95 threshold, if there is one, is drawn on the latency chart.
    for (const c of checks || []) {
      if (c.metric === "p95") return { limit: c.value, limitLabel: "p95 limit" };
    }
    return {};
  }
  function busy(btn, on) {
    btn.disabled = on;
  }

  /* ---------- status ---------- */
  function setStatus(kind, text) {
    const el = $("#status");
    el.className = "status " + kind;
    $("#status-text").textContent = text;
  }
  function showStatus() {
    if (state.live && state.live.running) setStatus("running", "running " + state.live.plan.name);
    else setStatus("ok", "idle");
  }

  /* ---------- live updates ---------- */
  let es = null;
  function listen() {
    if (es) es.close();
    es = new EventSource("/api/stream" + (token ? "?token=" + encodeURIComponent(token) : ""));
    es.addEventListener("hello", () => refreshLive());
    es.addEventListener("started", (e) => {
      state.live = JSON.parse(e.data);
      showStatus();
      if (state.route && state.route.page === "live") render();
    });
    es.addEventListener("tick", (e) => {
      const t = JSON.parse(e.data);
      if (!state.live || !state.live.running) return;
      const ticks = state.live.ticks;
      if (ticks.length && ticks[ticks.length - 1].second.t === t.second.t) ticks[ticks.length - 1] = t;
      else ticks.push(t);
      if (state.route && state.route.page === "live") drawLive();
    });
    es.addEventListener("finished", (e) => {
      const b = JSON.parse(e.data);
      state.live = { running: false, ticks: [], last: b.id };
      showStatus();
      if (state.route && (state.route.page === "live" || state.route.page === "runs")) render();
    });
    es.addEventListener("failed", (e) => {
      const f = JSON.parse(e.data);
      state.live = { running: false, ticks: [], error: f.error };
      showStatus();
      if (state.route && state.route.page === "live") render();
    });
    es.onerror = () => setStatus("down", "reconnecting");
    es.onopen = () => showStatus();
  }
  async function refreshLive() {
    try {
      state.live = await api("/api/live");
      showStatus();
    } catch (e) {
      setStatus("down", e.message);
    }
  }

  /* ---------- router ---------- */
  function parseRoute() {
    const h = location.hash.replace(/^#\/?/, "");
    const [pathPart, query] = h.split("?");
    const parts = pathPart.split("/").filter(Boolean).map(decodeURIComponent);
    const q = new URLSearchParams(query || "");
    if (parts[0] === "runs" && parts[1]) return { page: "run", id: parts[1], q };
    return { page: PAGES[parts[0]] ? parts[0] : "live", q };
  }
  async function render() {
    const route = parseRoute();
    state.route = route;
    const seq = ++state.seq;
    const nav = PAGES[route.page].nav || route.page;
    document.querySelectorAll(".nav a").forEach((a) => a.classList.toggle("on", a.dataset.page === nav));
    try {
      const html = await PAGES[route.page].render(route);
      if (seq !== state.seq) return;
      if (html != null) pageEl.innerHTML = html;
      const after = PAGES[route.page].after;
      if (after) after(route);
    } catch (e) {
      if (seq !== state.seq) return;
      pageEl.innerHTML = `<p class="error">${esc(e.message)}</p>`;
    }
  }
  window.addEventListener("hashchange", () => { render(); pageEl.focus({ preventScroll: true }); });

  /* ---------- live ---------- */
  async function livePage() {
    if (!state.live) await refreshLive();
    const l = state.live;
    if (l && l.running) {
      PAGES.live.after = bindLive;
      return `<div id="live-head"></div><div class="progress"><i id="live-progress"></i></div>
        <div class="figures" id="live-figures"></div>
        <div id="live-chart"></div>
        <div class="legend"><span><i class="l-p95"></i>p95</span><span><i class="l-p99"></i>p99</span><span><i class="l-p50"></i>p50</span>
          <span><i class="l-done"></i>answered per second</span><span><i class="l-fail"></i>failed</span><span><i class="l-profile"></i>planned</span></div>`;
    }
    PAGES.live.after = bindIdle;
    const plans = await api("/api/plans");
    let last = "";
    if (l && l.last) {
      try {
        const r = await api("/api/runs/" + encodeURIComponent(l.last));
        const [cls, word] = verdict(r);
        last = `<p class="lede">The last run, <a href="#/runs/${esc(r.id)}">${esc(r.plan)}</a>, finished <span class="word ${cls}">${word.toLowerCase()}</span>: ${C.num(r.requests)} requests, p95 ${C.ms(r.latency.p95)}, ${C.pct(r.failed / Math.max(r.requests, 1))} failed.</p>`;
      } catch (e) { /* it may have been deleted */ }
    }
    const err = l && l.error ? `<p class="error">The last run could not finish: ${esc(l.error)}</p>` : "";
    const ro = state.meta && state.meta.read_only;
    const rows = plans.map((p) => `
      <div class="idle-row">
        <div><b>${esc(p.name)}</b><p>${esc(p.model)} model · ${C.span(p.length)} · up to ${C.num(p.peak)} ${levelWord(p.model)}${p.allowed ? "" : ` · <span class="refused">not allowed</span>`}</p></div>
        ${C.profile(p.profile, p.length, { width: 180, height: 40, peakLabel: C.num(p.peak) + " " + levelWord(p.model) })}
        <div class="actions"><button type="button" class="go" data-start="${esc(p.name)}" ${p.allowed && !ro ? "" : "disabled"}>Start</button></div>
      </div>`).join("");
    return `<div class="head"><div><h1>Nothing running</h1><p class="sub">Start a plan and watch it here, second by second.</p></div></div>
      ${last}${err}
      <h2>Plans</h2>
      ${plans.length ? `<div class="idle-list">${rows}</div>` : `<p class="empty">No plans in <code>${esc(state.meta ? state.meta.plans : "")}</code>. Put plan files there; see <a href="#/plans">Plans</a>.</p>`}
      ${ro ? `<p class="note">The panel is read-only.</p>` : ""}`;
  }
  function bindIdle() {
    pageEl.querySelectorAll("[data-start]").forEach((btn) => btn.addEventListener("click", () => startPlan(btn)));
  }
  async function startPlan(btn) {
    busy(btn, true);
    try {
      state.live = await api("/api/runs", { method: "POST", body: JSON.stringify({ plan: btn.dataset.start }) });
      showStatus();
      if (location.hash !== "#/live") location.hash = "#/live";
      else render();
    } catch (e) {
      busy(btn, false);
      alert(e.message);
    }
  }
  function bindLive() {
    drawLive();
  }
  function drawLive() {
    const l = state.live;
    const head = $("#live-head");
    if (!head || !l || !l.plan) return;
    const p = l.plan;
    const ticks = l.ticks || [];
    const last = ticks[ticks.length - 1];
    const elapsed = last ? Math.min(last.elapsed, p.length) : 0;
    const ro = state.meta && state.meta.read_only;
    if (!head.dataset.ready) {
      head.innerHTML = `<div class="head"><div><h1>${esc(p.name)}</h1>
        <p class="sub"><span>${esc(p.model)} model</span><span>${esc(p.base)}</span><span id="live-clock"></span></p></div>
        <div class="actions"><button type="button" class="stop" id="live-stop" ${ro ? "disabled" : ""}>Stop</button></div></div>`;
      head.dataset.ready = "1";
      $("#live-stop").addEventListener("click", async (e) => {
        busy(e.target, true);
        try { await api("/api/live/stop", { method: "POST" }); } catch (err) { alert(err.message); busy(e.target, false); }
      });
    }
    $("#live-clock").textContent = C.clock(elapsed) + " of " + C.clock(p.length);
    $("#live-progress").style.width = (100 * elapsed / Math.max(p.length, 1)).toFixed(2) + "%";
    // The last full second, and the run so far.
    const s = last ? last.second : null;
    const tot = last ? last.totals : null;
    const failRate = tot && tot.done ? tot.failed / tot.done : 0;
    const level = s ? (p.model === "closed" ? `${C.num(last.users)}<em>users</em>` : `${C.rate(s.level)}<em>/s planned</em>`) : "-";
    $("#live-figures").innerHTML =
      figure(s ? C.num(s.done) + "<em>/s</em>" : "-", "answered, last second") +
      figure(s && s.done ? C.ms(s.p95) : "-", "p95, last second", "lat") +
      figure(tot && tot.done ? C.ms(tot.latency.p99) : "-", "p99 so far", "lat") +
      figure(tot ? C.pct(failRate) : "-", tot ? C.num(tot.failed) + " failed, " + C.num(tot.dropped) + " dropped" : "failed", failRate > 0.01 ? "bad" : "") +
      figure(level, last ? C.num(last.in_flight) + " waiting for an answer" : "level");
    const seconds = ticks.map((t) => t.second);
    $("#live-chart").innerHTML = C.loadLine(seconds, Object.assign({ length: p.length, profile: p.profile, model: p.model, now: elapsed }, limitFromPlan(p)));
  }
  function limitFromPlan(p) {
    for (const t of p.thresholds || []) {
      const m = /^p95\s*<=?\s*([\d.]+)(ms|s|us|µs)$/i.exec(t.trim());
      if (m) {
        const f = { ms: 1, s: 1000, us: 0.001, "µs": 0.001 }[m[2].toLowerCase()] || 1;
        return { limit: parseFloat(m[1]) * f, limitLabel: "p95 limit" };
      }
    }
    return {};
  }

  /* ---------- runs ---------- */
  async function runsPage(route) {
    const plan = route.q.get("plan") || "";
    const [runs, plans] = await Promise.all([api("/api/runs" + (plan ? "?plan=" + encodeURIComponent(plan) : "")), api("/api/plans")]);
    const names = [...new Set(plans.map((p) => p.name).concat(runs.map((r) => r.plan)))].sort();
    PAGES.runs.after = () => {
      $("#runs-plan").addEventListener("change", (e) => {
        location.hash = "#/runs" + (e.target.value ? "?plan=" + encodeURIComponent(e.target.value) : "");
      });
      rowLinks(pageEl);
    };
    const rows = runs.map((r) => {
      const [cls, word] = verdict(r);
      return `<tr data-href="#/runs/${esc(r.id)}">
        <td><span class="word ${cls}">${word}</span></td>
        <td>${esc(r.plan)}</td>
        <td>${esc(when(r.started))}</td>
        <td class="n hide-sm">${C.span(r.elapsed)}</td>
        <td class="n">${C.num(r.requests)}</td>
        <td class="n hide-sm">${C.rate(r.rps)}</td>
        <td class="n lat">${C.ms(r.p95)}</td>
        <td class="n hide-sm">${C.ms(r.p99)}</td>
        <td class="n ${r.errors > 0.01 ? "bad" : ""}">${C.pct(r.errors)}</td>
        <td class="hide-sm">${C.spark(r.trace)}</td>
      </tr>`;
    }).join("");
    return `<div class="head"><div><h1>Runs</h1><p class="sub">${C.num(runs.length)} ${plan ? "of " + esc(plan) : "kept"}, newest first.</p></div>
      <div class="actions"><select id="runs-plan" aria-label="Plan"><option value="">every plan</option>${names.map((n) => `<option ${n === plan ? "selected" : ""}>${esc(n)}</option>`).join("")}</select></div></div>
      ${runs.length ? `<h2>&nbsp;</h2><table>
        <thead><tr><th></th><th>Plan</th><th>Started</th><th class="n hide-sm">Took</th><th class="n">Requests</th><th class="n hide-sm">Per second</th><th class="n">p95</th><th class="n hide-sm">p99</th><th class="n">Failed</th><th class="hide-sm">p95 over the run</th></tr></thead>
        <tbody>${rows}</tbody></table>` : `<p class="empty">No runs yet.</p>`}`;
  }

  /* ---------- start ---------- */
  async function start() {
    try {
      state.meta = await api("/api/meta");
      $("#foot-version").textContent = state.meta.version;
      $("#foot-mode").textContent = state.meta.mode === "demo" ? "demo: a pretend shop and invented history" : "plans from " + state.meta.plans;
      $("#foot-target").textContent = state.meta.target ? "shop at " + state.meta.target : (state.meta.allowed.length ? "may load " + state.meta.allowed.join(", ") : "loads this machine only");
    } catch (e) {
      setStatus("down", e.message);
      pageEl.innerHTML = `<p class="error">${esc(e.message)}</p>`;
      return;
    }
    await refreshLive();
    listen();
    render();
  }
  start();
})();
