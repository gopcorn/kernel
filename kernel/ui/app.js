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
  var VIEWS = ["overview", "features", "operations", "events", "storage", "access", "audit"];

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
    var out = { req: {}, buckets: {}, inflight: null, auth: {} };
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

  // recordHistory adds one point to the traffic graph from the last window.
  // The points live in this page only: a reload starts a new graph.
  var HISTORY_MAX = 720; // one hour at one read every 5 s, more than enough for 10 s reads
  function recordHistory(now) {
    var w = windowStats(null);
    if (!w || w.rate === null) return;
    var last = state.history[state.history.length - 1];
    if (last && now - last.t < MIN_WINDOW_MS) return;
    state.history.push({ t: now, rate: w.rate, err: w.secs > 0 ? w.c5 / w.secs : 0, p95: w.p95 });
    if (state.history.length > HISTORY_MAX) state.history.shift();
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

  function renderTraffic() {
    var card = $("ov-traffic"), box = $("ov-chart"), read = $("ov-chart-read");
    var h = state.history;
    card.hidden = !state.metricsAllowed;
    if (!state.metricsAllowed) return;
    clear(box);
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
    var cursor = svgEl("line", { class: "cursor", y1: T, y2: H - B, visibility: "hidden" });
    var dReq = svgEl("circle", { class: "dot-req", r: 4, visibility: "hidden" });
    var dErr = svgEl("circle", { class: "dot-err", r: 4, visibility: "hidden" });
    [cursor, dReq, dErr].forEach(function (n) { svg.appendChild(n); });
    var values = function (p) {
      return fmtRate(p.rate) + " requests/s, " + fmtRate(p.err) + " errors/s" + (p.p95 !== null ? ", p95 " + fmtLatency(p.p95) : "");
    };
    var summary = function (p) { return fmtClock(p.t) + ": " + values(p); };
    var last = h[h.length - 1];
    read.textContent = "Last " + fmtSpan(span) + ". Now: " + values(last) + ". Point at the graph to read one moment.";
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
      read.textContent = "Last " + fmtSpan(span) + ". Now: " + values(last) + ". Point at the graph to read one moment.";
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
  function optional(path) { return api("GET", path).catch(function () { return null; }); }

  // loadExtra reads what only some views need.
  function loadExtra() {
    var jobs = [];
    if (state.view === "audit") jobs.push(api("GET", "/admin/audit?limit=500").then(function (a) { state.audit = a; }).catch(function () { state.audit = null; }));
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
      optional("/admin/security"), optional("/admin/events"), optional("/admin/storage"), optional("/admin/limits"), optional("/admin/processes")
    ]).then(function (res) {
      state.security = res[5]; state.events = res[6]; state.storage = res[7]; state.limits = res[8]; state.processes = res[9] || [];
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
      if (document.visibilityState === "visible" && !$("app").hidden) load().then(function () { schedule(REFRESH_MS); });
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
    Array.prototype.forEach.call(document.querySelectorAll("#nav a"), function (a) {
      if (a.getAttribute("data-view") === state.view) a.setAttribute("aria-current", "page");
      else a.removeAttribute("aria-current");
    });
    $("enc-chip").hidden = !isRemotePlainHTTP();
    VIEWS.forEach(function (v) { $("view-" + v).hidden = v !== state.view; });
    if (state.view === "overview") renderOverview();
    if (state.view === "features") renderFeatures();
    if (state.view === "operations") renderOperations();
    if (state.view === "access") renderAccess();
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

  function renderOverview() {
    var r = state.ready || {};
    var ok = r.status === "ready";
    fill($("ov-status"), [
      el("span", { class: ok ? "status-ok" : "status-bad" }, [el("span", { class: "dot" }), ok ? "Ready" : "Not ready (" + (r.status || "unknown") + ")"]),
      el("span", { text: plural(state.features.length, "feature") + " loaded" })
    ]);
    $("ov-updated").textContent = "Updated " + new Date(state.updatedAt).toLocaleTimeString();

    var w = windowStats(null);
    var kpis;
    if (!state.metricsAllowed) {
      kpis = [kpi("Traffic", "–", "This token lacks the metrics scope.")];
    } else {
      kpis = [
        kpi("Requests per second", w && w.rate !== null ? fmtRate(w.rate) : "–", w && w.rate !== null ? windowLabel() : "measuring, back in a few seconds"),
        kpi("Server errors (5xx)", w ? fmtPct(w.c5, w.total) : "–", windowLabel(), w && w.c5 > 0),
        kpi("p95 latency", w ? fmtLatency(w.p95) : "–", "handler time, " + windowLabel()),
        state.events && (state.events.durable || state.events.waiting > 0)
          ? kpi("Events waiting", fmtInt(state.events.waiting), state.events.waiting ? "in the outbox, the oldest " + fmtAge(state.events.oldest_age_ms) : "in the outbox", state.events.waiting > 0 && state.events.oldest_age_ms > 60000)
          : kpi("In flight", state.prom && state.prom.inflight !== null ? fmtInt(state.prom.inflight) : "–", "requests running now")
      ];
    }
    fill($("ov-kpis"), kpis);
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
      var s = featureState(f), fw = windowStats(f.name);
      return el("tr", {}, [
        el("td", {}, [el("span", { class: "name", text: f.name }), f.version ? " " : null, f.version ? el("span", { class: "name-sub", text: f.version }) : null]),
        el("td", {}, [pill(s.text, s.kind)]),
        el("td", { class: f.process ? "" : "dim", text: f.process ? "features process" : "kernel" }),
        el("td", { class: "num", text: fw && fw.rate !== null ? fmtRate(fw.rate) : "–" }),
        el("td", { class: "num" + (fw && fw.c5 > 0 ? " bad-text" : ""), text: fw ? fmtPct(fw.c5, fw.total) : "–" }),
        el("td", { class: "num", text: fw ? fmtLatency(fw.p95) : "–" })
      ]);
    }));

    $("ov-resp-window").textContent = state.metricsAllowed ? windowLabel() : "";
    var bars = $("ov-resp-bar").children;
    var total = w ? w.total : 0;
    [w ? w.c2 : 0, w ? w.c4 : 0, w ? w.c5 : 0].forEach(function (n, i) { bars[i].style.width = (total ? 100 * n / total : 0) + "%"; });
    fill($("ov-resp"), [["2xx", w ? w.c2 : 0, false], ["4xx", w ? w.c4 : 0, false], ["5xx", w ? w.c5 : 0, true]].map(function (row) {
      return el("div", {}, [el("dt", { text: row[0] }), el("dd", { class: row[2] && row[1] > 0 ? "bad-text" : "", text: total ? fmtPct(row[1], total) : "–" })]);
    }));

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
      return row(cap(b.kind) + (b.open ? " · " + b.open + (b.max ? " of " + b.max : "") + " connections" : ""), pill(b.healthy ? "Healthy" : "Down", b.healthy ? "ok" : "bad"));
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
        el("td", { class: "mono" }, [el("span", { class: "dim", text: x.feature + "." }), o.name]),
        el("td", {}, [pill(cap(o.access), kinds[o.access] || "off")]),
        tagsCell(o.requires),
        tagsCell(o.guards),
        el("td", { class: adds.length ? "adds" : "dim", text: adds.length ? adds.join(", ") : "–" }),
        el("td", { class: takes ? "code-sm muted" : "dim", text: takes || "–" })
      ]);
    }));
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
        el("td", { class: "num", text: b.open ? b.open + (b.max ? " of " + b.max : "") : "–" }),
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
    try { sessionStorage.removeItem("kernel-admin-token"); } catch (e) { /* ignore */ }
    showApp(false);
    var err = $("login-error");
    err.textContent = msg || "";
    err.hidden = !msg;
    $("token").focus();
  }

  function route() {
    var v = (location.hash || "").replace("#", "");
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
  $("refresh").addEventListener("click", function () { load(); });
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

  route();
  if (state.token) connect().catch(function () { disconnect("Sign in again: the saved token was not accepted."); });
})();
