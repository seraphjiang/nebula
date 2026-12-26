// Dev client of the Nebula shell. It is served by the dev proxy at /__dev/client.js and is never part of the
// production shell: the shell only feature-detects /__dev/status and imports this when `nebula dev` answers.
//
// Reactions (events from the supervisor, see core/dev/hub.go):
//   build-error      show the overlay with the compiler output for that target
//   build-ok         clear that target's error; hide the overlay when nothing is broken
//   hot-swap         re-activate the rebuilt extension in place (falls back to a reload if that fails)
//   reload-shell     reload the page (shell, SDK or UI changed)
//   refresh-boot     reload the page (manifest changed, the boot payload is re-read)
//   server-restarted reload only when a reload was waiting for the new server (the new shell is embedded in it)
//   supervisor-stale tell the developer to restart `nebula dev`
// All text from the build is put in the page with textContent, never as HTML.

const STYLE = `
:host{all:initial}
.ov{position:fixed;inset:0;z-index:2147483647;background:rgba(20,0,0,.88);color:#ffd9d9;font:13px/1.45 ui-monospace,SFMono-Regular,Menlo,monospace;overflow:auto;padding:24px}
.ov[hidden]{display:none}
h2{font:600 15px system-ui,sans-serif;margin:0 0 4px;color:#fff}
.t{font:12px system-ui,sans-serif;color:#ffb3b3;margin:16px 0 4px}
pre{white-space:pre-wrap;word-break:break-word;margin:0;padding:12px;background:rgba(0,0,0,.45);border-radius:6px}
button{position:absolute;top:16px;right:16px;font:12px system-ui,sans-serif;padding:4px 10px;cursor:pointer}
.banner{position:fixed;left:12px;bottom:12px;z-index:2147483646;background:#222;color:#fff;font:12px system-ui,sans-serif;padding:8px 12px;border-radius:6px}
.banner[hidden]{display:none}
`;

/**
 * @param {object} o
 * @param {{reactivate(id:string):Promise<void>, reload():void}} o.hooks   what the shell lets the dev client do
 * @param {Document} o.document
 * @param {typeof EventSource} o.EventSource
 * @param {string} [o.url]
 */
export function createDevClient({ hooks, document, EventSource, url = "/__dev/events" }) {
  const errors = new Map(); // target -> message
  let dismissed = false;
  let reloadPending = false;

  const host = document.createElement("div");
  host.id = "nb-dev-overlay";
  const sr = host.attachShadow({ mode: "open" });
  const style = document.createElement("style");
  style.textContent = STYLE;
  const ov = document.createElement("div");
  ov.className = "ov";
  ov.setAttribute("role", "alert");
  ov.hidden = true;
  const close = document.createElement("button");
  close.textContent = "Dismiss";
  close.addEventListener("click", () => { dismissed = true; render(); });
  const list = document.createElement("div");
  ov.append(close, list);
  const banner = document.createElement("div");
  banner.className = "banner";
  banner.hidden = true;
  sr.append(style, ov, banner);
  document.body.append(host);

  function render() {
    list.textContent = "";
    const head = document.createElement("h2");
    head.textContent = errors.size === 1 ? "Build failed" : errors.size + " builds failed";
    list.append(head);
    for (const [target, message] of errors) {
      const t = document.createElement("div");
      t.className = "t";
      t.textContent = target;
      const pre = document.createElement("pre");
      pre.textContent = message;
      list.append(t, pre);
    }
    ov.hidden = errors.size === 0 || dismissed;
  }
  function say(text) {
    banner.textContent = text;
    banner.hidden = !text;
  }

  async function handle(ev) {
    switch (ev.type) {
      case "build-error":
        errors.set(ev.target || "build", ev.message || "build failed");
        dismissed = false;
        render();
        break;
      case "build-ok":
        errors.delete(ev.target || "build");
        render();
        break;
      case "hot-swap":
        try {
          if (!ev.extension) throw new Error("no extension id");
          await hooks.reactivate(ev.extension);
          say("Reloaded " + ev.extension);
          setTimeout(() => say(""), 2000);
        } catch (e) {
          console.warn("[nebula dev] hot swap failed, reloading", e);
          hooks.reload();
        }
        break;
      case "reload-shell":
      case "refresh-boot":
        if (errors.size > 0) { reloadPending = true; break; } // the page would reload into a broken build
        hooks.reload();
        break;
      case "server-restarted":
        if (reloadPending && errors.size === 0) { reloadPending = false; hooks.reload(); }
        break;
      case "supervisor-stale":
        say(ev.message || "restart `nebula dev`");
        break;
      case "swap-wasm":
        say("Server module of " + (ev.extension || "an extension") + " swapped");
        setTimeout(() => say(""), 2000);
        break;
    }
    if (ev.type === "build-ok" && reloadPending && errors.size === 0) { reloadPending = false; hooks.reload(); }
  }

  const es = new EventSource(url);
  const types = ["ready", "build-start", "build-ok", "build-error", "server-restarted", "reload-shell", "hot-swap", "swap-wasm", "refresh-boot", "supervisor-stale", "warning"];
  for (const t of types) {
    es.addEventListener(t, (m) => {
      let ev;
      try { ev = JSON.parse(m.data); } catch { return; }
      handle(ev);
    });
  }
  return { errors, handle, close: () => { es.close(); host.remove(); } };
}

/** Entry point used by the shell: default export receives the hooks. */
export default function start(hooks) {
  return createDevClient({ hooks, document, EventSource });
}
