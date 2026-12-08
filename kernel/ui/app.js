// The kernel admin page. It only builds elements with textContent: nothing from
// the server is ever parsed as HTML.
(function () {
  "use strict";
  var $ = function (id) { return document.getElementById(id); };
  var token = "";
  try { token = sessionStorage.getItem("kernel-admin-token") || ""; } catch (e) { token = ""; }

  function el(tag, props, children) {
    var n = document.createElement(tag);
    Object.keys(props || {}).forEach(function (k) {
      if (k === "text") n.textContent = props[k];
      else if (k === "class") n.className = props[k];
      else if (k.slice(0, 2) === "on") n.addEventListener(k.slice(2), props[k]);
      else n.setAttribute(k, props[k]);
    });
    (children || []).forEach(function (c) { if (c) n.appendChild(c); });
    return n;
  }

  function say(msg, isError) {
    var s = $("status");
    s.textContent = msg;
    s.className = isError ? "error" : "";
  }

  function api(method, path, body) {
    return fetch(path, {
      method: method,
      headers: Object.assign({ "Authorization": "Bearer " + token }, body ? { "Content-Type": "application/json" } : {}),
      body: body ? JSON.stringify(body) : undefined,
      cache: "no-store"
    }).then(function (res) {
      return res.text().then(function (text) {
        var data = null;
        try { data = text ? JSON.parse(text) : null; } catch (e) { data = null; }
        if (!res.ok) {
          var msg = (data && data.error) || ("HTTP " + res.status);
          if (res.status === 401) msg = "That token was not accepted.";
          if (res.status === 403) msg = "That token may not do this (missing scope).";
          throw new Error(msg);
        }
        return data;
      });
    });
  }

  function state(f) {
    if (f.circuit === "open" || f.circuit === "half-open") return el("span", { class: "badge warn", text: "circuit " + f.circuit });
    if (!f.enabled) return el("span", { class: "badge off", text: "off" });
    if (typeof f.percent === "number") return el("span", { class: "badge warn", text: f.percent + "% rollout" });
    return el("span", { class: "badge on", text: "on" });
  }

  function guard(promise, done) {
    promise.then(function () { say(done || "Saved."); return refresh(); })
      .catch(function (e) { say(e.message, true); });
  }

  function tenants(f) {
    var box = el("div");
    Object.keys(f.tenants || {}).sort().forEach(function (t) {
      var chip = el("span", { class: "chip" }, [
        el("span", { text: t + ": " + (f.tenants[t] ? "on" : "off") }),
        el("button", {
          type: "button", title: "Remove this tenant's override", "aria-label": "Remove override for " + t, text: "×",
          onclick: function () { guard(api("PUT", "/admin/features/" + encodeURIComponent(f.name) + "/tenants/" + encodeURIComponent(t), { enabled: null })); }
        })
      ]);
      box.appendChild(el("div", { class: "row" }, [chip]));
    });
    var name = el("input", { class: "small", placeholder: "tenant", "aria-label": "Tenant name" });
    var mode = el("select", { "aria-label": "Tenant switch" }, [el("option", { value: "true", text: "on" }), el("option", { value: "false", text: "off" })]);
    var add = el("button", {
      type: "button", text: "Set",
      onclick: function () {
        if (!name.value.trim()) { say("Enter a tenant name.", true); return; }
        guard(api("PUT", "/admin/features/" + encodeURIComponent(f.name) + "/tenants/" + encodeURIComponent(name.value.trim()), { enabled: mode.value === "true" }));
      }
    });
    box.appendChild(el("div", { class: "row" }, [name, mode, add]));
    return box;
  }

  function rollout(f) {
    var input = el("input", { type: "number", min: "0", max: "100", value: typeof f.percent === "number" ? String(f.percent) : "100", "aria-label": "Rollout percent for " + f.name });
    return el("div", { class: "row" }, [
      input, el("span", { text: "%" }),
      el("button", {
        type: "button", text: "Apply",
        onclick: function () {
          var n = parseInt(input.value, 10);
          if (isNaN(n) || n < 0 || n > 100) { say("Percent must be between 0 and 100.", true); return; }
          guard(api("PUT", "/admin/features/" + encodeURIComponent(f.name), { percent: n }));
        }
      })
    ]);
  }

  function ops(f, catalog) {
    var c = (catalog || []).filter(function (x) { return x.name === f.name; })[0];
    if (!c || !c.ops || !c.ops.length) return el("span", { class: "hint", text: String(f.ops) });
    var ul = el("ul");
    c.ops.forEach(function (o) {
      var fields = (o.request || []).map(function (x) { return x.name + ": " + x.type; }).join(", ");
      var needs = (o.requires || []).join(", ");
      var guards = (o.guards || []).join(", ");
      ul.appendChild(el("li", {}, [el("code", { text: o.name }), el("span", { text: " (" + o.access + (needs ? ", needs " + needs : "") + (guards ? ", guarded by " + guards : "") + ")" + (fields ? " takes " + fields : "") })]));
    });
    return el("details", {}, [el("summary", { text: c.ops.length + " operation" + (c.ops.length === 1 ? "" : "s") }), ul]);
  }

  function render(features, catalog) {
    var body = document.querySelector("#features tbody");
    body.textContent = "";
    features.forEach(function (f) {
      var name = el("td", {}, [el("strong", { text: f.name }), f.version ? el("span", { class: "hint", text: "  v" + f.version }) : null]);
      var global = el("td", {}, [el("button", {
        type: "button", class: f.enabled ? "" : "primary", text: f.enabled ? "Turn off" : "Turn on",
        onclick: function () { guard(api("PUT", "/admin/features/" + encodeURIComponent(f.name), { enabled: !f.enabled })); }
      })]);
      body.appendChild(el("tr", {}, [name, el("td", {}, [state(f)]), global, el("td", {}, [rollout(f)]), el("td", {}, [tenants(f)]), el("td", {}, [ops(f, catalog)])]));
    });
    $("features-section").hidden = false;
  }

  function refresh() {
    return api("GET", "/admin/features").then(function (features) {
      // The catalog needs the "read" scope too, but a failure there must not hide the table.
      return api("GET", "/admin/catalog").catch(function () { return []; }).then(function (catalog) {
        render(features, catalog);
        say(features.length + " feature" + (features.length === 1 ? "" : "s") + ".");
        $("logout").hidden = false;
      });
    }).catch(function (e) {
      $("features-section").hidden = true;
      say(e.message, true);
    });
  }

  $("login").addEventListener("submit", function (ev) {
    ev.preventDefault();
    token = $("token").value.trim();
    $("token").value = "";
    try { sessionStorage.setItem("kernel-admin-token", token); } catch (e) { /* private mode: keep it in memory only */ }
    refresh();
  });
  $("logout").addEventListener("click", function () {
    token = "";
    try { sessionStorage.removeItem("kernel-admin-token"); } catch (e) { /* nothing to forget */ }
    $("features-section").hidden = true;
    $("logout").hidden = true;
    say("Token forgotten.");
  });

  if (token) refresh(); else say("Paste an admin token to begin. It stays in this tab only.");
})();
