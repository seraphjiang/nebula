// Nebula sandbox frame runtime (X32.2, ADR 0002 section 15). Core owned and fixed: this exact text is inlined in the sandbox document and
// its sha256 is the only script hash the document's CSP allows (core/server/sbx/frame.go). It runs in an opaque origin (iframe
// sandbox="allow-scripts", no allow-same-origin) with connect-src 'none', no nested frames and no workers.
//
// What it does: (1) removes the network and escape globals before any pack code exists, (2) waits for the shell's one `init` message that
// carries a MessagePort, (3) receives the pack's bytes over that port, imports them as a blob module, (4) lets the pack register its
// visualization types and draw into a closed shadow root, (5) relays events, exports, storage requests and a heartbeat to the shell.
// The pack never sees a token, a cookie, an identity or any URL: the shell is the only party that talks to the server.
// Do not write the two characters "</" followed by "script" anywhere in this file: it is inlined in an HTML document.
(function () {
  "use strict";
  var W = window, D = document;
  var V = 1;
  var MAX_BYTES = 8 * 1024 * 1024; // pack bundle
  var MAX_STR = 65536;

  // ---- capture what we need before the pack can change anything ----
  var Blob_ = Blob, URL_ = URL, setInterval_ = setInterval, setTimeout_ = setTimeout, clearTimeout_ = clearTimeout;
  var isArray = Array.isArray, keys = Object.keys, freeze = Object.freeze, defProp = Object.defineProperty;
  var createObjectURL = URL.createObjectURL.bind(URL), revokeObjectURL = URL.revokeObjectURL.bind(URL);
  var parentWin = W.parent;
  var addWinListener = W.addEventListener.bind(W), removeWinListener = W.removeEventListener.bind(W);

  // ---- (1) lock down: network, workers, windows, nested browsing contexts. CSP is the real control; this removes the surface. ----
  function kill(obj, name) { try { defProp(obj, name, { value: undefined, writable: false, configurable: false }); } catch (e) { try { obj[name] = undefined; } catch (e2) { /* ignore */ } } }
  ["fetch", "XMLHttpRequest", "WebSocket", "WebSocketStream", "EventSource", "RTCPeerConnection", "webkitRTCPeerConnection", "RTCDataChannel", "RTCSessionDescription",
    "WebTransport", "Worker", "SharedWorker", "BroadcastChannel", "open", "indexedDB", "caches", "openDatabase", "showOpenFilePicker", "showSaveFilePicker", "showDirectoryPicker"
  ].forEach(function (n) { kill(W, n); });
  try { kill(Navigator.prototype, "sendBeacon"); kill(Navigator.prototype, "clipboard"); } catch (e) { /* ignore */ }
  // A nested about:blank frame would be a pristine realm; its window can never be reached.
  ["HTMLIFrameElement", "HTMLFrameElement", "HTMLObjectElement", "HTMLEmbedElement"].forEach(function (c) {
    var proto = W[c] && W[c].prototype;
    if (!proto) return;
    ["contentWindow", "contentDocument", "getSVGDocument"].forEach(function (p) {
      try { defProp(proto, p, { get: function () { return null; }, configurable: false }); } catch (e) { /* ignore */ }
    });
  });

  // R49-07: nested browsing contexts (iframe, frame, object, embed) are removed the moment they appear and reported once. Their windows are
  // a pristine realm that window[0] would reach, and WebRTC is not governed by connect-src everywhere.
  var tainted = false;
  function nested() { if (!tainted) { tainted = true; fail("a nested frame was created in the sandbox"); } }
  try {
    var NESTED = /^(iframe|frame|object|embed)$/i;
    var sweep = function (n) {
      if (n && n.nodeType === 1) {
        if (NESTED.test(n.nodeName)) { try { n.remove(); } catch (e) { /* ignore */ } nested(); return; }
        var inner = n.querySelectorAll ? n.querySelectorAll("iframe,frame,object,embed") : [];
        for (var i = 0; i < inner.length; i++) { try { inner[i].remove(); } catch (e) { /* ignore */ } nested(); }
      }
    };
    new MutationObserver(function (list) {
      for (var i = 0; i < list.length; i++) for (var j = 0; j < list[i].addedNodes.length; j++) sweep(list[i].addedNodes[j]);
    }).observe(document, { childList: true, subtree: true });
  } catch (e) { /* no observer: the heartbeat check still stops the frame */ }

  // ---- helpers ----
  var port = null, seq = 0, mounted = null, loaded = false, types = {}, declared = [], cmdDeclared = [], panelDeclared = [], cmds = {}, activating = false, instance = null, root = null, hostEl = null;
  var storagePending = {}, storageSeq = 0, apiPending = {}, apiSeq = 0, apiOpen = 0, pageMode = false, pageAbort = null;

  function send(t, body, transfer) {
    if (!port) return;
    var m = body || {}; m.v = V; m.t = t; m.seq = ++seq;
    try { port.postMessage(m, transfer || []); } catch (e) { /* a value that cannot be cloned: dropped, the shell sees nothing */ }
  }
  function fail(msg) { send("error", { message: String(msg && msg.message ? msg.message : msg).slice(0, 500) }); }
  function plain(v, d) {
    if (d > 8) return false;
    if (v === null || typeof v === "string" || typeof v === "number" || typeof v === "boolean") return typeof v !== "string" || v.length <= MAX_STR;
    if (typeof v !== "object") return false;
    if (isArray(v)) { if (v.length > 100000) return false; for (var i = 0; i < v.length; i++) if (!plain(v[i], d + 1)) return false; return true; }
    var p = Object.getPrototypeOf(v);
    if (p !== Object.prototype && p !== null) return false;
    var ks = keys(v);
    for (var j = 0; j < ks.length; j++) if (!plain(v[ks[j]], d + 1)) return false;
    return true;
  }

  // ---- (2) the one init message ----
  function onWindowMessage(e) {
    // Only the parent window, only once, only with a port. Everything else on window is ignored forever after.
    if (port || e.source !== parentWin || !e.data || e.data.t !== "init" || e.data.v !== V || !e.ports || e.ports.length !== 1) return;
    removeWinListener("message", onWindowMessage);
    port = e.ports[0];
    port.onmessage = onPort;
    send("hello", { runtime: "nebula-frame/1" });
    // R49-07: a nested frame (window.length > 0, or one the observer saw) stops the heartbeat; the shell then kills the frame within seconds.
    setInterval_(function () {
      if (!tainted && W.length > 0) nested();
      if (!tainted) send("heartbeat", {});
    }, 1000);
  }
  addWinListener("message", onWindowMessage);

  // ---- (3) messages from the shell ----
  function onPort(e) {
    var m = e.data;
    if (!m || typeof m !== "object" || m.v !== V || typeof m.t !== "string") return;
    try {
      switch (m.t) {
        case "load": return load(m);
        case "mount": return mount(m);
        case "update": if (instance && m.props && typeof m.props === "object") { merge(m.props); instance.update(m.props); send("rendered", {}); } return;
        case "resize": if (instance && m.size) { sizeHost(m.size); instance.resize(m.size); } return;
        case "highlight": if (instance && instance.highlight) instance.highlight(m.selection || null); return;
        case "export": return doExport(m);
        case "focus": if (instance && instance.focus) instance.focus(); return;
        case "destroy": return destroy();
        case "storage.reply": return storageReply(m);
        case "api.reply": return apiReply(m);
        case "command": return runCommand(m);
        case "command.reply": return runReply(m);
        case "ui.navigate.reply": return navReply(m);
      }
    } catch (err) { fail(err); }
  }

  function load(m) {
    if (loaded || !(m.bytes instanceof ArrayBuffer) || m.bytes.byteLength > MAX_BYTES || !isArray(m.ids)) return;
    loaded = true;
    declared = m.ids.filter(function (x) { return typeof x === "string" && x.length <= 100; });
    cmdDeclared = isArray(m.commands) ? m.commands.filter(function (x) { return typeof x === "string" && x.length <= 100; }).slice(0, 16) : [];
    panelDeclared = isArray(m.panels) ? m.panels.filter(function (x) { return typeof x === "string" && x.length <= 64; }).slice(0, 8) : [];
    pageMode = m.kind === "page"; // G3.1: the pack is an extension's pages (ui.registerRoute, api.call), not visualization types
    var url = createObjectURL(new Blob_([m.bytes], { type: "text/javascript" }));
    var storageApi = freeze({
      get: function (k) { return storage({ op: "get", key: k }); },
      set: function (k, v, o) { return storage({ op: "put", key: k, value: v, shared: !!(o && o.shared) }); },
      delete: function (k) { return storage({ op: "delete", key: k }); },
      list: function (p) { return storage({ op: "list", prefix: p }); },
    });
    var ctx = pageMode ? freeze({
      runtime: "frame",
      ui: freeze({
        registerRoute: function (def) {
          if (!activating || !def || typeof def.path !== "string" || declared.indexOf(def.path) < 0 || types[def.path] || typeof def.mount !== "function") throw new Error("This extension may not register the route " + String(def && def.path).slice(0, 100));
          types[def.path] = { mount: function (r, p) { return mountPage(def, r, p); } };
        },
        // G3.1 slice 2: only a command id the manifest declared, only while the page starts, one function. The shell sends the id and nothing else.
        registerCommand: function (def) {
          if (!activating || !def || typeof def.id !== "string" || cmdDeclared.indexOf(def.id) < 0 || Object.prototype.hasOwnProperty.call(cmds, def.id) || typeof def.run !== "function") throw new Error("This extension may not register the command " + String(def && def.id).slice(0, 100));
          cmds[def.id] = def.run;
        },
        // G3.1 slice 3: a panel the manifest declared (the shell lists it and owns its title and slot), only while the page starts, one mount function.
        // It is keyed "panel:<id>" so it can never be a route; the shell mounts the one it opened and nothing else.
        registerPanel: function (def) {
          if (!activating || !def || typeof def.id !== "string" || panelDeclared.indexOf(def.id) < 0 || types["panel:" + def.id] || typeof def.mount !== "function") throw new Error("This extension may not register the panel " + String(def && def.id).slice(0, 100));
          types["panel:" + def.id] = { mount: function (r, p) { return mountPanel(def, r, p); } };
          return freeze({ dispose: function () {} });
        },
        // G3.1 slice 5: a short plain notice (the shell checks the level, cleans and clips the text, attributes it to this extension and limits how many) and a move
        // to one of this extension's own declared routes (the shell checks it against its own registry). Only strings are sent; an object is never read.
        notify: function (level, text) { uiNotify(level, text); },
        navigate: function (route) { return uiNavigate(route); },
      }),
      api: freeze({ call: apiCall }),
      storage: storageApi,
    }) : freeze({
      runtime: "frame",
      viz: freeze({
        register: function (id, type) {
          if (!activating || typeof id !== "string" || declared.indexOf(id) < 0 || types[id]) throw new Error("This pack may not register " + String(id).slice(0, 100));
          if (!type || typeof type.mount !== "function") throw new Error("A visualization type needs a mount function");
          types[id] = type;
        },
        list: function () { return []; },
      }),
      storage: storageApi,
    });
    // A dynamic import of a blob: URL is allowed by script-src blob:. Bare specifiers (preact, @nebula/sdk) do not resolve here: a pack
    // for the frame is one self contained module (nebula ext build --bundle-kit).
    import(url).then(function (mod) {
      revokeObjectURL(url);
      var entry = (mod && mod.default && typeof mod.default.activate === "function") ? mod.default.activate : (mod && typeof mod.activate === "function" ? mod.activate : null);
      if (!entry) throw new Error("The pack has no activate function");
      activating = true;
      return Promise.resolve(entry(ctx)).then(function () { activating = false; send("ready", { types: keys(types) }); });
    }).catch(function (err) { activating = false; revokeObjectURL(url); fail("The pack could not start: " + (err && err.message ? err.message : err)); });
  }

  // ---- (4) draw ----
  var cur = null; // last props, merged
  function merge(p) { cur = cur || {}; for (var k in p) if (Object.prototype.hasOwnProperty.call(p, k)) cur[k] = p[k]; applyTheme(); }
  function sizeHost(s) { if (!pageMode && hostEl && s && s.width >= 0 && s.height >= 0) { hostEl.style.width = s.width + "px"; hostEl.style.height = s.height + "px"; } }
  function applyTheme() {
    var t = cur && cur.theme; if (!t || !hostEl) return;
    var st = hostEl.style, i;
    try {
      var scheme = t.mode === "dark" ? "dark" : "light";
      st.colorScheme = scheme;
      // X25.55: the document root follows the theme too. The shell sets the same colour-scheme on the iframe element; when the two agree the
      // browser paints the frame transparent, when they differ it paints an opaque canvas (the white box in dark mode).
      D.documentElement.style.colorScheme = scheme;
      st.color = String(t.text || ""); st.fontFamily = "var(--nb-font, system-ui, -apple-system, 'Segoe UI', Roboto, sans-serif)"; st.fontSize = "13px"; st.lineHeight = "1.4";
      st.setProperty("--nb-scheme", scheme);
      st.setProperty("--nb-fg", String(t.text || "")); st.setProperty("--nb-border", String(t.grid || ""));
      if (t.status) { st.setProperty("--nb-success", String(t.status.ok)); st.setProperty("--nb-warning", String(t.status.warn)); st.setProperty("--nb-danger", String(t.status.error)); st.setProperty("--nb-info", String(t.status.info)); }
      if (isArray(t.series)) for (i = 0; i < t.series.length && i < 16; i++) st.setProperty("--nb-series-" + (i + 1), String(t.series[i]));
    } catch (e) { /* ignore */ }
  }
  function mount(m) {
    if (mounted || !loaded || typeof m.typeId !== "string" || !types[m.typeId] || !m.props || typeof m.props !== "object") { if (!types[m.typeId]) fail("Type " + String(m.typeId).slice(0, 100) + " is not registered by this pack"); return; }
    mounted = m.typeId; cur = null;
    D.documentElement.style.cssText = pageMode ? "margin:0;height:100%;background:transparent" : "margin:0;overflow:hidden;background:transparent";
    D.body.style.cssText = pageMode ? "margin:0;height:100%;background:transparent" : "margin:0;overflow:hidden;background:transparent";
    hostEl = D.createElement("div"); hostEl.style.cssText = pageMode ? "position:relative;overflow:auto;width:100%;height:100%" : "position:relative;overflow:hidden;contain:strict";
    D.body.appendChild(hostEl);
    root = hostEl.attachShadow({ mode: "closed" });
    merge(m.props); if (!pageMode) sizeHost(m.props.size);
    var p = {};
    for (var k in cur) if (Object.prototype.hasOwnProperty.call(cur, k)) p[k] = cur[k];
    p.emit = function (ev) { if (ev && typeof ev === "object" && plain(ev, 0)) send("event", { event: ev }); };
    p.onState = function (s) { if (plain(s, 0)) send("state", { state: s }); };
    p.report = function (s) { if (s && plain(s, 0)) send("report", { state: s.state, message: typeof s.message === "string" ? s.message.slice(0, 500) : undefined }); };
    instance = types[m.typeId].mount(root, p);
    if (!instance || typeof instance.destroy !== "function") throw new Error("mount must return an instance with destroy()");
    send("rendered", {});
  }
  // A page: the extension's own mount gets what a route mount gets in the shell (a closed root, the route, the theme mode, an abort signal), nothing about the shell.
  function mountPage(def, r, p) {
    var ac = new AbortController(); pageAbort = ac;
    var rt = p.route || {};
    var done = Promise.resolve(def.mount({ root: r, route: { path: String(rt.path || def.path), params: rt.params && typeof rt.params === "object" ? rt.params : {}, query: new URLSearchParams(typeof rt.query === "string" ? rt.query : "") }, theme: p.theme || {}, signal: ac.signal }));
    return {
      update: function () {}, resize: function () {}, focus: function () {},
      destroy: function () { try { ac.abort(); } catch (e) { /* ignore */ } done.then(function (d) { if (d && typeof d.dispose === "function") d.dispose(); else if (typeof d === "function") d(); }).catch(function () { /* the page is going away */ }); },
    };
  }
  // A panel: a closed root, the theme mode and an abort signal. No route: a panel sits beside whatever page is open, and that page's address (which can
  // hold query text) is not the extension's to read.
  function mountPanel(def, r, p) {
    var ac = new AbortController(); pageAbort = ac;
    var done = Promise.resolve(def.mount({ root: r, route: { path: "", params: {}, query: new URLSearchParams("") }, theme: p.theme || {}, signal: ac.signal, runCommand: panelRunCommand }));
    return {
      update: function () {}, resize: function () {}, focus: function () {},
      destroy: function () { try { ac.abort(); } catch (e) { /* ignore */ } done.then(function (d) { if (d && typeof d.dispose === "function") d.dispose(); else if (typeof d === "function") d(); }).catch(function () { /* the panel is going away */ }); },
    };
  }
  // A command the shell asked for: it names a declared id (from the palette: nothing more; from this panel's own runCommand: a few plain arguments the
  // person approved). The answer is a yes or no, a short reason, and, on success, a short text (what the command returned, coerced here and clipped again by the shell).
  function runCommand(m) {
    if (typeof m.id !== "number" || typeof m.cmd !== "string") return;
    var id = m.id, run = Object.prototype.hasOwnProperty.call(cmds, m.cmd) ? cmds[m.cmd] : null;
    if (!run) { send("command.done", { id: id, ok: false, error: "This page has no such command." }); return; }
    var done = function (ok, err, val) { var r = ok ? coerceResult(val) : undefined; send("command.done", ok ? (r === undefined ? { id: id, ok: true } : { id: id, ok: true, result: r }) : { id: id, ok: false, error: String(err && err.message || err || "It did not finish.").slice(0, 200) }); };
    var a = m.args && typeof m.args === "object" && plain(m.args, 0) ? m.args : undefined;
    try { Promise.resolve(a ? run(a) : run()).then(function (v) { done(true, null, v); }, function (e) { done(false, e); }); } catch (e) { done(false, e); }
  }
  // What a command returned, as text: a string, a number, a boolean, or plain JSON, at most 1000 characters. A getter, a Proxy or anything that throws is nothing.
  function coerceResult(v) {
    try {
      if (v === undefined || v === null) return undefined;
      if (typeof v === "string") return v.slice(0, 1000);
      if (typeof v === "number" || typeof v === "boolean") return String(v);
      if (plain(v, 0)) { var j = JSON.stringify(v); return typeof j === "string" ? j.slice(0, 1000) : undefined; }
    } catch (e) { /* not data */ }
    return undefined;
  }
  // G3.1 slice 4: a panel asks the shell to run one of its extension's declared commands. One at a time here; the shell asks the person, checks the id, the rate and the
  // arguments again, and answers with command.reply. The promise resolves with the returned text (or "") and rejects with the reason.
  var runPending = null, runSeq = 0;
  function panelRunCommand(cmd, args) {
    return new Promise(function (ok, bad) {
      if (!port) return bad(new Error("not connected"));
      if (typeof cmd !== "string" || args !== undefined && (args === null || typeof args !== "object" || isArray(args) || !plain(args, 0))) return bad(new Error("runCommand(id, {plain: arguments})"));
      if (runPending) return bad(new Error("a command is already running"));
      var id = ++runSeq, req = { id: id, cmd: cmd };
      if (args !== undefined) req.args = args;
      var timer = setTimeout_(function () { if (runPending && runPending.id === id) { runPending = null; bad(new Error("the command timed out")); } }, 90000);
      runPending = { id: id, ok: ok, bad: bad, timer: timer };
      send("command.run", req);
    });
  }
  // G3.1 slice 5: notify sends two strings (anything else becomes an empty text, which the shell refuses); navigate sends one string and waits for the shell's answer, one at a time.
  function uiText(v) { return typeof v === "string" ? v.slice(0, 2000) : typeof v === "number" || typeof v === "boolean" ? String(v) : ""; }
  function uiNotify(level, text) {
    if (!port) return;
    send("ui.notify", { level: typeof level === "string" ? level.slice(0, 20) : "", text: uiText(text) });
  }
  var navPending = null, navSeq = 0;
  function uiNavigate(route) {
    return new Promise(function (ok, bad) {
      if (!port) return bad(new Error("not connected"));
      if (typeof route !== "string" || route.length > 200) return bad(new Error("navigate(route): a route of this extension's own pages"));
      if (navPending) return bad(new Error("a page change is already in progress"));
      var id = ++navSeq;
      var timer = setTimeout_(function () { if (navPending && navPending.id === id) { navPending = null; bad(new Error("the page change timed out")); } }, 10000);
      navPending = { id: id, ok: ok, bad: bad, timer: timer };
      send("ui.navigate", { id: id, route: route });
    });
  }
  function navReply(m) {
    var p = navPending; if (!p || p.id !== m.id) return;
    navPending = null; clearTimeout_(p.timer);
    if (m.ok === true) p.ok(undefined); else p.bad(new Error(typeof m.error === "string" ? m.error.slice(0, 200) : "the page change was refused"));
  }
  function runReply(m) {
    var p = runPending; if (!p || p.id !== m.id) return;
    runPending = null; clearTimeout_(p.timer);
    if (m.ok === true) p.ok(typeof m.result === "string" ? m.result.slice(0, 1000) : "");
    else p.bad(new Error(typeof m.error === "string" ? m.error.slice(0, 200) : "the command was refused"));
  }

  function destroy() {
    try { if (instance) instance.destroy(); } catch (e) { /* ignore */ }
    instance = null; mounted = null;
    if (hostEl) { hostEl.remove(); hostEl = null; root = null; }
  }

  // ---- export: bytes go to the shell; it decides what they are allowed to be ----
  function doExport(m) {
    if (!instance || typeof m.id !== "number" || ["png", "svg", "csv", "json"].indexOf(m.kind) < 0) return;
    Promise.resolve(instance.export(m.kind)).then(function (b) {
      if (!(b instanceof Blob_)) throw new Error("export must return a Blob");
      return b.arrayBuffer().then(function (buf) { send("exported", { id: m.id, kind: m.kind, mime: String(b.type).slice(0, 100), bytes: buf }, [buf]); });
    }).catch(function (err) { send("exported", { id: m.id, kind: m.kind, error: String(err && err.message || err).slice(0, 200) }); });
  }

  // ---- api: a call is an operation id and its arguments; the shell checks it against the permission map and makes the request ----
  function apiCall(op, args) {
    return new Promise(function (ok, bad) {
      if (!port) return bad(new Error("not connected"));
      if (typeof op !== "string" || args !== undefined && (args === null || typeof args !== "object")) return bad(new Error("call(operationId, {params, query, body})"));
      if (apiOpen >= 6) return bad(new Error("too many calls in flight"));
      var req = { op: op };
      if (args && args.params !== undefined) req.params = args.params;
      if (args && args.query !== undefined) req.query = args.query;
      if (args && args.body !== undefined) { if (!plain(args.body, 0)) return bad(new Error("the body must be plain JSON")); req.body = args.body; }
      var id = ++apiSeq; req.id = id; apiOpen++;
      var timer = setTimeout_(function () { if (apiPending[id]) { delete apiPending[id]; apiOpen--; bad(new Error("the call timed out")); } }, 25000);
      apiPending[id] = { ok: ok, bad: bad, timer: timer };
      send("api", req);
    });
  }
  function apiReply(m) {
    var p = apiPending[m.id]; if (!p) return;
    delete apiPending[m.id]; apiOpen--; clearTimeout_(p.timer);
    if (m.ok === true && typeof m.status === "number") p.ok({ ok: m.status >= 200 && m.status < 300, status: m.status, body: m.value === undefined ? null : m.value });
    else p.bad(new Error(typeof m.error === "string" ? m.error.slice(0, 200) : "the call was refused"));
  }

  // ---- storage: requests only; the shell owns the credential ----
  function storage(req) {
    return new Promise(function (ok, bad) {
      if (!port) return bad(new Error("not connected"));
      var id = ++storageSeq;
      var timer = setTimeout_(function () { delete storagePending[id]; bad(new Error("storage timed out")); }, 10000);
      storagePending[id] = { ok: ok, bad: bad, timer: timer };
      req.id = id;
      if (req.value !== undefined && !plain(req.value, 0)) { clearTimeout_(timer); delete storagePending[id]; return bad(new Error("the value must be plain JSON")); }
      send("storage", req);
    });
  }
  function storageReply(m) {
    var p = storagePending[m.id]; if (!p) return;
    delete storagePending[m.id]; clearTimeout_(p.timer);
    if (m.ok) p.ok(m.value); else p.bad(new Error(typeof m.error === "string" ? m.error.slice(0, 200) : "storage refused"));
  }
})();
