/* loadline charts: small SVG drawings built as strings. */
(function () {
  "use strict";

  const esc = (s) => String(s == null ? "" : s).replace(/[&<>"']/g, (c) => ({ "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;", "'": "&#39;" }[c]));
  const r1 = (v) => Math.round(v * 10) / 10;

  /* ---------- formatting ---------- */
  function ms(v) {
    if (v == null || isNaN(v)) return "-";
    if (v === 0) return "0";
    if (v < 1) return Math.round(v * 1000) + "µs";
    if (v < 10) return v.toFixed(2) + "ms";
    if (v < 1000) return v.toFixed(1) + "ms";
    return (v / 1000).toFixed(2) + "s";
  }
  function num(n) {
    if (n == null) return "-";
    const s = String(Math.round(n));
    return s.length <= 4 ? s : s.replace(/\B(?=(\d{3})+(?!\d))/g, " ");
  }
  function rate(v) { return v >= 100 ? num(v) : (Math.round(v * 10) / 10).toString(); }
  function pct(f) {
    if (!f) return "0%";
    if (f < 0.0001) return "<0.01%";
    if (f < 0.1) return (f * 100).toFixed(2) + "%";
    return (f * 100).toFixed(1) + "%";
  }
  function clock(sec) {
    sec = Math.max(0, Math.round(sec));
    const m = Math.floor(sec / 60), s = sec % 60;
    return m + ":" + String(s).padStart(2, "0");
  }
  function span(sec) {
    sec = Math.round(sec);
    if (sec < 60) return sec + "s";
    const m = Math.floor(sec / 60), s = sec % 60;
    return s ? m + "m " + s + "s" : m + "m";
  }

  /* nice rounds a value up to a round multiple of a power of ten. */
  function nice(v, steps) {
    if (!(v > 0)) return 1;
    const p = Math.pow(10, Math.floor(Math.log10(v)));
    for (const m of steps || [1, 1.2, 1.5, 2, 2.5, 3, 4, 5, 6, 8, 10]) if (v <= m * p + 1e-9) return m * p;
    return 10 * p;
  }
  function ticks(max, n) {
    const step = nice(max / n, [1, 2, 2.5, 5, 10]);
    const out = [];
    for (let v = 0; v <= max + 1e-9; v += step) out.push(v);
    return out;
  }
  function timeStep(len) {
    for (const s of [5, 10, 15, 30, 60, 120, 300, 600, 900, 1800, 3600]) if (len / s <= 8) return s;
    return 7200;
  }
  function path(points) {
    let d = "";
    let pen = false;
    for (const p of points) {
      if (p == null) { pen = false; continue; }
      d += (pen ? "L" : "M") + r1(p[0]) + " " + r1(p[1]);
      pen = true;
    }
    return d;
  }

  /* ---------- the load line ----------
     Latency above (p50, p95, p99 per second), what was done below (answers
     per second, failures in red, the plan's level dashed), one time axis. */
  function loadLine(seconds, o) {
    o = o || {};
    const W = o.width || 1032, L = 52, R = 52;
    const topH = o.compact ? 150 : 190, botH = o.compact ? 70 : 90, gap = 26, axisH = 20;
    const H = topH + gap + botH + axisH;
    const length = Math.max(o.length || 0, seconds.length, 1);
    const x = (t) => L + (t / length) * (W - L - R);
    // The scale follows seconds with enough answers inside the plan; the
    // few stragglers answered after it ends would only flatten the rest.
    let lats = seconds.filter((s) => s.done >= 5 && s.t < length);
    if (!lats.length) lats = seconds.filter((s) => s.done > 0);
    // A lone slow second should not flatten the rest: past twenty seconds
    // the scale is set by the 95th percentile of the seconds' values, and
    // anything above it is cut off at the top.
    const vals = lats.map((s) => (o.p99 === false ? s.p95 : s.p99)).sort((a, b) => a - b);
    let latMax = vals.length ? vals[vals.length - 1] : 0;
    if (vals.length > 20) latMax = Math.min(latMax, vals[Math.floor(vals.length * 0.95)] * 1.5);
    if (o.limit) latMax = Math.max(latMax, o.limit * 1.1);
    latMax = nice(latMax * 1.05 || 1);
    const yl = (v) => topH - (Math.min(v, latMax) / latMax) * (topH - 8);

    const closed = o.model === "closed";
    let doneMax = 0;
    for (const s of seconds) doneMax = Math.max(doneMax, s.done + s.dropped);
    let levelMax = 0;
    for (const p of o.profile || []) levelMax = Math.max(levelMax, p[1]);
    if (!closed) doneMax = Math.max(doneMax, levelMax);
    doneMax = nice(doneMax * 1.05 || 1);
    const b0 = topH + gap;
    const yd = (v) => b0 + botH - (v / doneMax) * (botH - 4);
    const yu = (v) => b0 + botH - (v / nice(levelMax * 1.05 || 1)) * (botH - 4);

    let g = "";
    // Grid and axes.
    for (const v of ticks(latMax, 4)) {
      g += `<line class="grid" x1="${L}" x2="${W - R}" y1="${r1(yl(v))}" y2="${r1(yl(v))}"/>`;
      g += `<text x="${L - 8}" y="${r1(yl(v) + 4)}" text-anchor="end">${esc(ms(v))}</text>`;
    }
    for (const v of ticks(doneMax, 2)) {
      g += `<line class="grid" x1="${L}" x2="${W - R}" y1="${r1(yd(v))}" y2="${r1(yd(v))}"/>`;
      g += `<text x="${L - 8}" y="${r1(yd(v) + 4)}" text-anchor="end">${esc(num(v))}</text>`;
    }
    if (closed && levelMax > 0) {
      for (const v of ticks(nice(levelMax * 1.05), 2)) {
        if (v === 0) continue;
        g += `<text x="${W - R + 8}" y="${r1(yu(v) + 4)}">${esc(num(v))}</text>`;
      }
      g += `<text x="${W - R + 8}" y="${b0 - 6}">users</text>`;
    }
    g += `<text x="${L - 8}" y="${b0 - 6}" text-anchor="end">/s</text>`;
    const step = timeStep(length);
    for (let t = 0; t <= length + 0.01; t += step) {
      g += `<line class="grid" x1="${r1(x(t))}" x2="${r1(x(t))}" y1="8" y2="${topH}"/>`;
      g += `<text x="${r1(x(t))}" y="${H - 4}" text-anchor="middle">${clock(t)}</text>`;
    }
    g += `<line class="axis" x1="${L}" x2="${W - R}" y1="${topH}" y2="${topH}"/>`;
    g += `<line class="axis" x1="${L}" x2="${W - R}" y1="${b0 + botH}" y2="${b0 + botH}"/>`;

    // What was done: one bar per second, failures on top in red.
    const bw = Math.max(1, (W - L - R) / length - (length < 120 ? 1 : 0));
    let done = "", fail = "", drops = "";
    for (const s of seconds) {
      const x0 = r1(x(s.t));
      const ok = s.done - s.failed;
      if (ok > 0) done += `<rect class="done" x="${x0}" y="${r1(yd(ok))}" width="${r1(bw)}" height="${r1(b0 + botH - yd(ok))}"/>`;
      if (s.failed > 0) fail += `<rect class="fail" x="${x0}" y="${r1(yd(s.done))}" width="${r1(bw)}" height="${r1(yd(ok) - yd(s.done))}"/>`;
      if (s.dropped > 0) drops += `<rect class="drop" x="${x0}" y="${r1(yd(s.done + s.dropped))}" width="${r1(bw)}" height="${r1(yd(s.done) - yd(s.done + s.dropped))}"/>`;
    }
    g += done + fail + drops;
    if (o.profile && o.profile.length) {
      const pts = o.profile.map((p) => [x(p[0]), closed ? yu(p[1]) : yd(p[1])]);
      g += `<path class="profile" d="${path(pts)}"/>`;
    }

    // Latency lines; a gap where a second had no answers.
    const line = (key) => path(seconds.map((s) => (s.done > 0 ? [x(s.t + 0.5), yl(s[key])] : null)));
    if (o.limit) {
      g += `<line class="limit" x1="${L}" x2="${W - R}" y1="${r1(yl(o.limit))}" y2="${r1(yl(o.limit))}"/>`;
      g += `<text class="limit-label" x="${W - R + 6}" y="${r1(yl(o.limit) + 4)}">${esc(o.limitLabel || ms(o.limit))}</text>`;
    }
    g += `<path class="p50" d="${line("p50")}"/>`;
    if (o.p99 !== false) g += `<path class="p99" d="${line("p99")}"/>`;
    g += `<path class="p95" d="${line("p95")}"/>`;
    if (o.now != null) g += `<line class="now" x1="${r1(x(o.now))}" x2="${r1(x(o.now))}" y1="8" y2="${b0 + botH}"/>`;

    // A transparent column per second carries its numbers as a tooltip.
    if (seconds.length <= 1200) {
      for (const s of seconds) {
        const tip = `${clock(s.t)}  ${num(s.done)} answered${s.failed ? ", " + num(s.failed) + " failed" : ""}${s.dropped ? ", " + num(s.dropped) + " dropped" : ""}\np50 ${ms(s.p50)}  p95 ${ms(s.p95)}  p99 ${ms(s.p99)}`;
        g += `<rect x="${r1(x(s.t))}" y="0" width="${r1(Math.max(bw, 2))}" height="${b0 + botH}" fill="transparent"><title>${esc(tip)}</title></rect>`;
      }
    }
    return `<svg class="chart" viewBox="0 0 ${W} ${H}" role="img" aria-label="${esc(o.label || "Latency and throughput over time")}">${g}</svg>`;
  }

  /* ---------- percentile spectrum ----------
     How long the slowest fraction of requests took, on a scale of nines. */
  const NINES = [[0, "0%"], [0.5, "50%"], [0.9, "90%"], [0.99, "99%"], [0.999, "99.9%"], [0.9999, "99.99%"]];
  const nineX = (q) => -Math.log10(1 - Math.min(q, 0.9999));
  function spectrum(series, o) {
    o = o || {};
    const W = o.width || 500, H = o.height || 220, L = 52, R = 16, T = 10, B = 24;
    let max = 0;
    for (const s of series) for (const p of s.points) if (p.q <= 0.9999) max = Math.max(max, p.ms);
    max = nice(max * 1.05 || 1);
    const x = (q) => L + (nineX(q) / 4) * (W - L - R);
    const y = (v) => T + (H - T - B) - (Math.min(v, max) / max) * (H - T - B);
    let g = "";
    for (const v of ticks(max, 4)) {
      g += `<line class="grid" x1="${L}" x2="${W - R}" y1="${r1(y(v))}" y2="${r1(y(v))}"/>`;
      g += `<text x="${L - 8}" y="${r1(y(v) + 4)}" text-anchor="end">${esc(ms(v))}</text>`;
    }
    for (const [q, label] of NINES) {
      g += `<line class="grid" x1="${r1(x(q))}" x2="${r1(x(q))}" y1="${T}" y2="${H - B}"/>`;
      g += `<text x="${r1(x(q))}" y="${H - 6}" text-anchor="middle">${label}</text>`;
    }
    g += `<line class="axis" x1="${L}" x2="${W - R}" y1="${H - B}" y2="${H - B}"/>`;
    for (const s of series) {
      const pts = s.points.filter((p) => p.q <= 0.9999).map((p) => [x(p.q), y(p.ms)]);
      g += `<path class="${s.cls}" d="${path(pts)}"/>`;
      for (const p of s.points) {
        if (p.q > 0.9999 || ![0.5, 0.9, 0.99, 0.999].includes(p.q)) continue;
        g += `<circle class="mark" cx="${r1(x(p.q))}" cy="${r1(y(p.ms))}" r="${s.cls === "before" ? 0 : 2.5}"><title>${esc(NINES.find((n) => n[0] === p.q)[1] + " within " + ms(p.ms))}</title></circle>`;
      }
    }
    return `<svg class="chart" viewBox="0 0 ${W} ${H}" role="img" aria-label="Latency by percentile">${g}</svg>`;
  }

  /* ---------- distribution ---------- */
  function histogram(buckets, o) {
    o = o || {};
    const W = o.width || 500, H = o.height || 220, L = 10, R = 10, T = 10, B = 24;
    if (!buckets.length) return "";
    let max = 0;
    for (const b of buckets) max = Math.max(max, b.count);
    const bw = (W - L - R) / buckets.length;
    let g = `<line class="axis" x1="${L}" x2="${W - R}" y1="${H - B}" y2="${H - B}"/>`;
    buckets.forEach((b, i) => {
      const h = max ? (b.count / max) * (H - T - B) : 0;
      if (h > 0) g += `<rect class="bar" x="${r1(L + i * bw + 0.5)}" y="${r1(H - B - h)}" width="${r1(Math.max(bw - 1, 1))}" height="${r1(h)}"><title>${esc(ms(b.from) + " to " + ms(b.to) + ": " + num(b.count))}</title></rect>`;
    });
    const label = [0, Math.floor(buckets.length / 3), Math.floor((2 * buckets.length) / 3), buckets.length - 1];
    for (const i of label) {
      const anchor = i === 0 ? "start" : i === buckets.length - 1 ? "end" : "middle";
      const v = i === buckets.length - 1 ? buckets[i].to : buckets[i].from;
      const xx = i === buckets.length - 1 ? W - R : L + i * bw;
      g += `<text x="${r1(xx)}" y="${H - 6}" text-anchor="${anchor}">${esc(ms(v))}</text>`;
    }
    return `<svg class="chart" viewBox="0 0 ${W} ${H}" role="img" aria-label="How many requests took how long, on a log scale">${g}</svg>`;
  }

  /* ---------- small ones ---------- */
  function spark(values, o) {
    o = o || {};
    const W = o.width || 120, H = o.height || 22;
    if (!values || values.length < 2) return `<svg class="spark" viewBox="0 0 ${W} ${H}"></svg>`;
    let max = 0;
    for (const v of values) max = Math.max(max, v);
    max = max || 1;
    const pts = values.map((v, i) => [(i / (values.length - 1)) * (W - 2) + 1, H - 2 - (v / max) * (H - 4)]);
    return `<svg class="spark" viewBox="0 0 ${W} ${H}" aria-hidden="true"><path d="${path(pts)}"/></svg>`;
  }

  /* profile draws a plan's level over time as a filled outline. */
  function profile(points, length, o) {
    o = o || {};
    const W = o.width || 300, H = o.height || 56;
    let max = 0;
    for (const p of points) max = Math.max(max, p[1]);
    max = max || 1;
    const x = (t) => (t / (length || 1)) * (W - 2) + 1;
    const y = (v) => H - 14 - (v / max) * (H - 20);
    const pts = points.map((p) => [x(p[0]), y(p[1])]);
    const area = path([[x(0), H - 14], ...pts, [x(length), H - 14]]) + "Z";
    return `<svg class="chart mini" viewBox="0 0 ${W} ${H}" aria-label="Load over time"><path class="done" d="${area}"/><path class="outline" d="${path(pts)}"/>` +
      `<text x="1" y="${H - 2}">0:00</text><text x="${W - 1}" y="${H - 2}" text-anchor="end">${clock(length)}</text><text x="${W - 1}" y="10" text-anchor="end">${esc(o.peakLabel || num(max))}</text></svg>`;
  }

  window.Chart = { esc, ms, num, rate, pct, clock, span, nice, loadLine, spectrum, histogram, spark, profile };
})();
