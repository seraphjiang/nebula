// Classic script on purpose: the import map must exist before the first module is loaded.
// 1. fetch /v1/boot  2. install the import map (@nebula/sdk, preact, the @nebula/ui kit, plus one @ext/<id> per enabled extension)  3. load the app.
(function () {
  "use strict";
  // Hardening, before any extension code can run (docs/ISOLATION.md). Extensions share this realm: freezing the
  // built-ins stops prototype pollution and monkey patching of what the shell relies on; locking attachShadow and
  // fetch stops an extension from capturing other extensions' shadow roots or intercepting the shell's API calls.
  // Anything that assigns to a built-in (a polyfill) fails loudly instead of silently changing the shell.
  try {
    var G = typeof globalThis !== "undefined" ? globalThis : window;
    // "Override mistake" repair (as in SES): frozen prototype properties are read only, which would make ordinary code
    // such as `vnode.constructor = undefined` (Preact) or `obj.toString = f` throw on plain objects. Turn the
    // prototype's own data properties into accessors whose setter defines the property on the receiver instead.
    // Assigning to the prototype itself still throws.
    ["Object", "Function", "Array", "Error", "TypeError", "RangeError"].forEach(function (n) {
      var proto = G[n].prototype;
      Object.getOwnPropertyNames(proto).forEach(function (k) {
        var d = Object.getOwnPropertyDescriptor(proto, k);
        if (!d || !("value" in d) || !d.configurable || k === "length" || k === "prototype") return;
        // Function.prototype.name is not an inherited default anyone assigns; Error.prototype.name must stay assignable
        // (`this.name = "ApiError"` in an Error subclass throws on a frozen read-only property otherwise).
        if (k === "name" && proto === Function.prototype) return;
        var v = d.value;
        Object.defineProperty(proto, k, {
          get: function () { return v; },
          set: function (x) {
            if (this === proto) throw new TypeError("Cannot assign to read only property '" + k + "' of a built-in prototype");
            Object.defineProperty(this, k, { value: x, writable: true, enumerable: true, configurable: true });
          },
          enumerable: false, configurable: false,
        });
      });
    });
    ["Object", "Function", "Array", "String", "Number", "Boolean", "Symbol", "BigInt", "Promise", "Map", "Set", "WeakMap", "WeakSet",
      "RegExp", "Date", "Error", "TypeError", "RangeError", "JSON", "Math", "Reflect", "Proxy"].forEach(function (n) {
      var c = G[n];
      if (!c) return;
      if (c.prototype) Object.freeze(c.prototype);
      Object.freeze(c);
    });
    [Object.getPrototypeOf(Int8Array), Object.getPrototypeOf(Object.getPrototypeOf((function* () {})())), Object.getPrototypeOf(async function () {})]
      .forEach(function (o) { if (o) Object.freeze(o.prototype || o); });
    var lock = function (obj, key) {
      var d = Object.getOwnPropertyDescriptor(obj, key);
      if (d && d.configurable) Object.defineProperty(obj, key, { value: d.value, writable: false, configurable: false, enumerable: d.enumerable });
    };
    lock(Element.prototype, "attachShadow");
    lock(window, "fetch");
    // R39-01: accessors need their own lock (lock() only handles data properties)
    [[Navigator.prototype, "userActivation"]].forEach(function (e) { var d = Object.getOwnPropertyDescriptor(e[0], e[1]); if (d && d.configurable && d.get) Object.defineProperty(e[0], e[1], { get: d.get, set: d.set, enumerable: d.enumerable, configurable: false }); });
    // R38-01: the DOM APIs behind the shell's click-time checks (the shell also keeps its own captured copies, shell/native.ts, so this is a second line:
    // replacing them fails loudly instead of silently changing what an extension sees). Reading and calling them is unaffected.
    [[Document.prototype, ["elementsFromPoint", "querySelector"]], [Element.prototype, ["matches", "getBoundingClientRect", "checkVisibility", "hasAttribute"]],
      [Node.prototype, ["contains"]], [window, ["getComputedStyle", "MutationObserver"]],
      // R39-01: the gesture gate's inputs
      [Performance.prototype, ["now"]], [Document.prototype, ["querySelectorAll"]], [DocumentFragment.prototype, ["querySelector"]]].forEach(function (e) { e[1].forEach(function (k) { lock(e[0], k); }); });
  } catch (e) { /* a hardening step that cannot apply must not stop the shell */ }
  // Theme first, so the page never flashes the wrong colours: the saved choice (light | dark), else the OS setting.
  try {
    var pref = localStorage.getItem("nebula.theme");
    var dark = pref === "dark" || (pref !== "light" && matchMedia("(prefers-color-scheme: dark)").matches);
    document.documentElement.dataset.theme = dark ? "dark" : "light";
  } catch (e) { /* storage blocked: the stylesheet follows the OS */ }
  // Density (compact | comfortable; absent means the default) is applied before first paint for the same reason.
  try { var dens = localStorage.getItem("nebula.density"); if (dens === "compact" || dens === "comfortable") document.documentElement.dataset.density = dens; } catch (e) { /* storage blocked */ }
  var base = (document.querySelector('meta[name="nebula-base"]') || {}).content || "";
  var token = "";
  try {
    var m = /(?:^|[#&])token=([^&]+)/.exec(location.hash);
    if (m) {
      sessionStorage.setItem("nebula.token", decodeURIComponent(m[1]));
      history.replaceState(null, "", location.pathname + location.search);
    }
    token = sessionStorage.getItem("nebula.token") || "";
  } catch (e) { /* storage blocked: rely on cookie/proxy auth */ }
  // Module and stylesheet loads cannot carry an Authorization header, and /ext/ answers only authenticated callers (S-001): in token
  // mode (development, API tokens) the same token rides in a cookie scoped to /ext/ (never sent to /v1/). R44-02: the server sets that
  // cookie (POST /ext/_session: HttpOnly, SameSite=Strict, at most 8 hours), so no script holds a readable second copy of the bearer; it
  // is removed with DELETE /ext/_session when this shell has no token any more. Only if the server cannot (an older server) does the page
  // write a cookie itself, with the same 8 hour limit. Production signs in with a session cookie and never gets here with a token.
  // One cookie serves the whole browser: a second tab that boots with a different token replaces it. The tabs tell each other through
  // localStorage (a fingerprint, never the token) and the older tab shows a notice instead of silently loading files as the other user.
  var extCookieReady = Promise.resolve();
  try {
    var KEY = "nebula.extcookie", MAXAGE = 8 * 60 * 60;
    var fp = "";
    if (token) { var h = 5381; for (var i = 0; i < token.length; i++) h = ((h * 33) ^ token.charCodeAt(i)) >>> 0; fp = h.toString(36); }
    var secure = location.protocol === "https:" ? "; Secure" : "";
    if (token) {
      extCookieReady = fetch(base + "/ext/_session", { method: "POST", headers: { Authorization: "Bearer " + token }, credentials: "same-origin" })
        .then(function (r) { if (!r.ok) throw new Error("ext session " + r.status); })
        .catch(function () {
          try { document.cookie = "nebula_ext_token=" + encodeURIComponent(token) + "; Path=" + base + "/ext/; SameSite=Strict; Max-Age=" + MAXAGE + secure; } catch (e) { /* cookies blocked */ }
        });
      try { localStorage.setItem(KEY, fp); } catch (e) { /* storage blocked: no cross tab notice */ }
      window.addEventListener("storage", function (ev) {
        if (ev.key !== KEY || !ev.newValue || ev.newValue === fp || document.getElementById("nb-ext-cookie-notice")) return;
        var n = document.createElement("div");
        n.id = "nb-ext-cookie-notice";
        n.setAttribute("role", "alert");
        n.style.cssText = "position:fixed;left:0;right:0;top:0;z-index:2147483647;padding:8px 16px;background:#fff3cd;color:#664d03;font:14px system-ui,sans-serif";
        n.textContent = "Another tab in this browser signed in with a different token. Extension files now load as that user. Reload this tab to switch back.";
        document.body.appendChild(n);
      });
    } else if (localStorage.getItem(KEY) !== null) {
      localStorage.removeItem(KEY);
      extCookieReady = fetch(base + "/ext/_session", { method: "DELETE", credentials: "same-origin" }).then(function () {}, function () {});
    }
  } catch (e) { /* cookies or storage blocked */ }
  var cookie = function (name) {
    var m = new RegExp("(?:^|; )" + name + "=([^;]*)").exec(document.cookie);
    return m ? decodeURIComponent(m[1]) : "";
  };
  // Bearer token when one was handed over; the CSRF header for cookie sessions (the server only checks it on writes).
  var headers = function () {
    var h = token ? { Authorization: "Bearer " + token } : {};
    var c = cookie("nebula_csrf");
    if (c) h["X-CSRF-Token"] = c;
    return h;
  };
  var fail = function (msg) {
    var r = document.getElementById("nb-root");
    r.textContent = "";
    var box = document.createElement("div");
    box.className = "nb-fatal";
    box.setAttribute("role", "alert");
    var h = document.createElement("h1");
    h.textContent = "Nebula could not start";
    var p = document.createElement("p");
    p.className = "nb-error";
    p.textContent = msg;
    var b = document.createElement("button");
    b.type = "button";
    b.className = "nb-btn";
    b.textContent = "Try again";
    b.addEventListener("click", function () { location.reload(); });
    box.append(h, p, b);
    r.appendChild(box);
  };
  // Filled in by scripts/build.mjs: the shared kit's version and its hashed file names (docs/PERF.md, "Shared kit").
  var KIT = "__NEBULA_KIT__";
  var needLogin = false;
  extCookieReady.then(function () { return fetch(base + "/v1/boot", { headers: headers(), credentials: "same-origin" }); })
    .then(function (res) {
      if (res.status === 401) { needLogin = true; return null; } // not signed in: show setup or sign-in
      if (!res.ok) throw new Error("boot failed: HTTP " + res.status);
      return res.json();
    })
    .then(function (boot) {
      // The import map: @nebula/sdk, preact and the @nebula/ui entries (one copy of each, served once from this origin as content
      // hashed modules, so every extension and the shell share one Preact instance and one kit) plus one @ext/<id> per enabled extension.
      var imports = Object.assign({}, boot && boot.importMap && boot.importMap.imports);
      Object.keys(KIT.files).forEach(function (spec) { imports[spec] = base + "/_shell/" + KIT.files[spec]; });
      imports["@nebula/sdk"] = base + "/_shell/sdk.js";
      var s = document.createElement("script");
      s.type = "importmap";
      s.textContent = JSON.stringify({ imports: imports });
      document.head.appendChild(s);
      // A page that is about to import extensions needs the shared kit at once: start its download now instead of after the entry module is parsed.
      // A deployment without extensions, and the sign-in screen (which runs on the shell's private copy), never touch the shared kit and do not pay for it.
      if (Object.keys(imports).some(function (k) { return k.indexOf("@ext/") === 0; })) {
        ["preact", "preact/hooks", "preact/jsx-runtime", "@nebula/ui"].forEach(function (k) {
          var l = document.createElement("link");
          l.rel = "modulepreload";
          l.href = imports[k];
          document.head.appendChild(l);
        });
      }
      window.__NEBULA__ = { base: base, boot: boot, headers: headers, kit: { version: KIT.version } };
      return import(base + (needLogin ? "/_shell/login.js" : "/_shell/app.js"));
    })
    .catch(function (e) { fail(String(e && e.message || e)); });
})();
