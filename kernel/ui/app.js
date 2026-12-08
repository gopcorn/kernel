// kernel/ui/app.js: the admin dashboard.
//
// It talks only to this kernel's admin API with the token the person pastes.
// Server data is always set as text (textContent), never parsed as HTML.
// Rates come from the difference between two reads of /metrics, so the first
// numbers appear on the second refresh.
(function () {
  "use strict";

  var REFRESH_MS = 10000;
  var FIRST_FOLLOW_UP_MS = 4000;
  var MIN_WINDOW_MS = 3000; // the shortest window a rate is measured over
  var $ = function (id) { return document.getElementById(id); };

  var state = {
    token: "",
    me: null,              // {name, scopes}
    features: [],          // GET /admin/features
    catalog: [],           // GET /admin/catalog
    policy: null,          // GET /admin/policy
    ready: null,           // GET /readyz
    prom: null, promAt: 0, // the last parsed /metrics
    prev: null, prevAt: 0, // the one before, for rates
    metricsAllowed: true,
    updatedAt: 0,
    view: "overview",
    selected: "",
    featureFilter: "all", featureQuery: "",
    opFilter: "all", opQuery: "",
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
      readyReq, metricsReq
    ]).then(function (res) {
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
      }
      state.updatedAt = Date.now();
      if (!state.selected || !state.features.some(function (f) { return f.name === state.selected; })) {
        var first = state.features.filter(needsAttention)[0] || state.features[0];
        state.selected = first ? first.name : "";
      }
      render();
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
    ["overview", "features", "operations", "access"].forEach(function (v) { $("view-" + v).hidden = v !== state.view; });
    if (state.view === "overview") renderOverview();
    if (state.view === "features") renderFeatures();
    if (state.view === "operations") renderOperations();
    if (state.view === "access") renderAccess();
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
        kpi("In flight", state.prom && state.prom.inflight !== null ? fmtInt(state.prom.inflight) : "–", "requests running now")
      ];
    }
    fill($("ov-kpis"), kpis);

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

    var auth = state.prom ? state.prom.auth : {};
    var names = Object.keys(auth).filter(function (p) { return p; });
    var rows = names.map(function (p) {
      return el("li", {}, [el("span", { class: "name", text: p }),
        el("span", { class: "small muted", text: fmtInt(auth[p].accepted) + " ok · " + fmtInt(auth[p].rejected) + " rejected" })]);
    });
    if (auth[""]) rows.push(el("li", {}, [el("span", { class: "muted", text: "anonymous" }), el("span", { class: "small muted", text: fmtInt(auth[""].none) + " requests" })]));
    fill($("ov-signin"), rows.length ? rows : [el("li", { class: "empty" }, [state.metricsAllowed ? "No sign-in config: every caller is anonymous." : "This token lacks the metrics scope."])]);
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
        el("td", {}, [circuit])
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
    state.view = ["overview", "features", "operations", "access"].indexOf(v) >= 0 ? v : "overview";
    if (!$("app").hidden) { render(); window.scrollTo(0, 0); }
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
  window.addEventListener("hashchange", route);
  document.addEventListener("visibilitychange", function () { if (document.visibilityState === "visible" && !$("app").hidden) load(); });

  route();
  if (state.token) connect().catch(function () { disconnect("Sign in again: the saved token was not accepted."); });
})();
