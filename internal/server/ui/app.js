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
    run: { render: runPage, nav: "runs" },
    plans: { render: plansPage },
    compare: { render: comparePage },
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
    const time = d.toLocaleTimeString("en-GB", { hour: "2-digit", minute: "2-digit" });
    if (days === 0) return "today " + time;
    if (days === 1) return "yesterday " + time;
    if (days < 7) return d.toLocaleDateString("en-GB", { weekday: "long" }) + " " + time;
    return d.toLocaleDateString("en-GB", { day: "numeric", month: "short" }) + " " + time;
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

  /* ---------- one run ---------- */
  async function runPage(route) {
    const r = await api("/api/runs/" + encodeURIComponent(route.id));
    const [cls, word] = verdict(r);
    const errRate = r.requests ? r.failed / r.requests : 0;
    const plans = await api("/api/plans").catch(() => []);
    const p = plans.find((x) => x.name === r.plan);
    const profile = p ? p.profile : null;
    PAGES.run.after = () => {
      rowLinks(pageEl);
      const del = $("#run-delete");
      if (del) del.addEventListener("click", async () => {
        if (!confirm("Delete this run?")) return;
        try { await api("/api/runs/" + encodeURIComponent(r.id), { method: "DELETE" }); location.hash = "#/runs"; } catch (e) { alert(e.message); }
      });
    };
    const checks = r.checks.length ? `<ul class="checks">${r.checks.map((c) => `<li><span class="word ${c.pass ? "pass" : "fail"}">${c.pass ? "pass" : "fail"}</span><code>${esc(c.raw)}</code><span>${esc(c.display)}</span></li>`).join("")}</ul>` : `<p class="empty">The plan sets no thresholds.</p>`;
    const per = r.per_request.map((q) => `<tr><td>${esc(q.name)}</td><td class="hide-sm"><code>${esc(q.method)} ${esc(q.path)}</code></td><td class="n">${C.num(q.count)}</td><td class="n ${q.failed ? "bad" : ""}">${C.num(q.failed)}</td><td class="n">${C.ms(q.latency.p50)}</td><td class="n lat">${C.ms(q.latency.p95)}</td><td class="n">${C.ms(q.latency.p99)}</td></tr>`).join("");
    const statuses = r.status_list.map((s) => `<span class="${+s.label >= 400 ? "bad" : ""}"><b>${esc(s.label)}</b>${C.num(s.n)}</span>`).join("") || "none";
    const errors = r.error_list.map((s) => `<span class="bad"><b>${esc(s.label)}</b>${C.num(s.n)}</span>`).join("");
    let against = "";
    if (r.against) {
      const rows = r.against.deltas.filter((d) => d.metric !== "max").map((d) => deltaRow(d)).join("");
      against = `<h2>Against the run before</h2>
        <p class="sub"><span><a href="#/runs/${esc(r.previous)}">${esc(r.previous)}</a></span><span>${r.against.regressed ? '<span class="word fail">worse beyond 10%</span>' : "nothing worse beyond 10%"}</span><span><a href="#/compare?a=${esc(r.previous)}&b=${esc(r.id)}">compare in full</a></span></p>
        <table><thead><tr><th>Metric</th><th class="n">Before</th><th class="n">This run</th><th class="n">Change</th><th></th></tr></thead><tbody>${rows}</tbody></table>`;
    }
    const ro = state.meta && state.meta.read_only;
    return `<div class="head"><div><h1>${esc(r.plan)}<span class="verdict ${cls}">${word.toUpperCase()}</span></h1>
        <p class="sub"><span>${esc(when(r.started))}</span><span>${esc(r.model)} model</span><span>${C.span(r.elapsed)}${r.stopped ? " of " + C.span(r.length) : ""}</span><span>${esc(r.base)}</span>${r.simulated ? "<span>simulated</span>" : ""}</p></div>
        <div class="actions">${r.previous ? `<a class="button" href="#/compare?a=${esc(r.previous)}&b=${esc(r.id)}">Compare with previous</a>` : ""}${ro ? "" : `<button type="button" id="run-delete">Delete</button>`}</div></div>
      <div class="figures">
        ${figure(C.num(r.requests), C.rate(r.rps) + " per second")}
        ${figure(C.ms(r.latency.p50), "p50")}
        ${figure(C.ms(r.latency.p95), "p95", "lat")}
        ${figure(C.ms(r.latency.p99), "p99", "lat")}
        ${figure(C.pct(errRate), C.num(r.failed) + " failed, " + C.num(r.dropped) + " dropped", errRate > 0.01 ? "bad" : "")}
      </div>
      ${C.loadLine(r.seconds, Object.assign({ length: Math.max(r.length, r.elapsed), profile, model: r.model }, limitFor(r.checks)))}
      <div class="legend"><span><i class="l-p95"></i>p95</span><span><i class="l-p99"></i>p99</span><span><i class="l-p50"></i>p50</span><span><i class="l-done"></i>answered per second</span><span><i class="l-fail"></i>failed</span>${profile ? '<span><i class="l-profile"></i>planned</span>' : ""}</div>
      <div class="two">
        <section><h2>By percentile</h2>${C.spectrum([{ cls: "after", points: r.spectrum }])}</section>
        <section><h2>Distribution</h2>${C.histogram(r.buckets)}</section>
      </div>
      <div class="two">
        <section><h2>Thresholds</h2>${checks}</section>
        <section><h2>Answers</h2>
          <div class="counts">${statuses}</div>
          ${errors ? `<h2>No answer</h2><div class="counts">${errors}</div>` : ""}
          <h2>Timing</h2>
          <dl class="kv">
            <dt>Service time</dt><dd>p50 ${C.ms(r.service.p50)} · p99 ${C.ms(r.service.p99)}</dd>
            <dt>First byte</dt><dd>p50 ${C.ms(r.ttfb.p50)} · p99 ${C.ms(r.ttfb.p99)}</dd>
            <dt>Connections</dt><dd>${C.num(r.connections.new)} opened, ${C.num(r.connections.reused)} reused</dd>
          </dl>
        </section>
      </div>
      <h2>Requests</h2>
      <table><thead><tr><th>Request</th><th class="hide-sm"></th><th class="n">Count</th><th class="n">Failed</th><th class="n">p50</th><th class="n">p95</th><th class="n">p99</th></tr></thead><tbody>${per}</tbody></table>
      ${against}`;
  }
  function deltaValue(d, v) {
    if (d.unit === "ms") return C.ms(v);
    if (d.unit === "%") return C.pct(v);
    return C.rate(v);
  }
  function deltaRow(d) {
    const change = d.before === 0 && d.after === 0 ? "=" : d.before === 0 ? "new" : (d.change > 0 ? "+" : "") + (d.change * 100).toFixed(1) + "%";
    const tag = d.worse ? '<span class="tag worse">worse</span>' : d.better ? '<span class="tag better">better</span>' : "";
    return `<tr><td>${esc(d.metric)}</td><td class="n">${deltaValue(d, d.before)}</td><td class="n">${deltaValue(d, d.after)}</td><td class="n">${change}</td><td>${tag}</td></tr>`;
  }

  /* ---------- plans ---------- */
  async function plansPage() {
    const plans = await api("/api/plans");
    const ro = state.meta && state.meta.read_only;
    const running = state.live && state.live.running;
    PAGES.plans.after = () => {
      pageEl.querySelectorAll("[data-start]").forEach((btn) => btn.addEventListener("click", () => startPlan(btn)));
      pageEl.querySelectorAll("[data-w]").forEach((el) => { el.style.width = (parseFloat(el.dataset.w) * 100).toFixed(1) + "%"; });
    };
    const items = plans.map((p) => {
      const total = p.requests.reduce((n, q) => n + q.weight, 0);
      const mix = p.requests.map((q) => {
        const share = q.weight / total;
        return `<li><span>${Math.round(share * 100)}%</span><span class="w"><i data-w="${share}"></i></span><code title="${esc(q.method + " " + q.path)}">${esc(q.method)} ${esc(q.path)}</code></li>`;
      }).join("");
      let last = "never run";
      if (p.last) {
        const [cls, word] = verdict(p.last);
        last = `last run <a href="#/runs/${esc(p.last.id)}">${esc(when(p.last.started))}</a>, <span class="word ${cls}">${word.toLowerCase()}</span>`;
      }
      const facts = [`${p.model} model`, C.span(p.length), `up to ${C.num(p.peak)} ${levelWord(p.model)}`, `timeout ${p.timeout}`];
      if (p.think) facts.push(`think ${p.think}`);
      if (p.model === "open") facts.push(`${C.num(p.max_in_flight)} in flight at most`);
      return `<article class="plan-row">
        <div>
          <h3>${esc(p.name)}</h3>
          ${p.description ? `<p class="desc">${esc(p.description)}</p>` : ""}
          <p class="sub">${facts.map((f) => `<span>${esc(f)}</span>`).join("")}</p>
          <h2>Mix</h2><ul class="mix">${mix}</ul>
          ${p.thresholds.length ? `<h2>Pass if</h2><p class="sub">${p.thresholds.map((t) => `<span><code>${esc(t)}</code></span>`).join("")}</p>` : ""}
        </div>
        <div class="side">
          ${C.profile(p.profile, p.length, { peakLabel: C.num(p.peak) + " " + levelWord(p.model) })}
          <p><code>${esc(p.base)}</code></p>
          ${p.allowed ? "" : `<p class="refused">${esc(p.refusal)}</p>`}
          <p>${last}</p>
          <div class="actions"><button type="button" class="go" data-start="${esc(p.name)}" ${p.allowed && !ro && !running ? "" : "disabled"}>Start</button>
            <a class="button" href="#/runs?plan=${encodeURIComponent(p.name)}">Runs</a></div>
        </div>
      </article>`;
    }).join("");
    return `<div class="head"><div><h1>Plans</h1><p class="sub">${plans.length} in <code>${esc(state.meta ? state.meta.plans : "")}</code>${running ? " · a run is going, so starting is off" : ""}</p></div></div>
      ${plans.length ? items : `<p class="empty">No plans yet. A plan is a JSON file; <code>loadline check plan.json</code> tells you what it would do.</p>`}`;
  }

  /* ---------- compare ---------- */
  async function comparePage(route) {
    const runs = await api("/api/runs");
    let a = route.q.get("a"), b = route.q.get("b");
    if (!b && runs.length) b = runs[0].id;
    if (!a && b) {
      const rb = runs.find((r) => r.id === b);
      const prev = rb && runs.find((r) => r.plan === rb.plan && r.id !== rb.id && r.started < rb.started);
      a = prev ? prev.id : (runs[1] || {}).id;
    }
    const opt = (sel) => runs.map((r) => `<option value="${esc(r.id)}" ${r.id === sel ? "selected" : ""}>${esc(r.plan)} · ${esc(when(r.started))}</option>`).join("");
    PAGES.compare.after = () => {
      const go = () => { location.hash = `#/compare?a=${encodeURIComponent($("#cmp-a").value)}&b=${encodeURIComponent($("#cmp-b").value)}`; };
      $("#cmp-a").addEventListener("change", go);
      $("#cmp-b").addEventListener("change", go);
    };
    const pickers = `<div class="pickers"><label>Before <select id="cmp-a">${opt(a)}</select></label><label>After <select id="cmp-b">${opt(b)}</select></label></div>`;
    if (!a || !b) return `<h1>Compare</h1>${pickers}<p class="empty">Two runs are needed.</p>`;
    const c = await api(`/api/compare?a=${encodeURIComponent(a)}&b=${encodeURIComponent(b)}`);
    const same = c.a.plan === c.b.plan;
    return `<div class="head"><div><h1>Compare</h1>
        <p class="sub"><span>${c.regressed ? '<span class="word fail">worse beyond ' + Math.round(c.tolerance * 100) + "%</span>" : "nothing worse beyond " + Math.round(c.tolerance * 100) + "%"}</span>${same ? "" : "<span>different plans</span>"}</p></div></div>
      ${pickers}
      <div class="two">
        <section><h2>By percentile</h2>${C.spectrum([{ cls: "before", points: c.spectrum_a }, { cls: "after", points: c.spectrum_b }])}
          <div class="legend"><span><i class="l-before"></i><a href="#/runs/${esc(c.a.id)}">before</a></span><span><i class="l-after"></i><a href="#/runs/${esc(c.b.id)}">after</a></span></div></section>
        <section><h2>Numbers</h2><table><thead><tr><th>Metric</th><th class="n">Before</th><th class="n">After</th><th class="n">Change</th><th></th></tr></thead>
          <tbody>${c.deltas.map(deltaRow).join("")}</tbody></table></section>
      </div>
      <h2>p95 over each run</h2>
      <div class="two">
        <section class="trace"><p class="sub"><span>before</span><span>${esc(c.a.plan)}</span><span>${esc(when(c.a.started))}</span></p>${C.spark(c.a.trace, { width: 500, height: 80 })}</section>
        <section class="trace"><p class="sub"><span>after</span><span>${esc(c.b.plan)}</span><span>${esc(when(c.b.started))}</span></p>${C.spark(c.b.trace, { width: 500, height: 80 })}</section>
      </div>`;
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
