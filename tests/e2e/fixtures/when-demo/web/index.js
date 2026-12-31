// TEST FIXTURE: plain JS, no build. Five trivial pages and four commands; the manifest carries the `when` conditions.
export default {
  activate(ctx) {
    for (const r of ["/when-always", "/when-admin", "/when-viewer", "/when-prom", "/when-here"]) {
      ctx.ui.registerRoute({ path: r, mount({ root }) { const h = document.createElement("h2"); h.textContent = "Page " + r; root.append(h); return { dispose() { h.remove(); } }; } });
    }
    for (const id of ["when.cmd", "when.shown", "when.hidden", "when.plain"]) ctx.ui.registerCommand({ id, title: id, run: () => undefined });
  },
};
