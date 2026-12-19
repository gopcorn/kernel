// kernel/ui/app.js: the admin dashboard.
//
// It talks only to this kernel's admin API with the token the person pastes.
// Server data is always set as text (textContent), never parsed as HTML.
// Rates come from the difference between two reads of /metrics, so the first
// numbers appear on the second refresh.
(function () {
  "use strict";

  var REFRESH_MS = 10000;
  var IDLE_MS = 15 * 60 * 1000; // the page forgets the token after this long without a click or a key
  var FIRST_FOLLOW_UP_MS = 4000;
  var MIN_WINDOW_MS = 3000; // the shortest window a rate is measured over
  var $ = function (id) { return document.getElementById(id); };
  var VIEWS = ["overview", "features", "operations", "operation", "run", "events", "storage", "system", "access", "audit"];

  var state = {
    token: "",
    me: null,              // {name, scopes}
    features: [],          // GET /admin/features
    catalog: [],           // GET /admin/catalog
    policy: null,          // GET /admin/policy
    ready: null,           // GET /readyz
    prom: null, promAt: 0, // the last parsed /metrics
    prev: null, prevAt: 0, // the one before, for rates
    history: [],           // {t, rate, err, p95} for each read, since this page opened
    metricsAllowed: true,
    updatedAt: 0,
    view: "overview",
    selected: "",
    featureFilter: "all", featureQuery: "",
    opFilter: "all", opQuery: "",
    runners: null, runnersErr: "", workflows: null, workflowsErr: "", wfFilter: "all", wfSignal: "", wfConfirm: "", logLevel: null,
    opOpen: "", calls: null, failures: null, alerts: [], range: "15m", ts: null, tsFeat: null, tsOk: null,
    paused: false, info: null, chartFeature: "", recent: [],
    security: null, events: null, storage: null, limits: null, processes: [],
    audit: null, auditFilter: "all", auditQuery: "", tokens: null, keys: null,
    lastActive: Date.now(),
    timer: 0, loading: false
  };
  try { state.token = sessionStorage.getItem("kernel-admin-token") || ""; } catch (e) { state.token = ""; }

  // ---------- small helpers ----------

  // el builds an element. Strings become text nodes; "text" sets textContent.
  function el(tag, props, children) {
    var n = document.createElement(tag);
    Object.keys(props || {}).forEach(function (k) {
      var v = props[k];
      if (v === undefined || v === null || v === false) return;
      if (k === "text") n.textContent = String(v);
      else if (k === "class") n.className = v;
      else if (k.slice(0, 2) === "on" && typeof v === "function") n.addEventListener(k.slice(2), v);
      else n.setAttribute(k, v === true ? "" : String(v));
    });
    (children || []).forEach(function (c) {
      if (c === null || c === undefined || c === false) return;
      n.appendChild(typeof c === "string" ? document.createTextNode(c) : c);
    });
    return n;
  }
  function clear(n) { while (n.firstChild) n.removeChild(n.firstChild); return n; }
  function fill(n, children) { clear(n); children.forEach(function (c) { if (c) n.appendChild(c); }); }
  function pill(text, kind) { return el("span", { class: "pill " + kind, text: text }); }
  function meter(pct, kind, wide) {
    var bar = el("span");
    bar.style.width = Math.max(0, Math.min(100, pct)) + "%"; // CSSOM, allowed by the page's CSP
    return el("div", { class: "meter" + (kind ? " " + kind : "") + (wide ? " meter-wide" : ""), "aria-hidden": "true" }, [bar]);
  }
  function fmtInt(n) { return Math.round(n).toLocaleString("en-US"); }
  function fmtRate(r) { return r === null ? "–" : r === 0 ? "0" : (r >= 100 ? fmtInt(r) : r >= 10 ? r.toFixed(0) : r.toFixed(1)); }
  function fmtPct(part, whole) { if (!whole) return "–"; var p = 100 * part / whole; return (p === 0 ? "0" : p < 0.1 ? "<0.1" : p.toFixed(1)) + "%"; }
  function fmtLatency(bound) {
    if (bound === null) return "–";
    if (bound === Infinity) return "> 10 s";
    return bound < 1 ? "≤ " + Math.round(bound * 1000) + " ms" : "≤ " + bound + " s";
  }
  function cap(s) { return s ? s.charAt(0).toUpperCase() + s.slice(1) : ""; }
  function plural(n, word) { return n + " " + word + (n === 1 ? "" : "s"); }

  var toastTimer = 0;
  function toast(msg, isError) {
    var t = $("toast");
    t.textContent = msg;
    t.className = "toast" + (isError ? " is-error" : "");
    t.hidden = false;
    clearTimeout(toastTimer);
    toastTimer = setTimeout(function () { t.hidden = true; }, isError ? 6000 : 3000);
  }

  // ---------- the admin API ----------

  function api(method, path, body, asText) {
    return fetch(path, {
      method: method,
      headers: Object.assign({ "Authorization": "Bearer " + state.token }, body ? { "Content-Type": "application/json" } : {}),
      body: body ? JSON.stringify(body) : undefined,
      credentials: "omit",
      cache: "no-store"
    }).then(function (res) {
      return res.text().then(function (text) {
        if (!res.ok) {
          var msg = "The kernel answered " + res.status + ".";
          try {
            var j = JSON.parse(text);
            if (j && typeof j.error === "string") msg = j.error;
            else if (j && j.error && j.error.message) msg = j.error.message;
          } catch (e) { /* not JSON */ }
          if (res.status === 401) msg = "That token was not accepted.";
          if (res.status === 403) msg = "This token may not do that (a scope is missing).";
          var err = new Error(msg);
          err.status = res.status;
          throw err;
        }
        if (asText) return text;
        return text ? JSON.parse(text) : null;
      });
    });
  }

  // Same rule as the kernel: "*" holds everything.
  function holds(scope) {
    var s = (state.me && state.me.scopes) || [];
    return s.indexOf("*") >= 0 || s.indexOf(scope) >= 0;
  }
  function canFlag(feature) { return holds("flags:write") || holds("flags:write:" + feature); }

  // ---------- /metrics (Prometheus text) ----------

  function parseProm(text) {
    var out = { req: {}, buckets: {}, inflight: null, auth: {}, m: {} };
    text.split("\n").forEach(function (line) {
      if (!line || line.charAt(0) === "#") return;
      var m = /^([a-zA-Z_:][a-zA-Z0-9_:]*)(?:\{(.*)\})?\s+(\S+)$/.exec(line);
      if (!m) return;
      var name = m[1], labels = {}, val = parseFloat(m[3]), x;
      if (m[2]) {
        var re = /([a-zA-Z_][a-zA-Z0-9_]*)="((?:[^"\\]|\\.)*)"/g;
        while ((x = re.exec(m[2]))) labels[x[1]] = x[2].replace(/\\(.)/g, function (_, c) { return c === "n" ? "\n" : c; });
      }
      var key = labels.feature + "." + labels.op;
      if (name !== "kernel_requests_total" && name.indexOf("kernel_request_duration_seconds") !== 0) (out.m[name] = out.m[name] || []).push({ l: labels, v: val });
      if (name === "kernel_requests_total") {
        (out.req[key] = out.req[key] || { feature: labels.feature, status: {} }).status[labels.status] = val;
      } else if (name === "kernel_request_duration_seconds_bucket") {
        (out.buckets[key] = out.buckets[key] || { feature: labels.feature, le: {} }).le[labels.le] = val;
      } else if (name === "kernel_in_flight") {
        out.inflight = val;
      } else if (name === "kernel_auth_requests_total") {
        var p = labels.provider || "";
        (out.auth[p] = out.auth[p] || { accepted: 0, rejected: 0, none: 0 })[labels.result] = val;
      }
    });
    return out;
  }

  // windowStats counts responses for one feature (or all) between the last
  // two reads. With only one read, it counts since the kernel started and
  // has no rate.
  function windowStats(feature) {
    var cur = state.prom, prev = state.prev;
    if (!cur) return null;
    var secs = prev ? (state.promAt - state.prevAt) / 1000 : 0;
    var w = { total: 0, c2: 0, c4: 0, c5: 0, le: {} };
    Object.keys(cur.req).forEach(function (k) {
      var r = cur.req[k];
      if (feature ? r.feature !== feature : r.feature === "_unmatched") return;
      var p = prev && prev.req[k];
      Object.keys(r.status).forEach(function (s) {
        var d = r.status[s] - ((p && p.status[s]) || 0);
        if (d < 0) d = r.status[s]; // the kernel restarted
        var code = parseInt(s, 10);
        w.total += d;
        if (code >= 500) w.c5 += d; else if (code >= 400) w.c4 += d; else w.c2 += d;
      });
    });
    Object.keys(cur.buckets).forEach(function (k) {
      var b = cur.buckets[k];
      if (feature ? b.feature !== feature : b.feature === "_unmatched") return;
      var p = prev && prev.buckets[k];
      Object.keys(b.le).forEach(function (bound) {
        var d = b.le[bound] - ((p && p.le[bound]) || 0);
        if (d < 0) d = b.le[bound];
        w.le[bound] = (w.le[bound] || 0) + d;
      });
    });
    w.rate = secs > 0 ? w.total / secs : null;
    w.p95 = quantile(w.le, 0.95);
    w.secs = secs;
    return w;
  }

  // metric returns the samples of one metric from the last read: [{l: labels, v: value}].
  function metric(name) { return (state.prom && state.prom.m[name]) || []; }
  // metricSum adds the samples whose labels match (all of them with no match).
  function metricSum(name, match) {
    var sum = 0, found = false;
    metric(name).forEach(function (x) {
      for (var k in (match || {})) if (x.l[k] !== match[k]) return;
      sum += x.v; found = true;
    });
    return found ? sum : null;
  }
  // delta is how much a counter grew between the last two reads, or null.
  function counterDelta(name, match) {
    var cur = metricSum(name, match);
    if (cur === null || !state.prev) return null;
    var prev = 0;
    ((state.prev.m && state.prev.m[name]) || []).forEach(function (x) {
      for (var k in (match || {})) if (x.l[k] !== match[k]) return;
      prev += x.v;
    });
    return cur >= prev ? cur - prev : cur;
  }

  // recordHistory adds one point to the graphs from the last window: the whole
  // kernel and each feature. The points live in this tab (sessionStorage), so
  // a reload keeps the graph, and closing the tab forgets it.
  var HISTORY_MAX = 720; // one hour at one read every 5 s, more than enough for 10 s reads
  var HISTORY_KEY = "kernel-ui-history";
  function loadHistory() {
    try {
      var h = JSON.parse(sessionStorage.getItem(HISTORY_KEY) || "[]");
      if (Array.isArray(h)) state.history = h.filter(function (p) { return p && typeof p.t === "number"; }).slice(-HISTORY_MAX);
    } catch (e) { state.history = []; }
  }
  function saveHistory() {
    try { sessionStorage.setItem(HISTORY_KEY, JSON.stringify(state.history.slice(-360))); } catch (e) { /* full or private mode: memory only */ }
  }
  function recordHistory(now) {
    var w = windowStats(null);
    if (!w || w.rate === null) return;
    var last = state.history[state.history.length - 1];
    if (last && now - last.t < MIN_WINDOW_MS) return;
    var per = {};
    state.features.forEach(function (f) {
      var fw = windowStats(f.name);
      if (fw && fw.rate !== null) per[f.name] = [fw.rate, fw.secs > 0 ? fw.c5 / fw.secs : 0, fw.p95];
    });
    state.history.push({ t: now, rate: w.rate, err: w.secs > 0 ? w.c5 / w.secs : 0, p95: w.p95, f: per, fl: state.prom.inflight });
    if (state.history.length > HISTORY_MAX) state.history.shift();
    saveHistory();
  }
  // series returns one number for each point of the history: "rate", "err" or "p95", for one feature or all.
  function series(key, feature) {
    if (!feature && useServer()) return fromServer(state.ts).map(function (p) { return p[key]; }).filter(function (v) { return v !== null && v !== undefined; });
    var idx = { rate: 0, err: 1, p95: 2 }[key];
    return state.history.map(function (p) {
      if (!feature) return p[key];
      return p.f && p.f[feature] ? p.f[feature][idx] : null;
    }).filter(function (v) { return v !== null && v !== undefined; });
  }

  // ---------- traffic graph ----------

  var SVGNS = "http://www.w3.org/2000/svg";
  function svgEl(tag, attrs) {
    var n = document.createElementNS(SVGNS, tag);
    Object.keys(attrs || {}).forEach(function (k) { n.setAttribute(k, String(attrs[k])); });
    return n;
  }
  function niceMax(v) {
    if (!(v > 0)) return 1;
    var p = Math.pow(10, Math.floor(Math.log10(v))), f = v / p;
    return (f <= 1 ? 1 : f <= 2 ? 2 : f <= 5 ? 5 : 10) * p;
  }
  function fmtClock(t) { return new Date(t).toLocaleTimeString([], { hour: "2-digit", minute: "2-digit", second: "2-digit" }); }
  function fmtSpan(ms) {
    var s = Math.round(ms / 1000);
    return s < 90 ? s + " s" : s < 5400 ? Math.round(s / 60) + " min" : (s / 3600).toFixed(1) + " h";
  }

  // historyFor returns {t, rate, err, p95} points for one feature, or the whole kernel.
  function historyFor(feature) {
    if (useServer()) return fromServer(feature ? state.tsFeat : state.ts);
    if (!feature) return state.history;
    var out = [];
    state.history.forEach(function (p) { if (p.f && p.f[feature]) out.push({ t: p.t, rate: p.f[feature][0], err: p.f[feature][1], p95: p.f[feature][2] }); });
    return out;
  }

  // renderRange draws the time range buttons. A kernel without history offers only Live.
  function renderRange() {
    var opts = state.tsOk === false ? [["live", "Live"]] : [["live", "Live"], ["15m", "15 m"], ["1h", "1 h"], ["6h", "6 h"], ["24h", "24 h"]];
    fill($("ov-range"), opts.map(function (o) {
      return el("button", { type: "button", "aria-pressed": String(state.range === o[0] || (state.tsOk === false && o[0] === "live")), text: o[1],
        onclick: function () { state.range = o[0]; if (o[0] !== "live") state.tsOk = null; load(); } });
    }));
    $("ov-range-note").hidden = state.tsOk !== false;
  }

  function renderTraffic() {
    var card = $("ov-traffic"), box = $("ov-chart"), read = $("ov-chart-read");
    var h = historyFor(state.chartFeature);
    card.hidden = !state.metricsAllowed;
    if (!state.metricsAllowed) return;
    clear(box);
    renderRange();
    if (h.length < 2 && useServer()) {
      read.textContent = "The kernel has too few samples for this range yet. It takes one every " + (state.ts.step_seconds || 10) + " s.";
      return;
    }
    if (h.length < 2) {
      read.textContent = "Measuring. The graph starts after a few reads, one every " + Math.round(REFRESH_MS / 1000) + " s. It keeps the last hour, and only while this page is open.";
      return;
    }
    var W = Math.max(320, Math.round(box.clientWidth || 720)), H = 200, L = 40, R = 12, T = 10, B = 24; // one unit is one pixel, so the text keeps its size
    var t0 = h[0].t, t1 = h[h.length - 1].t, span = Math.max(t1 - t0, 1);
    var peak = 0;
    h.forEach(function (p) { peak = Math.max(peak, p.rate, p.err); });
    var top = niceMax(peak);
    var x = function (t) { return L + (t - t0) / span * (W - L - R); };
    var y = function (v) { return T + (1 - v / top) * (H - T - B); };
    var svg = svgEl("svg", { viewBox: "0 0 " + W + " " + H, role: "img",
      "aria-label": "Requests per second over the last " + fmtSpan(span) + ", now " + fmtRate(h[h.length - 1].rate) });
    [0, 0.5, 1].forEach(function (f) {
      var gy = y(top * f);
      svg.appendChild(svgEl("line", { class: "grid", x1: L, x2: W - R, y1: gy, y2: gy }));
      var lab = svgEl("text", { class: "axis", x: L - 6, y: gy + 4, "text-anchor": "end" });
      lab.textContent = fmtRate(top * f);
      svg.appendChild(lab);
    });
    [[t0, "start"], [t0 + span / 2, "middle"], [t1, "end"]].forEach(function (a) {
      var lab = svgEl("text", { class: "axis", x: x(a[0]), y: H - 6, "text-anchor": a[1] });
      lab.textContent = fmtClock(a[0]);
      svg.appendChild(lab);
    });
    var pts = function (key) { return h.map(function (p) { return x(p.t).toFixed(1) + "," + y(p[key]).toFixed(1); }).join(" "); };
    svg.appendChild(svgEl("polygon", { class: "area-req", points: x(t0).toFixed(1) + "," + y(0) + " " + pts("rate") + " " + x(t1).toFixed(1) + "," + y(0) }));
    svg.appendChild(svgEl("polyline", { class: "line-req", points: pts("rate") }));
    svg.appendChild(svgEl("polyline", { class: "line-err", points: pts("err") }));
    // Admin changes from the audit log, as markers on the time axis.
    (state.recent || []).filter(function (e) { return e.outcome === "ok"; }).forEach(function (e) {
      var tm = new Date(e.time).getTime();
      if (!(tm >= t0 && tm <= t1)) return;
      var mx = x(tm);
      svg.appendChild(svgEl("line", { class: "mark-line", x1: mx, x2: mx, y1: T, y2: H - B }));
      var c = svgEl("circle", { class: "mark-dot", cx: mx, cy: T + 4, r: 5 });
      var tt = svgEl("title"); tt.textContent = fmtClock(tm) + " " + (e.actor || "unknown") + " " + e.action + (e.feature ? " " + e.feature : "");
      c.appendChild(tt); svg.appendChild(c);
    });
    var cursor = svgEl("line", { class: "cursor", y1: T, y2: H - B, visibility: "hidden" });
    var dReq = svgEl("circle", { class: "dot-req", r: 4, visibility: "hidden" });
    var dErr = svgEl("circle", { class: "dot-err", r: 4, visibility: "hidden" });
    [cursor, dReq, dErr].forEach(function (n) { svg.appendChild(n); });
    var values = function (p) {
      return fmtRate(p.rate) + " requests/s, " + fmtRate(p.err) + " errors/s" + (p.p95 !== null ? ", p95 " + fmtLatency(p.p95) : "");
    };
    var summary = function (p) { return fmtClock(p.t) + ": " + values(p); };
    var last = h[h.length - 1];
    var source = useServer() ? "Kernel history" : "This page's history";
    read.textContent = source + ", last " + fmtSpan(span) + ". Now: " + values(last) + ". Point at the graph to read one moment. Circles are admin changes.";
    var point = function (ev) {
      var r = svg.getBoundingClientRect();
      var px = (ev.clientX - r.left) / r.width * W;
      var best = h[0];
      h.forEach(function (p) { if (Math.abs(x(p.t) - px) < Math.abs(x(best.t) - px)) best = p; });
      cursor.setAttribute("x1", x(best.t)); cursor.setAttribute("x2", x(best.t));
      dReq.setAttribute("cx", x(best.t)); dReq.setAttribute("cy", y(best.rate));
      dErr.setAttribute("cx", x(best.t)); dErr.setAttribute("cy", y(best.err));
      [cursor, dReq, dErr].forEach(function (n) { n.setAttribute("visibility", "visible"); });
      read.textContent = summary(best);
    };
    svg.addEventListener("pointermove", point);
    svg.addEventListener("pointerdown", point);
    svg.addEventListener("pointerleave", function () {
      [cursor, dReq, dErr].forEach(function (n) { n.setAttribute("visibility", "hidden"); });
      read.textContent = source + ", last " + fmtSpan(span) + ". Now: " + values(last) + ". Point at the graph to read one moment. Circles are admin changes.";
    });
    box.appendChild(svg);
  }

  var resizeTimer = 0;
  window.addEventListener("resize", function () { clearTimeout(resizeTimer); resizeTimer = setTimeout(function () { if (!$("app").hidden && state.view === "overview") renderTraffic(); }, 150); });

  // quantile returns the upper bound of the latency bucket that holds the
  // q-th share of calls (buckets are cumulative), or null with no calls.
  function quantile(le, q) {
    var all = le["+Inf"] || 0;
    if (!all) return null;
    var bounds = Object.keys(le).filter(function (b) { return b !== "+Inf"; })
      .map(function (b) { return { b: parseFloat(b), n: le[b] }; })
      .sort(function (a, c) { return a.b - c.b; });
    for (var i = 0; i < bounds.length; i++) if (bounds[i].n >= q * all) return bounds[i].b;
    return Infinity;
  }

  function windowLabel() {
    if (!state.prev) return "since the kernel started";
    return "last " + Math.round((state.promAt - state.prevAt) / 1000) + " s";
  }

  // ---------- feature state ----------

  function featureState(f) {
    if (!f.enabled) return { text: "Off", kind: "off" };
    if (f.circuit === "open") return { text: "Circuit open", kind: "bad" };
    if (f.circuit === "half-open") return { text: "Circuit half-open", kind: "warn" };
    if (typeof f.percent === "number" && f.percent < 100) return { text: "Rollout " + f.percent + "%", kind: "warn" };
    return { text: "On", kind: "ok" };
  }
  function rolloutOf(f) { return typeof f.percent === "number" ? f.percent : 100; }
  function needsAttention(f) { return f.circuit === "open" || f.circuit === "half-open"; }

  // attention lists what someone should look at, most serious first.
  function attention() {
    var items = [];
    var r = state.ready;
    if (r && r.status !== "ready") {
      items.push({ kind: "bad", tag: "Not ready", title: "The kernel reports " + r.status,
        detail: r.failing && r.failing.length ? "Failing checks: " + r.failing.join(", ") + "." : "Load balancers will stop sending it traffic.", view: "overview" });
    }
    var sec = state.security;
    if (isRemotePlainHTTP()) {
      items.push({ kind: "bad", tag: "High", title: "The admin page is served over plain HTTP", detail: "Anyone on the network path can read the admin token. Set KERNEL_TLS_CERT and KERNEL_TLS_KEY, or put TLS in front of the kernel.", view: "access" });
    }
    if (sec && sec.default_admin_token) {
      items.push({ kind: "warn", tag: "Medium", title: "The public development admin token is in use", detail: "KERNEL_ADMIN_TOKEN has the value that kernelctl dev uses. Use a tokens file with one token for each person.", view: "access" });
    }
    if (sec && sec.admin_tokens_all_scopes > 0 && !(sec.admin_tokens_all_scopes === 1 && sec.default_admin_token)) {
      items.push({ kind: "warn", tag: "Medium", title: plural(sec.admin_tokens_all_scopes, "admin token") + " can do everything", detail: "A token with the * scope has every right. Give people scoped tokens instead.", view: "access" });
    }
    (state.alerts || []).forEach(function (a) {
      if (a.state !== "firing") return;
      items.push({ kind: "bad", tag: "Alert", title: a.rule.name + " is firing", detail: a.rule.metric.replace(/_/g, " ") + " is " + (a.value === undefined ? "over" : Math.round(a.value * 100) / 100) + ", the limit is " + a.rule.above + (a.rule.feature ? " for " + a.rule.feature : "") + ". It began " + fmtWhen(a.since) + ".", view: "overview" });
    });
    var ev = state.events;
    if (ev && ev.waiting > 0 && ev.oldest_age_ms > 60000) {
      items.push({ kind: "warn", tag: "Medium", title: plural(ev.waiting, "event") + " wait in the outbox", detail: "The oldest has waited " + fmtAge(ev.oldest_age_ms) + ". Check the broker.", view: "events" });
    }
    state.features.forEach(function (f) {
      if (f.circuit === "open") items.push({ kind: "bad", tag: "Circuit open", title: f.name + " is failing", detail: "Calls get 503 circuit_open until the cooldown ends.", view: "features", feature: f.name });
      else if (f.circuit === "half-open") items.push({ kind: "warn", tag: "Half-open", title: f.name + " is being tested", detail: "One probe call is let through to see if it has recovered.", view: "features", feature: f.name });
    });
    if (state.prev) {
      state.features.forEach(function (f) {
        var w = windowStats(f.name);
        if (w && w.c5 > 0 && f.circuit !== "open") items.push({ kind: "warn", tag: "Errors", title: f.name + " answered " + plural(w.c5, "server error"), detail: "In the " + windowLabel() + ".", view: "features", feature: f.name });
      });
      Object.keys(state.prom.auth).forEach(function (p) {
        if (!p) return;
        var d = state.prom.auth[p].rejected - ((state.prev.auth[p] || {}).rejected || 0);
        if (d >= 10) items.push({ kind: "warn", tag: "Rejected", title: p + " rejected " + plural(d, "credential"), detail: "In the " + windowLabel() + ".", view: "access" });
      });
    }
    state.features.forEach(function (f) {
      Object.keys(f.tenants || {}).sort().forEach(function (t) {
        if (f.tenants[t] === false && f.enabled) items.push({ kind: "off", tag: "Tenant off", title: f.name + " is off for " + t, detail: "A tenant switch overrides the global switch.", view: "features", feature: f.name });
      });
    });
    var rank = { bad: 0, warn: 1, off: 2 };
    items.sort(function (a, b) { return (rank[a.kind] === undefined ? 3 : rank[a.kind]) - (rank[b.kind] === undefined ? 3 : rank[b.kind]); });
    return items;
  }

  // ---------- loading ----------

  // isRemotePlainHTTP is true when this page came over HTTP from another computer.
  // On the same computer (development), plain HTTP is normal, so it is not flagged.
  function isRemotePlainHTTP() {
    var h = location.hostname;
    return location.protocol === "http:" && h !== "localhost" && h !== "127.0.0.1" && h !== "[::1]" && h !== "::1";
  }
  function fmtAge(ms) {
    var s = Math.round(ms / 1000);
    return s < 90 ? s + " s" : s < 5400 ? Math.round(s / 60) + " min" : Math.round(s / 3600) + " h";
  }
  function fmtWhen(iso) {
    if (!iso) return "never";
    var d = new Date(iso), s = (Date.now() - d.getTime()) / 1000;
    if (s < 60) return "just now";
    if (s < 3600) return Math.round(s / 60) + " min ago";
    if (s < 172800) return Math.round(s / 3600) + " h ago";
    return d.toLocaleDateString();
  }
  // loadSeries asks the kernel for its own history. It resolves to {ok, data}:
  // ok is false when this kernel has no /admin/timeseries (an older one) or the
  // token lacks the metrics scope, and then the page keeps its own history.
  function loadSeries(perFeature) {
    if (state.range === "live" || state.tsOk === false || !state.metricsAllowed) return Promise.resolve(null);
    if (perFeature && !state.chartFeature) return Promise.resolve(null);
    var q = "/admin/timeseries?range=" + encodeURIComponent(state.range) + (perFeature ? "&feature=" + encodeURIComponent(state.chartFeature) : "");
    return api("GET", q).then(function (d) { return { ok: true, data: d }; })
      .catch(function (e) { return { ok: false, status: e.status }; });
  }
  function applySeries(all, one) {
    if (all && all.ok) { state.ts = all.data; state.tsOk = true; }
    else if (all && !all.ok && (all.status === 404 || all.status === 403)) { state.tsOk = false; state.ts = null; }
    state.tsFeat = one && one.ok ? one.data : null;
  }
  // fromServer turns the kernel's points into the shape the graph draws.
  function fromServer(ts) {
    return (ts && ts.points || []).map(function (p) {
      return { t: p.t, rate: p.rate, err: p.server_errors, c4: p.client_errors, p95: typeof p.p95_seconds === "number" ? p.p95_seconds : null, fl: p.in_flight };
    });
  }
  function allHistory() { return useServer() ? fromServer(state.ts) : state.history; }
  function useServer() { return state.range !== "live" && state.tsOk === true && state.ts; }

  function optional(path) { return api("GET", path).catch(function () { return null; }); }

  // loadExtra reads what only some views need.
  function loadExtra() {
    var jobs = [];
    if (state.view === "run") {
      jobs.push(api("GET", "/admin/runners").then(function (r) { state.runners = r || []; state.runnersErr = ""; }).catch(function (e) { state.runners = null; state.runnersErr = e.message; }));
      jobs.push(api("GET", "/admin/workflows").then(function (r) { state.workflows = r || []; state.workflowsErr = ""; }).catch(function (e) { state.workflows = null; state.workflowsErr = e.status === 501 ? "This kernel has no workflow engine." : e.message; }));
      jobs.push(api("GET", "/admin/log-level").then(function (r) { state.logLevel = r.level; }).catch(function () { state.logLevel = null; }));
    }
    if (state.view === "operation" && state.opOpen.indexOf(".") > 0) {
      var oi = state.opOpen.indexOf("."), qf = encodeURIComponent(state.opOpen.slice(0, oi)), qo = encodeURIComponent(state.opOpen.slice(oi + 1));
      jobs.push(optional("/admin/calls").then(function (c) { state.calls = c; }));
      jobs.push(optional("/admin/failures?limit=10&feature=" + qf + "&op=" + qo).then(function (c) { state.failures = c; }));
    }
    if (state.view === "audit" || state.view === "operation") jobs.push(api("GET", "/admin/audit?limit=500").then(function (a) { state.audit = a; }).catch(function () { state.audit = null; }));
    if (state.view === "access") {
      jobs.push(optional("/admin/tokens").then(function (t) { state.tokens = t; }));
      jobs.push(optional("/admin/keys").then(function (k) { state.keys = k; }));
    }
    return jobs.length ? Promise.all(jobs).then(render) : Promise.resolve();
  }

  function load() {
    if (state.loading) return Promise.resolve();
    state.loading = true;
    var metricsReq = api("GET", "/metrics", null, true).then(function (t) { state.metricsAllowed = true; return t; })
      .catch(function (e) { if (e.status === 403) state.metricsAllowed = false; return null; });
    var readyReq = fetch("/readyz", { cache: "no-store", credentials: "omit" })
      .then(function (res) { return res.json(); }).catch(function () { return { status: "unreachable" }; });
    return Promise.all([
      api("GET", "/admin/features"),
      api("GET", "/admin/catalog").catch(function () { return []; }),
      api("GET", "/admin/policy").catch(function () { return null; }),
      readyReq, metricsReq,
      optional("/admin/security"), optional("/admin/events"), optional("/admin/storage"), optional("/admin/limits"), optional("/admin/processes"), optional("/admin/info"), optional("/admin/audit?limit=100"), loadSeries(false), loadSeries(true), optional("/admin/alerts")
    ]).then(function (res) {
      state.security = res[5]; state.events = res[6]; state.storage = res[7]; state.limits = res[8]; state.processes = res[9] || []; state.info = res[10]; state.recent = res[11] || []; applySeries(res[12], res[13]); state.alerts = (res[14] && res[14].alerts) || [];
      state.features = res[0] || [];
      state.catalog = res[1] || [];
      state.policy = res[2];
      state.ready = res[3];
      if (res[4] !== null) {
        // Keep the older sample when this read comes soon after the last one
        // (a reload after a click), so rates never cover just a second or two.
        var now = Date.now();
        if (state.prom && now - state.promAt >= MIN_WINDOW_MS) { state.prev = state.prom; state.prevAt = state.promAt; }
        state.prom = parseProm(res[4]);
        state.promAt = now;
        recordHistory(now);
      }
      state.updatedAt = Date.now();
      if (!state.selected || !state.features.some(function (f) { return f.name === state.selected; })) {
        var first = state.features.filter(needsAttention)[0] || state.features[0];
        state.selected = first ? first.name : "";
      }
      render();
      return loadExtra();
    }).catch(function (e) {
      if (e.status === 401) { disconnect("That token is no longer accepted."); return; }
      toast(e.message, true);
    }).then(function () { state.loading = false; });
  }

  function schedule(ms) {
    clearTimeout(state.timer);
    state.timer = setTimeout(function () {
      if (state.paused) schedule(REFRESH_MS);
      else if (document.visibilityState === "visible" && !$("app").hidden) load().then(function () { schedule(REFRESH_MS); });
      else schedule(REFRESH_MS);
    }, ms);
  }

  // act runs a change, tells the person, and reloads.
  function act(promise, done) {
    return promise.then(function () { toast(done); return load(); })
      .catch(function (e) { toast(e.message, true); });
  }

  // ---------- rendering ----------

  function render() {
    $("me-name").textContent = state.me ? state.me.name : "";
    renderShell();
    $("live-state").className = "live" + (state.paused ? " paused" : "");
    $("live-text").textContent = state.paused ? "Paused" : "Live";
    Array.prototype.forEach.call(document.querySelectorAll("#nav a"), function (a) {
      var cur = state.view === "operation" ? "operations" : state.view;
      if (a.getAttribute("data-view") === cur) a.setAttribute("aria-current", "page");
      else a.removeAttribute("aria-current");
    });
    $("enc-chip").hidden = !isRemotePlainHTTP();
    VIEWS.forEach(function (v) { $("view-" + v).hidden = v !== state.view; });
    if (state.view === "overview") renderOverview();
    if (state.view === "features") renderFeatures();
    if (state.view === "operations") renderOperations();
    if (state.view === "access") renderAccess();
    if (state.view === "operation") renderOperation();
    if (state.view === "run") renderRun();
    if (state.view === "system") renderSystem();
    if (state.view === "events") renderEvents();
    if (state.view === "storage") renderStorage();
    if (state.view === "audit") renderAudit();
  }

  function kpi(label, value, sub, bad) {
    return el("div", { class: "kpi" }, [
      el("span", { class: "kpi-label", text: label }),
      el("span", { class: "kpi-value", text: value }),
      el("span", { class: "kpi-sub" + (bad ? " bad" : ""), text: sub })
    ]);
  }

  // sparkline draws a small line of numbers. A flat or empty series draws a plain line.
  function sparkline(values, kind) {
    var W = 120, H = 32, svg = svgEl("svg", { viewBox: "0 0 " + W + " " + H, class: "spark " + (kind || ""), "aria-hidden": "true", preserveAspectRatio: "none" });
    var v = values.filter(function (x) { return typeof x === "number" && isFinite(x); }).slice(-60);
    if (v.length < 2) { svg.appendChild(svgEl("line", { class: "spark-flat", x1: 0, x2: W, y1: H - 3, y2: H - 3 })); return svg; }
    var lo = Math.min.apply(null, v), hi = Math.max.apply(null, v);
    if (hi === lo) { hi = lo + 1; }
    var pts = v.map(function (n, i) { return (3 + (W - 6) * i / (v.length - 1)).toFixed(1) + "," + (H - 3 - (H - 6) * (n - lo) / (hi - lo)).toFixed(1); });
    svg.appendChild(svgEl("polygon", { class: "spark-area", points: "3," + (H - 3) + " " + pts.join(" ") + " " + (W - 3) + "," + (H - 3) }));
    svg.appendChild(svgEl("polyline", { class: "spark-line", points: pts.join(" ") }));
    return svg;
  }

  // change describes how a number moved against the start of the graph.
  function change(values, unit, higherIsWorse) {
    var v = values.filter(function (x) { return typeof x === "number" && isFinite(x); });
    if (v.length < 4) return { text: "", cls: "" };
    var first = v[Math.max(0, v.length - 31)], now = v[v.length - 1], d = now - first;
    if (Math.abs(d) < Math.max(Math.abs(first) * 0.05, 0.05)) return { text: "steady", cls: "" };
    var up = d > 0, txt = (up ? "▲ " : "▼ ") + (unit === "%" ? Math.abs(d).toFixed(1) + " points" : Math.abs(Math.round(100 * d / (first || 1))) + "%");
    return { text: txt, cls: higherIsWorse ? (up ? "worse" : "better") : "" };
  }

  // signal is one golden-signal tile: a number, how it moved, a sparkline.
  function signal(label, value, unit, sub, values, kind, delta) {
    return el("div", { class: "signal" }, [
      el("div", { class: "signal-head" }, [el("span", { class: "kpi-label", text: label }), delta && delta.text ? el("span", { class: "delta " + delta.cls, text: delta.text }) : null]),
      el("div", { class: "signal-val" }, [el("span", { class: "kpi-value", text: value }), unit ? el("span", { class: "signal-unit", text: unit }) : null]),
      sparkline(values, kind),
      el("span", { class: "kpi-sub", text: sub })
    ]);
  }

  // verdictOf turns the list of things that need attention into one line.
  function verdictOf(items) {
    var bad = items.filter(function (a) { return a.kind === "bad"; }).length;
    var warn = items.filter(function (a) { return a.kind === "warn"; }).length;
    if (bad) return { kind: "bad", icon: "!", title: plural(bad, "thing") + " need" + (bad === 1 ? "s" : "") + " attention now", sub: items.filter(function (a) { return a.kind === "bad"; })[0].title + "." };
    if (warn) return { kind: "warn", icon: "!", title: plural(warn, "thing") + " to look at", sub: items.filter(function (a) { return a.kind === "warn"; })[0].title + "." };
    return { kind: "ok", icon: "✓", title: "Everything looks fine", sub: plural(state.features.length, "feature") + " loaded, and nothing needs attention." };
  }

  function renderVerdict() {
    var items = attention(), v = verdictOf(items), r = state.ready || {};
    var chips = [pill(r.status === "ready" ? "Ready" : "Not ready", r.status === "ready" ? "ok" : "bad")];
    ((state.storage && state.storage.backends) || []).forEach(function (b) { chips.push(pill(cap(b.kind), b.healthy ? "ok" : "bad")); });
    var ev = state.events;
    if (ev && (ev.durable || ev.waiting > 0)) chips.push(pill("Outbox " + ev.waiting, ev.waiting > 0 && ev.oldest_age_ms > 60000 ? "warn" : "ok"));
    if (state.processes.length) chips.push(pill(plural(state.processes.length, "process"), "ok"));
    var box = $("ov-verdict");
    box.className = "verdict " + v.kind;
    fill(box, [
      el("span", { class: "verdict-bar" }),
      el("div", { class: "verdict-main" }, [el("span", { class: "verdict-icon", "aria-hidden": "true", text: v.icon }),
        el("div", { class: "stack-2" }, [el("span", { class: "verdict-title", text: v.title }), el("span", { class: "verdict-sub", text: v.sub })])]),
      el("div", { class: "verdict-chips" }, chips)
    ]);
  }

  // renderShell fills the rail: the kernel's name and version, and a count on the sections that need a look.
  function renderShell() {
    var items = attention(), info = state.info, v = verdictOf(items);
    $("env-dot").className = "dot " + (v.kind === "ok" ? "" : v.kind);
    $("env-name").textContent = info && info.version ? "Kernel " + info.version : "Kernel";
    $("env-sub").textContent = info && info.go_version ? info.go_version : "";
    var counts = {};
    items.forEach(function (a) { var k = a.view; (counts[k] = counts[k] || { n: 0, bad: false }).n++; if (a.kind === "bad") counts[k].bad = true; });
    VIEWS.forEach(function (name) {
      var b = $("badge-" + name);
      if (!b) return;
      var c = name === "overview" ? null : counts[name];
      b.hidden = !c;
      if (c) { b.textContent = String(c.n); b.className = "nav-badge" + (c.bad ? " bad" : ""); }
    });
  }

  function renderOverview() {
    $("ov-updated").textContent = "Updated " + new Date(state.updatedAt).toLocaleTimeString();
    renderVerdict();

    var w = windowStats(null);
    var kpis;
    if (!state.metricsAllowed) {
      kpis = [kpi("Traffic", "–", "This token lacks the metrics scope.")];
    } else {
      var ratio = allHistory().map(function (p) { return p.rate > 0 ? 100 * p.err / p.rate : 0; });
      var p50 = w ? quantile(w.le, 0.5) : null, p99 = w ? quantile(w.le, 0.99) : null;
      var lim = state.limits && state.limits.max_in_flight;
      kpis = [
        signal("Traffic", w && w.rate !== null ? fmtRate(w.rate) : "–", "req/s", w && w.rate !== null ? windowLabel() : "measuring, back in a few seconds", series("rate"), "", change(series("rate"), "", false)),
        signal("Errors", w ? fmtPct(w.c5, w.total) : "–", "5xx", windowLabel() + (w && w.c4 ? ", " + fmtInt(w.c4) + " client errors" : ""), ratio, "bad", change(ratio, "%", true)),
        signal("Latency p95", w ? fmtLatency(w.p95) : "–", "", "p50 " + fmtLatency(p50) + " · p99 " + fmtLatency(p99), series("p95").map(function (x) { return x === Infinity ? 10 : x; }), "warn", { text: "", cls: "" }),
        signal("Load", state.prom && state.prom.inflight !== null ? fmtInt(state.prom.inflight) : "–", lim ? "of " + fmtInt(lim) + " in flight" : "in flight", lim ? "limit on requests running at once" : "no limit on requests in flight", allHistory().map(function (p) { return p.fl; }), "", { text: "", cls: "" })
      ];
    }
    fill($("ov-kpis"), kpis);
    $("ov-kpis").className = state.metricsAllowed ? "kpis signals" : "kpis";
    var sel = $("ov-chart-feature");
    if (sel.options.length !== state.features.length + 1) {
      fill(sel, [el("option", { value: "", text: "All features" })].concat(state.features.map(function (f) { return el("option", { value: f.name, text: f.name }); })));
    }
    sel.value = state.chartFeature;
    renderTraffic();

    var items = attention();
    $("ov-att-count").textContent = items.length ? plural(items.length, "item") : "";
    fill($("ov-attention"), items.length ? items.map(function (a) {
      return el("li", {}, [
        pill(a.tag, a.kind),
        el("div", { class: "att-body" }, [el("span", { text: a.title }), el("span", { text: a.detail })]),
        el("a", { href: "#" + a.view, text: "View", onclick: function () { if (a.feature) state.selected = a.feature; } })
      ]);
    }) : [el("li", { class: "empty" }, ["Nothing needs attention."])]);

    fill($("ov-features"), state.features.map(function (f) {
      var st = featureState(f), fw = windowStats(f.name);
      var sev = st.kind === "bad" ? " is-bad" : st.kind === "warn" ? " is-warn" : !f.enabled ? " is-off" : "";
      return el("div", { class: "tile" + sev }, [
        el("div", { class: "tile-head" }, [el("a", { class: "name", href: "#features", text: f.name, onclick: function () { state.selected = f.name; } }), f.version ? el("span", { class: "name-sub", text: f.version }) : null, el("span", { class: "grow" }), switchButton(f)]),
        sparkline(series("rate", f.name), st.kind === "bad" ? "bad" : ""),
        el("div", { class: "tile-nums" }, [
          el("span", { text: fw && fw.rate !== null ? fmtRate(fw.rate) + " req/s" : "–" }),
          el("span", { class: fw && fw.c5 > 0 ? "bad-text" : "", text: "5xx " + (fw ? fmtPct(fw.c5, fw.total) : "–") }),
          el("span", { text: fw ? fmtLatency(fw.p95) : "–" })]),
        el("div", { class: "tile-tags" }, [pill(st.text, st.kind), el("span", { class: "tag", text: f.process ? f.process : "kernel" })])
      ]);
    }));

    $("ov-resp-window").textContent = state.metricsAllowed ? windowLabel() : "";
    var bars = $("ov-resp-bar").children;
    var total = w ? w.total : 0;
    [w ? w.c2 : 0, w ? w.c4 : 0, w ? w.c5 : 0].forEach(function (n, i) { bars[i].style.width = (total ? 100 * n / total : 0) + "%"; });
    fill($("ov-resp"), [["2xx", w ? w.c2 : 0, false], ["4xx", w ? w.c4 : 0, false], ["5xx", w ? w.c5 : 0, true]].map(function (row) {
      return el("div", {}, [el("dt", { text: row[0] }), el("dd", { class: row[2] && row[1] > 0 ? "bad-text" : "", text: total ? fmtPct(row[1], total) : "–" })]);
    }));

    renderRecent();
    renderSecurityCard();
    renderStorageCard();
    var auth = state.prom ? state.prom.auth : {};
    var names = Object.keys(auth).filter(function (p) { return p; });
    var rows = names.map(function (p) {
      return el("li", {}, [el("span", { class: "name", text: p }),
        el("span", { class: "small muted", text: fmtInt(auth[p].accepted) + " ok · " + fmtInt(auth[p].rejected) + " rejected" })]);
    });
    if (auth[""]) rows.push(el("li", {}, [el("span", { class: "muted", text: "anonymous" }), el("span", { class: "small muted", text: fmtInt(auth[""].none) + " requests" })]));
    fill($("ov-signin"), rows.length ? rows : [el("li", { class: "empty" }, [state.metricsAllowed ? "No sign-in config: every caller is anonymous." : "This token lacks the metrics scope."])]);
  }

  function renderRecent() {
    var list = (state.recent || []).filter(function (e) { return e.outcome === "ok"; }).slice(0, 6);
    fill($("ov-recent"), list.length ? list.map(function (e) {
      return el("li", {}, [el("span", { class: "small muted mono", text: new Date(e.time).toLocaleTimeString() }),
        el("div", { class: "att-body" }, [el("span", { text: (e.actor || "unknown") + " · " + e.action }), el("span", { text: [e.feature].concat(Object.keys(e.detail || {}).sort().map(function (k) { return k + ": " + e.detail[k]; })).filter(Boolean).join(" · ") })])]);
    }) : [el("li", { class: "empty" }, ["No admin change since the kernel started, or this token cannot read the audit log."])]);
  }

  // The kernel names these open_connections and max_connections.
  function openOf(b) { return b.open_connections || b.open || 0; }
  function maxOf(b) { return b.max_connections || b.max || 0; }

  function row(label, value) { return el("li", {}, [el("span", { text: label }), value]); }

  function renderSecurityCard() {
    var sec = state.security, f = sec && sec.facts;
    if (!sec) { fill($("ov-security"), [el("li", { class: "empty" }, ["This token cannot read the security summary."])]); return; }
    var plain = !(f && f.tls) && isRemotePlainHTTP();
    var items = [
      row("Admin connection", pill(isRemotePlainHTTP() ? "Plain HTTP" : (f && f.tls ? "TLS" : "Local"), isRemotePlainHTTP() ? "bad" : "ok")),
      row("Admin address", f ? pill(f.admin_separate ? "Separate" : "Same as the API", f.admin_separate ? "ok" : "warn") : el("span", { class: "dim", text: "–" })),
      row("Admin tokens", el("span", { class: "small", text: sec.admin_tokens + (sec.admin_tokens_all_scopes ? " · " + sec.admin_tokens_all_scopes + " with *" : "") })),
      f && f.socket_private !== undefined ? row("Features socket", pill(f.socket_private ? "Private, same user" : "Not checked", f.socket_private ? "ok" : "warn")) : null,
      f && f.storage_isolation ? row("Feature SQL isolation", pill(f.storage_isolation === "shared" ? "Shared account" : "Own " + f.storage_isolation, f.storage_isolation === "shared" ? "warn" : "ok")) : null,
      row("Failed admin sign-ins, 1 h", el("span", { text: String(sec.failed_admin_signins_1h) }))
    ];
    void plain;
    fill($("ov-security"), items);
  }

  function renderStorageCard() {
    var st = state.storage;
    if (!st) { fill($("ov-storage"), [el("li", { class: "empty" }, ["This token cannot read the storage state."])]); return; }
    var rows = (st.backends || []).map(function (b) {
      return row(cap(b.kind) + (openOf(b) ? " · " + openOf(b) + (maxOf(b) ? " of " + maxOf(b) : "") + " connections" : ""), pill(b.healthy ? "Healthy" : "Down", b.healthy ? "ok" : "bad"));
    });
    fill($("ov-storage"), rows.length ? rows : [el("li", { class: "empty" }, [st.note || "The data is in memory."])]);
  }

  // ---------- features ----------

  function renderFeatures() {
    var q = state.featureQuery.trim().toLowerCase();
    var filters = [
      { id: "all", label: "All", test: function () { return true; } },
      { id: "on", label: "On", test: function (f) { return f.enabled; } },
      { id: "off", label: "Off", test: function (f) { return !f.enabled; } },
      { id: "attention", label: "Needs attention", test: needsAttention }
    ];
    fill($("feat-filters"), filters.map(function (fl) {
      var n = state.features.filter(fl.test).length;
      return el("button", { type: "button", "aria-pressed": String(state.featureFilter === fl.id), text: fl.label + " " + n,
        onclick: function () { state.featureFilter = fl.id; renderFeatures(); } });
    }));
    var test = filters.filter(function (fl) { return fl.id === state.featureFilter; })[0].test;
    var shown = state.features.filter(function (f) { return test(f) && (!q || f.name.toLowerCase().indexOf(q) >= 0); });
    $("feat-empty").hidden = shown.length > 0;
    fill($("feat-rows"), shown.map(function (f) {
      var s = featureState(f), pct = rolloutOf(f);
      var tenants = Object.keys(f.tenants || {}).sort().map(function (t) { return t + ": " + (f.tenants[t] ? "on" : "off"); }).join(", ");
      var circuit = f.circuit === "open" ? pill("Open", "bad") : f.circuit === "half-open" ? pill("Half-open", "warn") : f.circuit ? pill("Closed", "ok") : el("span", { class: "dim", text: "–" });
      return el("tr", { class: "clickable" + (f.name === state.selected ? " is-selected" : ""), "data-state": s.text, onclick: function (ev) {
        if (ev.target.closest("button")) return;
        state.selected = f.name; renderFeatures();
      } }, [
        el("td", {}, [el("div", { class: "stack-2" }, [
          el("button", { type: "button", class: "link-btn name", text: f.name, "aria-label": "Show " + f.name, onclick: function () { state.selected = f.name; renderFeatures(); } }),
          el("span", { class: "name-sub", text: (f.version ? f.version + " · " : "") + plural(f.ops, "operation") })
        ])]),
        el("td", {}, [switchButton(f)]),
        el("td", {}, [el("div", { class: "meter-row" }, [meter(f.enabled ? pct : 0), el("span", { text: !f.enabled ? "Nobody (off)" : pct >= 100 ? "Everyone" : pct + "%" })])]),
        el("td", { class: tenants ? "" : "dim", text: tenants || "None" }),
        el("td", {}, [circuit]),
        el("td", {}, [f.process ? el("div", { class: "stack-2" }, [el("span", { text: processName(f.process) }), el("span", { class: "name-sub", text: "generation " + f.generation })]) : el("span", { class: "dim", text: "kernel" })])
      ]);
    }));
    // Don't rebuild the detail while someone is typing in it.
    var focus = document.activeElement;
    if (!(focus && focus !== document.body && $("feat-detail").contains(focus) && focus.tagName === "INPUT")) renderDetail();
  }

  function switchButton(f) {
    var allowed = canFlag(f.name);
    return el("button", { type: "button", class: "switch", "aria-pressed": String(f.enabled),
      "aria-label": (f.enabled ? "Switch " + f.name + " off" : "Switch " + f.name + " on"),
      title: allowed ? null : "This token may not switch " + f.name, disabled: !allowed,
      onclick: function () {
        act(api("PUT", "/admin/features/" + encodeURIComponent(f.name), { enabled: !f.enabled }), f.name + " switched " + (f.enabled ? "off" : "on") + ".");
      } });
  }

  function processName(p) { return p; }

  function limitsPanel() {
    var l = state.limits;
    if (!l) return null;
    var can = holds("limits:write");
    var rl = l.rate_limit || { per_second: 0, burst: 0 };
    var t = el("input", { id: "lim-timeout", class: "input", type: "number", min: "100", max: "300000", value: String(l.timeout_ms), disabled: !can });
    var m = el("input", { id: "lim-inflight", class: "input", type: "number", min: "0", value: String(l.max_in_flight), disabled: !can });
    var ps = el("input", { id: "lim-rate", class: "input", type: "number", min: "0", step: "any", value: String(rl.per_second), disabled: !can });
    var bu = el("input", { id: "lim-burst", class: "input", type: "number", min: "0", value: String(rl.burst), disabled: !can });
    var form = el("form", { class: "limit-form", onsubmit: function (ev) {
      ev.preventDefault();
      var body = { timeout_ms: Number(t.value), max_in_flight: Number(m.value), rate_limit: { per_second: Number(ps.value), burst: Number(bu.value), ops: (rl.ops || {}) } };
      act(api("PUT", "/admin/limits", body), "Limits changed. They last until the kernel restarts.");
    } }, [
      el("label", { for: "lim-timeout" }, ["Timeout (ms)", t]),
      el("label", { for: "lim-inflight" }, ["Requests in flight (0 = no limit)", m]),
      el("label", { for: "lim-rate" }, ["Rate limit for each caller and operation, per second (0 = none)", ps]),
      el("label", { for: "lim-burst" }, ["Burst", bu]),
      el("button", { type: "submit", class: "btn btn-sm", disabled: !can, text: "Change limits" }),
      can ? null : el("span", { class: "small muted", text: "Needs the limits:write scope." })
    ]);
    return el("div", { class: "detail-sec" }, [el("span", { class: "sec-title", text: "Limits" }),
      el("span", { class: "small muted", text: l.in_flight + " running now. A change lasts until the kernel restarts, and goes to the audit log." }), form]);
  }

  function renderDetail() {
    var box = $("feat-detail");
    var f = state.features.filter(function (x) { return x.name === state.selected; })[0];
    if (!f) { fill(box, [el("p", { class: "empty", text: "Pick a feature to manage it." })]); return; }
    var allowed = canFlag(f.name), s = featureState(f), pct = rolloutOf(f);
    var cat = state.catalog.filter(function (c) { return c.name === f.name; })[0];
    var path = "/admin/features/" + encodeURIComponent(f.name);

    var steps = [0, 10, 50, 100].map(function (p) {
      return el("button", { type: "button", "aria-pressed": String(f.enabled && pct === p), disabled: !allowed || !f.enabled, text: p + "%",
        onclick: function () { act(api("PUT", path, { percent: p }), p === 100 ? f.name + " is now for everyone." : f.name + " rolled out to " + p + "%."); } });
    });

    var tenantRows = Object.keys(f.tenants || {}).sort().map(function (t) {
      return el("div", { class: "tenant" }, [
        el("span", {}, [el("span", { class: "name", text: t }), el("span", { class: "muted", text: " · " + (f.tenants[t] ? "on" : "off") })]),
        el("button", { type: "button", class: "btn-danger-text", disabled: !allowed, text: "Remove",
          onclick: function () { act(api("PUT", path + "/tenants/" + encodeURIComponent(t), { enabled: null }), "Removed the switch for " + t + "."); } })
      ]);
    });
    var tenantInput = el("input", { id: "tenant-name", class: "input", placeholder: "Tenant", required: true, autocomplete: "off", disabled: !allowed });
    var tenantState = el("select", { id: "tenant-state", class: "select", disabled: !allowed }, [el("option", { value: "off", text: "Off" }), el("option", { value: "on", text: "On" })]);
    var form = el("form", { class: "tenant-form", onsubmit: function (ev) {
      ev.preventDefault();
      var t = tenantInput.value.trim();
      if (!t) return;
      act(api("PUT", path + "/tenants/" + encodeURIComponent(t), { enabled: tenantState.value === "on" }), f.name + " is now " + tenantState.value + " for " + t + ".");
    } }, [
      el("label", { for: "tenant-name", class: "sr-only", text: "Tenant" }), tenantInput,
      el("label", { for: "tenant-state", class: "sr-only", text: "Switch" }), tenantState,
      el("button", { type: "submit", class: "btn btn-sm", disabled: !allowed, text: "Add" })
    ]);

    var circuitText = f.circuit === "open" ? "Open: calls get 503 circuit_open until the cooldown ends, then one probe is let through."
      : f.circuit === "half-open" ? "Half-open: one probe call is being let through. Success closes the circuit."
      : f.circuit === "closed" ? "Closed: calls run normally." : "Circuit breakers are off in this kernel.";

    var ops = cat && cat.ops ? cat.ops.map(function (o) {
      var extra = (o.requires || []).concat(o.policy_requires || []);
      return el("li", { class: "op-line" }, [el("span", { class: "name", text: o.name }),
        el("span", { class: "small muted", text: cap(o.policy_access || o.access) + (extra.length ? " · " + extra.join(", ") : "") })]);
    }) : [];

    fill(box, [
      el("div", { class: "detail-head" }, [
        el("div", { class: "stack-2" }, [el("h2", { text: f.name }), el("span", { class: "small muted", text: (f.version ? f.version + " · " : "") + plural(f.ops, "operation") })]),
        pill(s.text, s.kind)
      ]),
      allowed ? null : el("p", { class: "detail-foot", text: "This token may look but not change " + f.name + ". It needs flags:write." }),
      f.process ? el("div", { class: "detail-sec" }, [el("span", { class: "sec-title", text: "Where it runs" }),
        el("span", { class: "small muted", text: "Features process " + f.process + ", generation " + f.generation + ". If that process restarts, calls to this feature answer 503 until it joins the kernel again. It joins by itself." })]) : null,
      el("div", { class: "detail-sec" }, [el("div", { class: "detail-row" }, [
        el("div", { class: "stack-2" }, [el("span", { class: "sec-title", text: "Global switch" }),
          el("span", { class: "small muted", text: f.enabled ? "On for everyone, except tenant switches." : "Off for everyone, except tenant switches." })]),
        switchButton(f)
      ])]),
      el("div", { class: "detail-sec" }, [
        el("div", { class: "stack-2" }, [el("span", { class: "sec-title", text: "Rollout" }),
          el("span", { class: "small muted", text: f.enabled ? "The same users always land on the same side." : "Switch the feature on to roll it out." })]),
        el("div", { class: "steps", role: "group", "aria-label": "Rollout" }, steps)
      ]),
      el("div", { class: "detail-sec" }, [el("span", { class: "sec-title", text: "Tenant switches" })].concat(tenantRows, [form])),
      el("div", { class: "detail-sec" }, [el("span", { class: "sec-title", text: "Circuit" }), el("span", { class: "small muted", text: circuitText })]),
      limitsPanel(),
      ops.length ? el("div", { class: "detail-sec" }, [
        el("div", { class: "detail-row" }, [el("span", { class: "sec-title", text: "Operations" }), el("a", { href: "#operations", text: "All operations", onclick: function () { state.opQuery = f.name + "."; } })]),
        el("ul", { class: "list stack-6" }, ops)
      ]) : null,
      el("p", { class: "detail-foot" }, ["Every change goes to the audit log under your token's name, ", el("b", { text: state.me ? state.me.name : "" }), "."])
    ]);
  }

  // ---------- operations ----------

  function allOps() {
    var out = [];
    state.catalog.forEach(function (c) { (c.ops || []).forEach(function (o) { out.push({ feature: c.name, op: o }); }); });
    out.sort(function (a, b) { return (a.feature + "." + a.op.name).localeCompare(b.feature + "." + b.op.name); });
    return out;
  }

  function tagsCell(list) {
    if (!list || !list.length) return el("td", { class: "dim", text: "–" });
    return el("td", {}, list.map(function (t) { return el("span", { class: "tag", text: t }); }));
  }

  // opSwitch is the on/off switch of one operation. A kernel before 1.5.0 does
  // not say whether an operation is on, and then there is no switch to show.
  function opSwitch(feature, o) {
    if (typeof o.enabled !== "boolean") return el("span", { class: "dim", text: "–" });
    var allowed = canFlag(feature), label = feature + "." + o.name;
    return el("button", { type: "button", class: "switch", "aria-pressed": String(o.enabled),
      "aria-label": (o.enabled ? "Switch " + label + " off" : "Switch " + label + " on"),
      title: allowed ? null : "This token may not switch " + feature, disabled: !allowed,
      onclick: function () {
        act(api("PUT", "/admin/operations/" + encodeURIComponent(feature) + "/" + encodeURIComponent(o.name), { enabled: !o.enabled }), label + " switched " + (o.enabled ? "off" : "on") + ".");
      } });
  }

  function renderOperations() {
    var ops = allOps();
    if ($("op-search").value !== state.opQuery) $("op-search").value = state.opQuery;
    var q = state.opQuery.trim().toLowerCase();
    var levels = ["all", "public", "user", "admin", "internal"];
    fill($("op-filters"), levels.map(function (l) {
      var n = l === "all" ? ops.length : ops.filter(function (x) { return x.op.access === l; }).length;
      return el("button", { type: "button", "aria-pressed": String(state.opFilter === l), text: (l === "all" ? "All" : cap(l)) + " " + n,
        onclick: function () { state.opFilter = l; renderOperations(); } });
    }));
    var shown = ops.filter(function (x) {
      if (state.opFilter !== "all" && x.op.access !== state.opFilter) return false;
      if (!q) return true;
      var hay = [x.feature + "." + x.op.name].concat(x.op.requires || [], x.op.policy_requires || [], x.op.guards || []).join(" ").toLowerCase();
      return hay.indexOf(q) >= 0;
    });
    $("op-empty").hidden = shown.length > 0;
    var kinds = { public: "off", user: "user", admin: "admin", internal: "internal" };
    fill($("op-rows"), shown.map(function (x) {
      var o = x.op;
      var adds = [];
      if (o.policy_access) adds.push("access " + o.policy_access);
      (o.policy_requires || []).forEach(function (s) { adds.push("+ " + s); });
      var takes = (o.request || []).map(function (f) { return f.name; }).join(", ");
      return el("tr", {}, [
        el("td", {}, [opSwitch(x.feature, o)]),
        el("td", { class: "mono" }, [el("a", { href: "#operations/" + encodeURIComponent(x.feature + "." + o.name) }, [el("span", { class: "dim", text: x.feature + "." }), o.name])]),
        el("td", {}, [pill(cap(o.access), kinds[o.access] || "off")]),
        tagsCell(o.requires),
        tagsCell(o.guards),
        el("td", { class: adds.length ? "adds" : "dim", text: adds.length ? adds.join(", ") : "–" }),
        el("td", { class: takes ? "code-sm muted" : "dim", text: takes || "–" })
      ]);
    }));
  }

  // ---------- one operation ----------

  var HTTP_NAMES = { 200: "OK", 201: "Created", 202: "Accepted", 204: "No content", 400: "Bad request", 401: "Unauthorized", 403: "Forbidden", 404: "Not found", 405: "Method not allowed", 409: "Conflict", 413: "Body too large", 415: "Unsupported type", 422: "Invalid request", 429: "Too many requests", 500: "Server error", 501: "Not implemented", 502: "Bad gateway", 503: "Unavailable", 504: "Timeout" };

  // slots turns cumulative bucket counts into the calls in each slot.
  function slots(le) {
    var bounds = Object.keys(le).filter(function (b) { return b !== "+Inf"; }).map(function (b) { return { b: parseFloat(b), n: le[b] }; }).sort(function (a, c) { return a.b - c.b; });
    var out = [], prev = 0;
    bounds.forEach(function (x) { out.push({ label: x.b < 1 ? Math.round(x.b * 1000) : x.b + " s", unit: x.b < 1, upto: x.b, n: x.n - prev }); prev = x.n; });
    out.push({ label: "> " + (bounds.length ? (bounds[bounds.length - 1].b < 1 ? Math.round(bounds[bounds.length - 1].b * 1000) + " ms" : bounds[bounds.length - 1].b + " s") : ""), upto: Infinity, n: (le["+Inf"] || 0) - prev });
    return out;
  }

  function renderOperation() {
    var name = state.opOpen, dot = name.indexOf("."), feature = name.slice(0, dot), opName = name.slice(dot + 1);
    var cat = state.catalog.filter(function (c) { return c.name === feature; })[0];
    var op = cat && (cat.ops || []).filter(function (o) { return o.name === opName; })[0];
    $("opd-feature").textContent = feature + " › " + opName;
    $("opd-title").textContent = name;
    if (!op) {
      fill($("opd-pills"), [pill("not found", "warn")]);
      fill($("opd-kpis"), []); fill($("opd-hist"), []); fill($("opd-status"), []); fill($("opd-checks"), [el("li", { class: "empty" }, ["This kernel has no operation with that name."])]); fill($("opd-refusals"), []);
      return;
    }
    var f = state.features.filter(function (x) { return x.name === feature; })[0] || {};
    var kinds = { public: "off", user: "user", admin: "admin", internal: "internal" };
    fill($("opd-switch"), [opSwitch(feature, op), op.enabled === false ? pill("operation off: calls get 503 operation_off", "off") : null]);
    fill($("opd-pills"), [pill(cap(op.policy_access || op.access), kinds[op.policy_access || op.access] || "off"), f.enabled === false ? pill("feature off", "off") : pill("feature on", "ok"), f.circuit === "open" ? pill("circuit open", "bad") : f.circuit === "half-open" ? pill("circuit half-open", "warn") : null]);

    var key = feature + "." + opName;
    var req = state.prom && state.prom.req[key], bk = state.prom && state.prom.buckets[key];
    var total = 0, c4 = 0, c5 = 0;
    if (req) Object.keys(req.status).forEach(function (s) { var n = req.status[s], c = parseInt(s, 10); total += n; if (c >= 500) c5 += n; else if (c >= 400) c4 += n; });
    var le = bk ? bk.le : {}, p = function (q) { return quantile(le, q); };
    fill($("opd-kpis"), !state.metricsAllowed ? [kpi("Traffic", "–", "This token lacks the metrics scope.")] : [
      kpi("Calls", fmtInt(total), "since the kernel started"),
      kpi("Server errors", fmtPct(c5, total), fmtInt(c5) + " calls", c5 > 0),
      kpi("Client errors", fmtPct(c4, total), fmtInt(c4) + " calls"),
      kpi("Handler time", [0.5, 0.95, 0.99].map(function (q) { var b = p(q); return b === null ? "–" : b === Infinity ? ">10 s" : String(Math.round(b * 1000)); }).join(" · "), "milliseconds: p50 · p95 · p99")
    ]);

    // histogram
    var box = clear($("opd-hist"));
    var sl = bk ? slots(le) : [], peak = 0;
    sl.forEach(function (x) { peak = Math.max(peak, x.n); });
    if (!sl.length || !peak) { box.appendChild(el("p", { class: "empty", text: state.metricsAllowed ? "No call yet." : "This token lacks the metrics scope." })); }
    else {
      var W = Math.max(320, Math.round(box.clientWidth || 640)), H = 190, L = 6, R = 6, T = 18, B = 36, n = sl.length, gap = 6, bw = (W - L - R - gap * (n - 1)) / n;
      var p95 = p(0.95), p99 = p(0.99);
      var svg = svgEl("svg", { viewBox: "0 0 " + W + " " + H, role: "img", "aria-label": "Calls by handler time. Most calls end within " + fmtLatency(p(0.5)).replace("≤ ", "") + "." });
      sl.forEach(function (x, i) {
        var hgt = x.n ? Math.max(2, (H - T - B) * x.n / peak) : 0, bx = L + i * (bw + gap);
        var cls = x.upto > p99 ? "hist-bad" : x.upto > p95 ? "hist-warn" : "hist-ok";
        svg.appendChild(svgEl("rect", { class: cls, x: bx.toFixed(1), y: (H - B - hgt).toFixed(1), width: bw.toFixed(1), height: hgt.toFixed(1), rx: 3 }));
        if (x.n) { var t1 = svgEl("text", { class: "axis", x: (bx + bw / 2).toFixed(1), y: (H - B - hgt - 5).toFixed(1), "text-anchor": "middle" }); t1.textContent = fmtInt(x.n); svg.appendChild(t1); }
        var t2 = svgEl("text", { class: "axis", x: (bx + bw / 2).toFixed(1), y: H - 18, "text-anchor": "middle" }); t2.textContent = x.upto === Infinity ? x.label : (x.unit ? x.label : x.label); svg.appendChild(t2);
      });
      var un = svgEl("text", { class: "axis", x: W / 2, y: H - 3, "text-anchor": "middle" }); un.textContent = "milliseconds, unless marked s"; svg.appendChild(un);
      box.appendChild(svg);
    }

    // status table
    var codes = req ? Object.keys(req.status).sort() : [];
    fill($("opd-status"), codes.length ? codes.map(function (c) {
      var n = req.status[c], code = parseInt(c, 10), share = total ? 100 * n / total : 0;
      return el("tr", {}, [el("td", {}, [el("span", { class: "mono", text: c }), " ", el("span", { class: "muted", text: HTTP_NAMES[code] || "" })]),
        el("td", { class: "num", text: fmtInt(n) }), el("td", { class: "num" + (code >= 500 ? " bad-text" : ""), text: fmtPct(n, total) }),
        el("td", {}, [meter(Math.max(share, n ? 2 : 0), code >= 500 ? "bad" : code >= 400 ? "dim" : "", true)])]);
    }) : [el("tr", {}, [el("td", { colspan: "4", class: "empty", text: "No call yet." })])]);

    // protections, in the order the kernel runs them
    var adds = (op.policy_requires || []).join(", ");
    fill($("opd-checks"), [
      row("1  Feature", pill(f.enabled === false ? "off" : typeof f.percent === "number" && f.percent < 100 ? "rollout " + f.percent + "%" : "on", f.enabled === false ? "off" : "ok")),
      row("2  Access", pill(cap(op.policy_access || op.access), kinds[op.policy_access || op.access] || "off")),
      row("3  Scopes", el("span", { class: (op.requires || []).length || adds ? "code-sm" : "dim", text: (op.requires || []).concat(op.policy_requires || []).join(", ") || "none" })),
      row("4  Guards", el("span", { class: (op.guards || []).length ? "code-sm" : "dim", text: (op.guards || []).join(", ") || "none" })),
      row("Policy adds", el("span", { class: adds || op.policy_access ? "adds" : "dim", text: adds || op.policy_access ? [op.policy_access ? "access " + op.policy_access : "", adds ? "+ " + adds : ""].filter(Boolean).join(", ") : "nothing" })),
      row("Takes headers", el("span", { class: (op.headers || []).length ? "code-sm" : "dim", text: (op.headers || []).join(", ") || "none" })),
      row("Takes", el("span", { class: (op.request || []).length ? "code-sm muted" : "dim", text: (op.request || []).map(function (x) { return x.name; }).join(", ") || "nothing" }))
    ]);

    renderCallChain(feature, opName);
    renderFailures();

    var ref = (state.audit || []).filter(function (e) { return e.feature === feature && e.outcome !== "ok"; }).slice(0, 6);
    fill($("opd-refusals"), ref.length ? ref.map(function (e) {
      return el("li", {}, [el("span", { class: "small muted mono", text: new Date(e.time).toLocaleTimeString() }), el("span", { class: "small", text: e.action + (e.actor ? " · " + e.actor : "") }), pill(e.outcome, e.outcome === "error" ? "warn" : "bad")]);
    }) : [el("li", { class: "empty" }, ["No refusal for this feature in the audit log."])]);
  }

  // renderCallChain shows who calls this operation and what the feature calls.
  function renderCallChain(feature, opName) {
    var box = $("opd-calls");
    if (!state.calls) { fill(box, [el("li", { class: "empty" }, ["This kernel does not count calls between features (it is older than 1.5.0), or this token cannot read them."])]); return; }
    var edges = state.calls.edges || [];
    var into = edges.filter(function (e) { return e.feature === feature && e.op === opName; });
    var out = edges.filter(function (e) { return e.from === feature; });
    function line(text, e) {
      var bad = e.server_errors > 0;
      return el("li", {}, [el("span", { class: "mono small", text: text }), el("span", { class: "small muted", text: fmtInt(e.calls) + " calls, " + Math.round(e.mean_seconds * 1000) + " ms each" }), bad ? pill(fmtInt(e.server_errors) + " failed", "bad") : null]);
    }
    var rows = [];
    into.forEach(function (e) { rows.push(line("← " + e.from, e)); });
    out.forEach(function (e) { rows.push(line("→ " + e.feature + "." + e.op, e)); });
    fill(box, rows.length ? rows : [el("li", { class: "empty" }, ["No call between features involves this operation yet."])]);
  }

  function renderFailures() {
    var box = $("opd-failures"), f = state.failures;
    if (!f) { fill(box, [el("li", { class: "empty" }, ["This kernel does not keep failed calls (it is older than 1.5.0), or this token cannot read them."])]); return; }
    var list = f.failures || [];
    fill(box, list.length ? list.map(function (x) {
      return el("li", {}, [el("span", { class: "small muted mono", text: new Date(x.time).toLocaleTimeString() }),
        el("span", { class: "small", text: x.status + (x.code ? " " + x.code : "") + " · " + (x.caller === "feature" ? "from " + x.caller_feature : x.caller) + (x.tenant ? " · " + x.tenant : "") + " · " + Math.round(x.duration_ms) + " ms" }),
        x.request_id ? el("span", { class: "small muted mono", text: x.request_id }) : null]);
    }) : [el("li", { class: "empty" }, ["No failed call (status 500 or more) is kept for this operation."])]);
  }

  // ---------- access ----------

  function renderTokens() {
    var box = $("ac-tokens"), list = state.tokens;
    if (!list) { fill(box, [el("div", { class: "card-head" }, [el("div", { class: "stack-2" }, [el("h2", { text: "Admin tokens" }), el("span", { class: "small muted", text: "This token cannot list the admin tokens. It needs the tokens:read scope." })])])]); return; }
    var can = holds("tokens:write");
    fill(box, [
      el("div", { class: "card-head" }, [el("div", { class: "stack-2" }, [el("h2", { text: "Admin tokens" }), el("span", { class: "small muted", text: "From the tokens file. The kernel never shows a token, only its name." })])]),
      el("div", { class: "scroll" }, [el("table", { class: "table" }, [
        el("thead", {}, [el("tr", {}, ["Name", "Scopes", "Last used", "Expires", "From", ""].map(function (h) { return el("th", { text: h }); }))]),
        el("tbody", {}, list.map(function (t) {
          var all = (t.scopes || []).indexOf("*") >= 0;
          return el("tr", {}, [
            el("td", {}, [el("span", { class: "name", text: t.name }), all ? " " : null, all ? pill("all scopes", "bad") : null, t.revoked ? " " : null, t.revoked ? pill("revoked", "off") : null]),
            el("td", { class: "code-sm", text: (t.scopes || []).join(", ") }),
            el("td", { text: fmtWhen(t.last_used) }),
            el("td", { text: t.expires ? new Date(t.expires).toLocaleDateString() : "never" }),
            el("td", { class: "small muted", text: t.last_from || "–" }),
            el("td", {}, [el("button", { type: "button", class: "btn btn-sm", disabled: !can || t.revoked || (state.me && t.name === state.me.name), text: "Revoke",
              onclick: function () { act(api("POST", "/admin/tokens/" + encodeURIComponent(t.name) + "/revoke").then(loadExtra), "Revoked " + t.name + " until the kernel restarts."); } })])
          ]);
        }))
      ])]),
      el("p", { class: "card-foot", text: "A revoke lasts until the kernel restarts. To remove a token for good, remove it from the tokens file. Add an expires date to a token in the file to end it by itself." })
    ]);
  }

  function renderKeys() {
    var box = $("ac-keys"), list = state.keys;
    if (!list) { fill(box, [el("div", { class: "card-head" }, [el("div", { class: "stack-2" }, [el("h2", { text: "API keys" }), el("span", { class: "small muted", text: "This token cannot list the API keys. It needs the keys:read scope." })])])]); return; }
    var can = holds("keys:write");
    fill(box, [
      el("div", { class: "card-head" }, [el("div", { class: "stack-2" }, [el("h2", { text: "API keys" }), el("span", { class: "small muted", text: "The kernel keeps only hashes. A key that was never used can go." })])]),
      list.length ? el("div", { class: "scroll" }, [el("table", { class: "table" }, [
        el("thead", {}, [el("tr", {}, ["Key", "Subject", "Tenant", "Scopes", "Last used", "Requests", ""].map(function (h, i) { return el("th", { class: i === 5 ? "num" : "", text: h }); }))]),
        el("tbody", {}, list.map(function (k) {
          return el("tr", {}, [
            el("td", {}, [el("span", { class: "name", text: k.name }), k.operator ? " " : null, k.operator ? pill("operator", "admin") : null, k.revoked ? " " : null, k.revoked ? pill("revoked", "off") : null]),
            el("td", { text: k.subject }), el("td", { class: k.tenant ? "" : "dim", text: k.tenant || "–" }),
            el("td", { class: "code-sm", text: (k.scopes || []).join(", ") || "–" }),
            el("td", {}, [k.last_used ? fmtWhen(k.last_used) : pill("never used", "warn")]),
            el("td", { class: "num", text: fmtInt(k.requests) }),
            el("td", {}, [el("button", { type: "button", class: "btn btn-sm", disabled: !can || k.revoked, text: "Revoke",
              onclick: function () { act(api("POST", "/admin/keys/" + encodeURIComponent(k.name) + "/revoke").then(loadExtra), "Revoked " + k.name + " until the keys file is read again."); } })])
          ]);
        }))
      ])]) : el("p", { class: "empty", text: "No API keys are loaded." })
    ]);
  }

  function renderAccess() {
    var auth = state.prom ? state.prom.auth : {};
    var names = Object.keys(auth).filter(function (p) { return p; });
    fill($("ac-providers"), names.map(function (p) {
      var a = auth[p], total = a.accepted + a.rejected, share = total ? 100 * a.rejected / total : 0;
      var high = share >= 1;
      return el("tr", {}, [
        el("td", { class: "name", text: p }),
        el("td", { class: "num", text: fmtInt(a.accepted) }),
        el("td", { class: "num" + (high ? " bad-text" : ""), text: fmtInt(a.rejected) }),
        el("td", {}, [el("div", { class: "meter-row" }, [meter(Math.min(100, share * 10), high ? "bad" : "dim", true), el("span", { class: "small muted", text: fmtPct(a.rejected, total) })])])
      ]);
    }));
    var anon = auth[""] ? auth[""].none : 0;
    fill($("ac-note"), [
      !state.metricsAllowed ? "This token lacks the metrics scope, so sign-in counts are hidden."
        : names.length ? fmtInt(anon) + " requests carried no credential and were anonymous. Change providers in the sign-in config, then check it with "
        : "No sign-in config is loaded: every caller is anonymous. Set KERNEL_AUTH_CONFIG and check the file with ",
      state.metricsAllowed ? el("span", { class: "mono", text: "kernelctl auth check" }) : null,
      state.metricsAllowed ? "." : null
    ].map(function (c) { return typeof c === "string" ? document.createTextNode(c) : c; }));

    var scopes = (state.me && state.me.scopes) || [];
    fill($("ac-token"), [
      el("h2", { text: "This admin token" }),
      el("dl", { class: "dl-grid" }, [
        el("dt", { text: "Name" }), el("dd", {}, [el("b", { text: state.me ? state.me.name : "" })]),
        el("dt", { text: "Scopes" }), el("dd", {}, scopes.length ? scopes.map(function (s) { return el("span", { class: "tag", text: s }); }) : [el("span", { class: "dim", text: "none" })])
      ]),
      el("p", { class: "small muted", text: "Your actions are written to the audit log under this name, never the token itself." })
    ]);

    renderTokens();
    renderKeys();
    var p = state.policy;
    var box = $("ac-policy");
    if (!p) { fill(box, [el("p", { class: "empty", text: "The policy could not be read with this token." })]); return; }
    var canReload = holds("policy:write") && !!p.file;
    var rules = Object.keys(p.operations || {}).sort();
    fill(box, [
      el("div", { class: "card-head" }, [
        el("div", { class: "stack-2" }, [el("h2", { text: "Policy file" }),
          el("span", { class: "small muted" }, p.file ? [el("span", { class: "mono", text: p.file }), " · sha256 ", el("span", { class: "mono", text: p.sha256 || "" }), p.loaded_at ? " · loaded " + new Date(p.loaded_at).toLocaleString() : ""]
            : ["No policy file is configured (KERNEL_POLICY_FILE)."])]),
        el("div", { class: "reload" }, [
          el("button", { type: "button", class: "btn", disabled: !canReload, "aria-describedby": canReload ? null : "reload-why", text: "Reload policy",
            onclick: function () { act(api("POST", "/admin/policy/reload"), "Policy reloaded."); } }),
          canReload ? null : el("span", { id: "reload-why", class: "small muted", text: p.file ? "Needs the policy:write scope" : "No policy file to reload" })
        ])
      ]),
      rules.length ? el("div", { class: "scroll" }, [el("table", { class: "table" }, [
        el("thead", {}, [el("tr", {}, [el("th", { text: "Operation" }), el("th", { text: "Raises access to" }), el("th", { text: "Adds scopes" })])]),
        el("tbody", {}, rules.map(function (k) {
          var r = p.operations[k];
          var req = r.requires && r.requires.length ? r.requires.join(", ") : "";
          return el("tr", {}, [el("td", { class: "mono", text: k }), el("td", { class: r.access ? "" : "dim", text: r.access ? cap(r.access) : "–" }),
            el("td", { class: req ? "code-sm" : "dim", text: req || "–" })]);
        }))
      ])]) : (p.file ? el("p", { class: "empty", text: "The policy file has no rules." }) : null),
      el("p", { class: "card-foot", text: "A policy can only make operations stricter. A file with a mistake is refused, and the policy in force stays." })
    ]);
  }

  // ---------- run: processes, runners, workflows, log level, limits ----------

  function fmtDuration(ms) {
    if (!(ms >= 0)) return "–";
    var s = Math.round(ms / 1000);
    return s < 90 ? s + " s" : s < 5400 ? Math.floor(s / 60) + " min " + (s % 60) + " s" : (s / 3600).toFixed(1) + " h";
  }
  var WF_KIND = { running: "user", completed: "ok", failed: "bad", terminated: "off", cancelled: "off", canceled: "off", timed_out: "warn" };

  function renderRun() {
    var f = document.activeElement;
    if (f && f.tagName === "INPUT" && $("view-run").contains(f)) return; // do not rebuild a form while someone types in it
    fill($("run-procs"), state.processes.length ? state.processes.map(function (p) {
      return el("tr", {}, [el("td", { class: "name", text: p.name }), el("td", { class: "small", text: (p.features || []).join(", ") || "–" }), el("td", { text: p.since ? fmtWhen(p.since) : "–" })]);
    }) : [el("tr", {}, [el("td", { colspan: "3", class: "empty", text: "No features process is connected. Features that run inside the kernel need none." })])]);

    var rn = $("run-runners-note");
    rn.hidden = !state.runnersErr && state.runners !== null && state.runners.length > 0;
    rn.textContent = state.runnersErr ? state.runnersErr + " Needs the runners:read scope." : "This kernel has no runner.";
    fill($("run-runners"), (state.runners || []).map(function (r) {
      var kind = r.switched_off ? "off" : r.state === "running" ? "ok" : r.state === "failed" || r.state === "stopped" ? "bad" : "warn";
      return el("tr", {}, [
        el("td", {}, [el("span", { class: "name", text: r.name }), " ", el("span", { class: "name-sub", text: r.feature })]),
        el("td", {}, [pill(r.switched_off ? "switched off" : r.state, kind)]),
        el("td", {}, [pill(r.ready ? "ready" : "not ready", r.ready ? "ok" : "warn")]),
        el("td", { text: r.exclusive ? "exclusive" : "every instance" }),
        el("td", { class: "num" + (r.restarts > 0 ? " bad-text" : ""), text: fmtInt(r.restarts) }),
        el("td", { text: r.last_start ? fmtWhen(r.last_start) : "never" }),
        el("td", { class: r.process ? "name" : "dim", text: r.process || "kernel" })
      ]);
    }));

    var all = state.workflows || [];
    var filters = [["all", "All", function () { return true; }], ["running", "Running", function (w) { return w.status === "running"; }], ["failed", "Failed", function (w) { return w.status === "failed"; }]];
    fill($("run-wf-filters"), filters.map(function (f) {
      return el("button", { type: "button", "aria-pressed": String(state.wfFilter === f[0]), text: f[1] + " " + all.filter(f[2]).length, onclick: function () { state.wfFilter = f[0]; renderRun(); } });
    }));
    var test = filters.filter(function (f) { return f[0] === state.wfFilter; })[0][2];
    var wn = $("run-wf-note");
    var can = holds("workflows:write");
    var msg = state.workflowsErr || (all.length ? "" : "No workflow has run yet.");
    if (!can && !state.workflowsErr) msg += (msg ? " " : "") + "Signal and terminate need the workflows:write scope.";
    wn.hidden = !msg;
    wn.textContent = msg;
    var rows = [];
    all.filter(test).forEach(function (w) {
      var start = w.start ? new Date(w.start).getTime() : 0, end = w.end ? new Date(w.end).getTime() : Date.now();
      var running = w.status === "running";
      var actions = [];
      if (running) {
        actions.push(el("button", { type: "button", class: "btn btn-sm", disabled: !can, text: "Signal", onclick: function () { state.wfSignal = state.wfSignal === w.id ? "" : w.id; state.wfConfirm = ""; renderRun(); } }));
        actions.push(el("button", { type: "button", class: "btn btn-sm" + (state.wfConfirm === w.id ? " btn-danger" : ""), disabled: !can, text: state.wfConfirm === w.id ? "Confirm terminate" : "Terminate",
          onclick: function () {
            if (state.wfConfirm !== w.id) { state.wfConfirm = w.id; state.wfSignal = ""; renderRun(); return; }
            state.wfConfirm = "";
            act(api("POST", "/admin/workflows/" + encodeURIComponent(w.id) + "/terminate", { reason: "terminated from the dashboard by " + (state.me ? state.me.name : "an admin") }).then(loadExtra), "Terminated " + w.id + ".");
          } }));
      }
      rows.push(el("tr", {}, [
        el("td", { class: "name", text: w.id }), el("td", { text: w.name }), el("td", {}, [pill(w.status, WF_KIND[w.status] || "off")]),
        el("td", { text: w.start ? fmtWhen(w.start) : "–" }), el("td", { class: "num", text: start ? fmtDuration(end - start) : "–" }),
        el("td", { class: "small " + (w.error ? "bad-text" : "muted"), text: w.error || w.result || "" }),
        el("td", {}, [el("div", { class: "inline-actions" }, actions)])
      ]));
      if (state.wfSignal === w.id) {
        var nm = el("input", { class: "input", placeholder: "Signal name", required: true, "aria-label": "Signal name" });
        var body = el("input", { class: "input mono", placeholder: "Body (optional, JSON)", "aria-label": "Signal body" });
        rows.push(el("tr", {}, [el("td", { colspan: "7" }, [el("form", { class: "tenant-form", onsubmit: function (ev) {
          ev.preventDefault();
          var name = nm.value.trim(); if (!name) return;
          state.wfSignal = "";
          act(api("POST", "/admin/workflows/" + encodeURIComponent(w.id) + "/signal/" + encodeURIComponent(name), body.value.trim() ? JSON.parse(body.value) : null).then(loadExtra), "Sent " + name + " to " + w.id + ".");
        } }, [nm, body, el("button", { type: "submit", class: "btn btn-sm", text: "Send" }), el("button", { type: "button", class: "btn btn-sm", text: "Cancel", onclick: function () { state.wfSignal = ""; renderRun(); } })])])]));
      }
    });
    fill($("run-wf"), rows);

    renderLogLevel();
    var lim = limitsPanel();
    fill($("run-limits"), lim ? [el("h2", { text: "Limits" })].concat(lim.children[1] ? [lim.children[1], lim.children[2]] : []) : [el("h2", { text: "Limits" }), el("p", { class: "small muted", text: "This token cannot read the limits." })]);
  }

  function renderLogLevel() {
    var can = holds("log:write"), cur = state.logLevel;
    var steps = ["debug", "info", "warn", "error"].map(function (l) {
      return el("button", { type: "button", "aria-pressed": String(cur === l), disabled: !can || cur === null, text: l,
        onclick: function () { act(api("PUT", "/admin/log-level", { level: l }).then(function () { state.logLevel = l; }), "Log level is now " + l + "."); } });
    });
    fill($("run-loglevel"), [
      el("h2", { text: "Log level" }),
      el("p", { class: "small muted", text: cur === null ? "This kernel has no log level to change, or this token cannot read it." : "Changes the kernel log now. A restart goes back to the setting, and the change goes to the audit log." }),
      el("div", { class: "steps", role: "group", "aria-label": "Log level" }, steps),
      cur === "debug" ? el("p", { class: "small", text: "Debug logs can show request details. Set it back to info when you are done." }) : null,
      can ? null : el("p", { class: "small muted", text: "Needs the log:write scope." })
    ]);
  }

  // ---------- system: pools, outbox, limiter, runtime, events, sign-in, tenants ----------

  function sysCard(title, rows, foot) {
    return el("section", { class: "card" }, [el("div", { class: "card-head" }, [el("h2", { text: title })]),
      el("ul", { class: "list list-tight" }, rows), foot ? el("p", { class: "card-foot", text: foot }) : null]);
  }
  function fmtBytes(n) { return n >= 1073741824 ? (n / 1073741824).toFixed(1) + " GiB" : n >= 1048576 ? (n / 1048576).toFixed(0) + " MiB" : fmtInt(n / 1024) + " KiB"; }
  function poolRow(prefix) {
    var used = metricSum(prefix, { state: "acquired" }), total = metricSum(prefix, { state: "total" }), max = metricSum(prefix, { state: "max" });
    if (used === null && total === null) return null;
    var cap_ = max || 0, pct = cap_ ? 100 * (used || 0) / cap_ : 0;
    return row("Connections in use", el("span", { class: "meter-row" }, [meter(pct, pct >= 90 ? "bad" : ""), el("span", { class: "small", text: fmtInt(used || 0) + (cap_ ? " of " + fmtInt(cap_) : "") })]));
  }

  function renderSystem() {
    var allowed = state.metricsAllowed;
    $("sys-nometrics").hidden = allowed;
    var cards = [], info = state.info;
    cards.push(sysCard("Build and config", [
      row("Kernel version", el("span", { class: "mono", text: info && info.version ? info.version : "–" })),
      row("Go version", el("span", { class: "mono", text: info && info.go_version ? info.go_version : "–" })),
      row("Config hash", el("span", { class: "mono", text: info && info.config_hash ? info.config_hash : "–" })),
      row("Config sources", el("span", { class: "small muted", text: info && info.config_sources && info.config_sources.length ? info.config_sources.join(", ") : "none" }))
    ], "Same values as kernelctl info. If the hash changes while the kernel runs, the config on disk is not the one in use."));
    if (allowed) {
      var dbRows = [poolRow("kernel_db_pool_connections")];
      var acq = counterDelta("kernel_db_pool_acquires_total"), wait = counterDelta("kernel_db_pool_acquire_wait_seconds_total");
      if (metric("kernel_db_pool_acquires_total").length) {
        dbRows.push(row("Wait for a connection", el("span", { text: acq ? (1000 * (wait || 0) / acq).toFixed(1) + " ms on average" : "–" })));
        var empty = metricSum("kernel_db_pool_empty_acquires_total");
        dbRows.push(row("Acquires that had to wait", empty > 0 ? pill(fmtInt(empty) + " since start", "warn") : pill("none", "ok")));
      }
      dbRows = dbRows.filter(Boolean);
      if (dbRows.length) cards.push(sysCard("Database pool", dbRows, "A pool with no free connection is the first sign of a slow database."));
      var chRows = [poolRow("kernel_cache_pool_connections")];
      var hits = metricSum("kernel_cache_pool_hits_total"), miss = metricSum("kernel_cache_pool_misses_total"), to = metricSum("kernel_cache_pool_timeouts_total");
      if (hits !== null) {
        chRows.push(row("Free connection found", el("span", { text: fmtPct(hits, hits + (miss || 0)) })));
        chRows.push(row("Timeouts", to > 0 ? pill(fmtInt(to), "bad") : pill("none", "ok")));
      }
      chRows = chRows.filter(Boolean);
      if (chRows.length) cards.push(sysCard("Cache pool", chRows, "This is the pool of connections to the cache, not the share of cache hits."));
      var unsent = metricSum("kernel_outbox_unsent_events"), oldest = 0;
      metric("kernel_outbox_oldest_unsent_seconds").forEach(function (x) { oldest = Math.max(oldest, x.v); });
      var okv = metricSum("kernel_outbox_ok");
      if (unsent !== null || okv !== null) {
        cards.push(sysCard("Outbox", [
          row("Readable", okv === 0 ? pill("failed", "bad") : pill("ok", "ok")),
          row("Waiting", el("b", { text: fmtInt(unsent || 0) })),
          row("Oldest waiting", el("span", { class: oldest > 60 ? "bad-text" : "", text: unsent ? fmtAge(oldest * 1000) : "–" })),
          row("Migrations", el("span", { text: state.storage ? plural((state.storage.migrations || []).length, "file") + " applied" : "–" }))
        ], "Events are saved here until the broker confirms them."));
      }
      var rf = metricSum("kernel_rate_backend_failures_total");
      var rl = state.limits && state.limits.rate_limit;
      cards.push(sysCard("Rate limiter", [
        row("Limit", el("span", { text: rl && rl.per_second ? rl.per_second + " per second, burst " + rl.burst : "none" })),
        row("Shared backend failures", rf > 0 ? pill(fmtInt(rf) + " since start", "bad") : pill("none", "ok"))
      ], "If the shared store fails, the kernel may stop limiting. Any failure also appears in Needs attention."));
      var gor = metricSum("go_goroutines"), heap = metricSum("go_memstats_alloc_bytes");
      if (gor !== null) {
        cards.push(sysCard("Go runtime", [
          row("Goroutines", el("b", { text: fmtInt(gor) })),
          heap !== null ? row("Heap in use", el("b", { text: fmtBytes(heap) })) : null,
          row("Requests in flight", el("b", { text: state.prom.inflight === null ? "–" : fmtInt(state.prom.inflight) }))
        ].filter(Boolean), "A number that only climbs is a leak."));
      }
    }
    fill($("sys-cards"), cards);

    // events by topic
    var topics = {};
    [["kernel_events_published_total", "pub"], ["kernel_events_handled_total", "han"], ["kernel_event_retries_total", "ret"], ["kernel_event_dead_letters_total", "dead"]].forEach(function (m) {
      metric(m[0]).forEach(function (x) { (topics[x.l.topic] = topics[x.l.topic] || {})[m[1]] = x.v; });
    });
    var names = Object.keys(topics).sort();
    $("sys-ev-window").textContent = allowed ? "Counts since the kernel started." : "";
    fill($("sys-events"), names.length ? names.map(function (n) {
      var t = topics[n];
      return el("tr", {}, [el("td", { class: "mono", text: n }), el("td", { class: "num", text: fmtInt(t.pub || 0) }), el("td", { class: "num", text: fmtInt(t.han || 0) }),
        el("td", { class: "num", text: fmtInt(t.ret || 0) }), el("td", { class: "num" + (t.dead > 0 ? " bad-text" : ""), text: fmtInt(t.dead || 0) })]);
    }) : [el("tr", {}, [el("td", { colspan: "5", class: "empty", text: allowed ? "No event has been published yet." : "This token lacks the metrics scope." })])]);

    // sign-in by method
    var auth = state.prom ? state.prom.auth : {};
    var methods = Object.keys(auth).sort(function (a, b) { return a === "" ? 1 : b === "" ? -1 : a < b ? -1 : 1; });
    fill($("sys-auth"), methods.length ? methods.map(function (p) {
      var a = auth[p];
      return el("tr", {}, [el("td", { class: p ? "name" : "muted", text: p || "anonymous" }), el("td", { class: "num", text: p ? fmtInt(a.accepted) : "–" }),
        el("td", { class: "num" + (a.rejected > 0 ? " bad-text" : ""), text: p ? fmtInt(a.rejected) : "–" }), el("td", { class: "num", text: fmtInt(a.none || 0) })]);
    }) : [el("tr", {}, [el("td", { colspan: "4", class: "empty", text: allowed ? "No sign-in config is loaded, so every caller is anonymous." : "This token lacks the metrics scope." })])]);

    // tenant overrides and rollouts
    var rows = [];
    state.features.forEach(function (f) {
      var tn = Object.keys(f.tenants || {}).sort(), pct = rolloutOf(f);
      if (!tn.length && pct >= 100 && f.enabled) return;
      var who = !f.enabled ? "Nobody, except tenants listed" : pct < 100 ? pct + "% of callers" : "Everyone, except tenants listed";
      rows.push(el("tr", {}, [el("td", { class: "name", text: f.name }), el("td", { text: who }),
        el("td", { class: tn.length ? "" : "dim" }, tn.length ? tn.map(function (t) { return pill(t + ": " + (f.tenants[t] ? "on" : "off"), f.tenants[t] ? "ok" : "off"); }) : ["–"])]));
    });
    fill($("sys-tenants"), rows.length ? rows : [el("tr", {}, [el("td", { colspan: "3", class: "empty", text: "Every feature is on for everyone." })])]);
  }

  // ---------- events ----------

  function renderEvents() {
    var ev = state.events;
    if (!ev) { fill($("ev-kpis"), []); fill($("ev-rows"), []); $("ev-note").textContent = "This token cannot read the events (it needs the read scope)."; return; }
    fill($("ev-kpis"), [
      kpi("Waiting in the outbox", fmtInt(ev.waiting), ev.waiting ? "the oldest has waited " + fmtAge(ev.oldest_age_ms) : (ev.durable ? "nothing waits" : "no outbox"), ev.waiting > 0 && ev.oldest_age_ms > 60000),
      kpi("Retries", fmtInt(ev.retries), "failed handler runs since this kernel started"),
      kpi("Dead letters", fmtInt(ev.dead_letters), "moved to a dead-letter topic since this kernel started", ev.dead_letters > 0)
    ]);
    $("ev-mode").textContent = ev.durable ? "Postgres outbox" : "no durable outbox";
    var can = holds("events:write");
    fill($("ev-rows"), (ev.topics || []).map(function (t) {
      return el("tr", {}, [
        el("td", { class: "mono", text: t.topic }),
        el("td", { class: (t.subscribers || []).length ? "" : "dim", text: (t.subscribers || []).join(", ") || "nobody" }),
        el("td", { class: "num" }, [t.waiting ? pill(String(t.waiting), "warn") : "0"]),
        el("td", { class: "num", text: fmtInt(t.retries) }),
        el("td", { class: "num" }, [t.dead_letters ? pill(String(t.dead_letters), "bad") : "0"]),
        el("td", {}, [el("button", { type: "button", class: "btn btn-sm", disabled: !can || !t.dead_letters, text: "Replay dead letters",
          onclick: function () { act(api("POST", "/admin/events/replay", { topic: t.topic }).then(function (r) { toast("Moved " + plural(r.moved, "event") + " back to " + t.topic + "."); }), "Replay finished."); } })])
      ]);
    }));
    if (!(ev.topics || []).length) fill($("ev-rows"), [el("tr", {}, [el("td", { colspan: "6", class: "empty", text: "No topic has had an event or a handler yet." })])]);
    $("ev-note").textContent = "Repair the cause first. A replayed event goes to its handlers again, and each replay is written to the audit log. " + (can ? "" : "Replay needs the events:write scope.");
  }

  // ---------- storage ----------

  function renderStorage() {
    var st = state.storage;
    if (!st) { fill($("st-backends"), []); fill($("st-migrations"), []); $("st-note").textContent = "This token cannot read the storage state."; return; }
    fill($("st-backends"), (st.backends || []).map(function (b) {
      return el("tr", {}, [el("td", { class: "name", text: cap(b.kind) }),
        el("td", {}, [pill(b.healthy ? "Healthy" : "Down", b.healthy ? "ok" : "bad"), b.error ? el("span", { class: "small muted", text: " " + b.error }) : null]),
        el("td", { class: "num", text: openOf(b) ? openOf(b) + (maxOf(b) ? " of " + maxOf(b) : "") : "–" }),
        el("td", { class: "small muted", text: b.detail || "" })]);
    }));
    $("st-note").textContent = st.note || "";
    var ms = st.migrations || [];
    fill($("st-migrations"), ms.length ? ms.map(function (m) {
      return el("tr", {}, [el("td", { class: "name", text: m.feature }), el("td", { class: "mono", text: m.file }),
        el("td", { text: m.applied_at ? new Date(m.applied_at).toLocaleString() : "" }), el("td", { class: "mono", text: (m.checksum || "").slice(0, 12) })]);
    }) : [el("tr", {}, [el("td", { colspan: "4", class: "empty", text: "No feature has SQL migrations." })])]);
  }

  // ---------- audit ----------

  function renderAudit() {
    var filters = [
      { id: "all", label: "All", test: function () { return true; } },
      { id: "changes", label: "Changes", test: function (e) { return e.outcome === "ok"; } },
      { id: "refusals", label: "Refusals", test: function (e) { return e.outcome !== "ok" && e.outcome !== "error"; } },
      { id: "policy", label: "Policy", test: function (e) { return e.action.indexOf("policy") === 0; } },
      { id: "replays", label: "Replays", test: function (e) { return e.action.indexOf("events.replay") === 0; } }
    ];
    var list = state.audit || [];
    fill($("au-filters"), filters.map(function (fl) {
      return el("button", { type: "button", "aria-pressed": String(state.auditFilter === fl.id), text: fl.label + " " + list.filter(fl.test).length,
        onclick: function () { state.auditFilter = fl.id; renderAudit(); } });
    }));
    var test = filters.filter(function (fl) { return fl.id === state.auditFilter; })[0].test;
    var q = state.auditQuery.trim().toLowerCase();
    var shown = list.filter(function (e) { return test(e) && (!q || (e.actor + " " + e.action + " " + (e.feature || "") + " " + e.outcome).toLowerCase().indexOf(q) >= 0); });
    $("au-empty").hidden = shown.length > 0;
    fill($("au-rows"), shown.map(function (e) {
      var kind = e.outcome === "ok" ? "ok" : e.outcome === "error" ? "warn" : "bad";
      var detail = Object.keys(e.detail || {}).sort().map(function (k) { return k + ": " + e.detail[k]; }).join(" · ");
      return el("tr", {}, [el("td", { class: "small", text: new Date(e.time).toLocaleTimeString() }), el("td", { class: e.actor ? "name" : "dim", text: e.actor || "unknown" }),
        el("td", { class: "mono", text: e.action }), el("td", { class: e.feature ? "" : "dim", text: e.feature || "–" }),
        el("td", {}, [pill(e.outcome, kind)]), el("td", { class: "small muted", text: detail }), el("td", { class: "small muted", text: e.remote || "" })]);
    }));
  }

  // ---------- display preferences ----------

  var PREFS_KEY = "kernel-ui-prefs";
  var prefs = { theme: "", density: "" };
  try { prefs = Object.assign(prefs, JSON.parse(localStorage.getItem(PREFS_KEY) || "{}")); } catch (e) { /* defaults */ }
  function applyPrefs() {
    var dark = prefs.theme ? prefs.theme === "dark" : window.matchMedia && window.matchMedia("(prefers-color-scheme: dark)").matches;
    document.documentElement.setAttribute("data-theme", dark ? "dark" : "light");
    document.documentElement.setAttribute("data-density", prefs.density === "compact" ? "compact" : "comfortable");
    $("pref-theme").setAttribute("aria-pressed", String(dark));
    $("pref-theme").textContent = dark ? "Light mode" : "Dark mode";
    $("pref-density").setAttribute("aria-pressed", String(prefs.density === "compact"));
    $("pref-density").textContent = prefs.density === "compact" ? "Comfortable rows" : "Compact rows";
    try { localStorage.setItem(PREFS_KEY, JSON.stringify(prefs)); } catch (e) { /* private mode */ }
    if (!$("app").hidden && state.view === "overview") renderTraffic();
  }
  function toggleTheme() { prefs.theme = document.documentElement.getAttribute("data-theme") === "dark" ? "light" : "dark"; applyPrefs(); }
  function toggleDensity() { prefs.density = prefs.density === "compact" ? "" : "compact"; applyPrefs(); }

  // ---------- command palette (Ctrl K or Cmd K) ----------

  var PAGES = [["overview", "Overview", "o"], ["features", "Features", "f"], ["operations", "Operations", "x"], ["run", "Processes, runners and workflows", "r"], ["events", "Events", "e"],
    ["storage", "Storage", "s"], ["system", "System", "y"], ["access", "Access", "a"], ["audit", "Audit", "u"]];
  var pal = { open: false, items: [], at: 0 };

  function paletteItems() {
    var items = [];
    PAGES.forEach(function (p) { items.push({ kind: "Page", text: "Go to " + p[1], run: function () { location.hash = "#" + p[0]; } }); });
    state.features.forEach(function (f) {
      items.push({ kind: "Feature", text: "Open feature " + f.name, run: function () { state.selected = f.name; location.hash = "#features"; render(); } });
      if (canFlag(f.name)) items.push({ kind: "Action", text: "Switch " + f.name + (f.enabled ? " off" : " on"),
        run: function () { act(api("PUT", "/admin/features/" + encodeURIComponent(f.name), { enabled: !f.enabled }), f.name + " switched " + (f.enabled ? "off" : "on") + "."); } });
    });
    allOps().forEach(function (x) {
      items.push({ kind: "Operation", text: x.feature + "." + x.op.name, run: function () { state.opQuery = x.feature + "." + x.op.name; location.hash = "#operations"; render(); } });
    });
    items.push({ kind: "Action", text: "Refresh now", run: function () { load(); } });
    items.push({ kind: "Action", text: state.paused ? "Resume live updates" : "Pause live updates", run: function () { $("pause").click(); } });
    items.push({ kind: "Action", text: "Switch dark or light mode", run: toggleTheme });
    items.push({ kind: "Action", text: "Switch compact or comfortable rows", run: toggleDensity });
    items.push({ kind: "Action", text: "Disconnect", run: function () { disconnect(""); } });
    return items;
  }

  function paletteRender() {
    var q = $("palette-q").value.trim().toLowerCase().split(/\s+/).filter(Boolean);
    pal.items = paletteItems().filter(function (it) { var t = (it.kind + " " + it.text).toLowerCase(); return q.every(function (w) { return t.indexOf(w) >= 0; }); }).slice(0, 30);
    if (pal.at >= pal.items.length) pal.at = Math.max(0, pal.items.length - 1);
    var list = $("palette-list");
    fill(list, pal.items.length ? pal.items.map(function (it, i) {
      return el("li", { role: "option", id: "pal-" + i, "aria-selected": String(i === pal.at), onclick: function () { paletteRun(it); }, onmousemove: function () { if (pal.at !== i) { pal.at = i; paletteMark(); } } },
        [el("span", { text: it.text }), el("span", { class: "palette-kind", text: it.kind })]);
    }) : [el("li", { class: "empty", role: "option", "aria-selected": "false", text: "Nothing matches." })]);
    $("palette-q").setAttribute("aria-activedescendant", pal.items.length ? "pal-" + pal.at : "");
  }
  function paletteMark() {
    Array.prototype.forEach.call($("palette-list").children, function (li, i) { li.setAttribute("aria-selected", String(i === pal.at)); });
    $("palette-q").setAttribute("aria-activedescendant", "pal-" + pal.at);
    var cur = $("pal-" + pal.at); if (cur && cur.scrollIntoView) cur.scrollIntoView({ block: "nearest" });
  }
  function paletteOpen() {
    if ($("app").hidden) return;
    pal.open = true; pal.at = 0;
    $("palette-back").hidden = false;
    $("palette-q").value = "";
    paletteRender();
    $("palette-q").focus();
  }
  var paletteReturn = null;
  function paletteClose() { pal.open = false; $("palette-back").hidden = true; if (paletteReturn && paletteReturn.focus) paletteReturn.focus(); }
  function paletteRun(it) { paletteClose(); it.run(); }

  var goPending = 0;
  document.addEventListener("keydown", function (ev) {
    var tag = (ev.target && ev.target.tagName) || "";
    var typing = tag === "INPUT" || tag === "TEXTAREA" || tag === "SELECT" || (ev.target && ev.target.isContentEditable);
    if ((ev.ctrlKey || ev.metaKey) && ev.key.toLowerCase() === "k") {
      ev.preventDefault();
      if (pal.open) paletteClose(); else { paletteReturn = document.activeElement; paletteOpen(); }
      return;
    }
    if (pal.open) {
      if (ev.key === "Escape") { ev.preventDefault(); paletteClose(); }
      else if (ev.key === "ArrowDown") { ev.preventDefault(); pal.at = Math.min(pal.items.length - 1, pal.at + 1); paletteMark(); }
      else if (ev.key === "ArrowUp") { ev.preventDefault(); pal.at = Math.max(0, pal.at - 1); paletteMark(); }
      else if (ev.key === "Enter") { ev.preventDefault(); if (pal.items[pal.at]) paletteRun(pal.items[pal.at]); }
      else if (ev.key === "Tab") { ev.preventDefault(); }
      return;
    }
    if (typing || ev.ctrlKey || ev.metaKey || ev.altKey || $("app").hidden) return;
    if (goPending && Date.now() - goPending < 1200) {
      goPending = 0;
      var page = PAGES.filter(function (p) { return p[2] === ev.key; })[0];
      if (page) { ev.preventDefault(); location.hash = "#" + page[0]; }
      return;
    }
    goPending = 0;
    if (ev.key === "g") goPending = Date.now();
    else if (ev.key === "/") { ev.preventDefault(); paletteReturn = document.activeElement; paletteOpen(); }
  });
  $("palette-q").addEventListener("input", function () { pal.at = 0; paletteRender(); });
  $("palette-back").addEventListener("mousedown", function (ev) { if (ev.target === $("palette-back")) paletteClose(); });
  $("open-palette").addEventListener("click", function () { paletteReturn = document.activeElement; paletteOpen(); });
  $("pref-theme").addEventListener("click", toggleTheme);
  $("pref-density").addEventListener("click", toggleDensity);
  if (/Mac|iPhone|iPad/.test(navigator.platform || "")) { var kb = document.querySelector("#open-palette kbd"); if (kb) kb.textContent = "⌘ K"; }
  window.addEventListener("pageshow", applyPrefs);

  // ---------- connect, navigation ----------

  function showApp(on) { $("connect").hidden = on; $("app").hidden = !on; }

  function connect() {
    return api("GET", "/admin/whoami").then(function (me) {
      state.me = me;
      showApp(true);
      return load().then(function () { schedule(FIRST_FOLLOW_UP_MS); });
    });
  }

  function disconnect(msg) {
    clearTimeout(state.timer);
    state.token = ""; state.me = null; state.prom = null; state.prev = null;
    try { sessionStorage.removeItem("kernel-admin-token"); sessionStorage.removeItem(HISTORY_KEY); } catch (e) { /* ignore */ }
    state.history = [];
    showApp(false);
    var err = $("login-error");
    err.textContent = msg || "";
    err.hidden = !msg;
    $("token").focus();
  }

  function route() {
    var v = (location.hash || "").replace("#", "");
    state.opOpen = "";
    if (v.indexOf("operations/") === 0) { state.opOpen = decodeURIComponent(v.slice("operations/".length)); v = "operation"; }
    state.view = VIEWS.indexOf(v) >= 0 ? v : "overview";
    if (!$("app").hidden) { render(); window.scrollTo(0, 0); loadExtra(); }
  }

  $("login").addEventListener("submit", function (ev) {
    ev.preventDefault();
    state.token = $("token").value.trim();
    $("token").value = "";
    if (!state.token) return;
    connect().then(function () {
      try { sessionStorage.setItem("kernel-admin-token", state.token); } catch (e) { /* private mode: memory only */ }
      $("login-error").hidden = true;
    }).catch(function (e) { disconnect(e.status === 401 ? "That token was not accepted." : e.message); });
  });
  $("logout").addEventListener("click", function () { disconnect(""); });
  $("ov-chart-feature").addEventListener("change", function (ev) { state.chartFeature = ev.target.value; renderTraffic(); });
  $("refresh-top").addEventListener("click", function () { load(); });
  $("pause").addEventListener("click", function () {
    state.paused = !state.paused;
    $("pause").textContent = state.paused ? "Resume" : "Pause";
    $("pause").setAttribute("aria-pressed", String(state.paused));
    if (!state.paused) load();
    render();
  });
  $("feat-search").addEventListener("input", function (ev) { state.featureQuery = ev.target.value; renderFeatures(); });
  $("op-search").addEventListener("input", function (ev) { state.opQuery = ev.target.value; renderOperations(); });
  $("au-search").addEventListener("input", function (ev) { state.auditQuery = ev.target.value; renderAudit(); });
  $("au-export").addEventListener("click", function () {
    api("GET", "/admin/audit?limit=1000&format=jsonl", null, true).then(function (text) {
      var a = document.createElement("a");
      a.href = URL.createObjectURL(new Blob([text], { type: "application/x-ndjson" }));
      a.download = "kernel-audit.jsonl";
      document.body.appendChild(a); a.click(); a.remove();
    }).catch(function (e) { toast(e.message, true); });
  });
  ["click", "keydown", "pointerdown"].forEach(function (n) { document.addEventListener(n, function () { state.lastActive = Date.now(); }, true); });
  setInterval(function () {
    if (!$("app").hidden && Date.now() - state.lastActive > IDLE_MS) disconnect("The page forgot the token after 15 minutes without use.");
  }, 30000);
  window.addEventListener("hashchange", route);
  document.addEventListener("visibilitychange", function () { if (document.visibilityState === "visible" && !$("app").hidden) load(); });

  applyPrefs();
  loadHistory();
  route();
  if (state.token) connect().catch(function () { disconnect("Sign in again: the saved token was not accepted."); });
})();
