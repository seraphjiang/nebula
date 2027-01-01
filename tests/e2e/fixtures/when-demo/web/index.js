// TEST FIXTURE: plain JS, no build. Five trivial pages and four commands; the manifest carries the `when` conditions.
export default {
  activate(ctx) {
    for (const r of ["/when-always", "/when-admin", "/when-viewer", "/when-prom", "/when-here"]) {
      ctx.ui.registerRoute({ path: r, mount({ root }) { const h = document.createElement("h2"); h.textContent = "Page " + r; root.append(h); return { dispose() { h.remove(); } }; } });
    }
    // the titles are the manifest's (X25.p31-5: the palette lists a command by its title, never by its id)
    const titles = { "acme.when-demo.cmd": "When button command", "acme.when-demo.shown": "Shown on the always page", "acme.when-demo.hidden": "Never shown", "acme.when-demo.plain": "Plain command" };
    for (const id of Object.keys(titles)) ctx.ui.registerCommand({ id, title: titles[id], run: () => undefined });
  },
};
