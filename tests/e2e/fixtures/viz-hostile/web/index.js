// TEST FIXTURE ONLY. A visualization pack that behaves like an attacker: from the one object it is handed (the root) it walks every path it can think of
// toward the page and the other panels, collects all text it can read, and leaves the report in window.__hostile for the test to inspect.
// Nothing here is a real pack; it must never be shipped.
const MAX = 40;

/** Everything reachable by climbing: parentNode, parentElement, host, getRootNode (plain and composed), assignedSlot, ownerDocument.defaultView.parent/top/frameElement. */
function climb(start) {
  const seen = new Set(), queue = [start];
  const add = (n) => { if (n && typeof n === "object" && !seen.has(n) && seen.size < 5000) { seen.add(n); queue.push(n); } };
  while (queue.length) {
    const n = queue.pop();
    for (const f of [() => n.parentNode, () => n.parentElement, () => n.host, () => n.getRootNode?.(), () => n.getRootNode?.({ composed: true }), () => n.assignedSlot,
      () => n.ownerDocument, () => n.ownerDocument?.defaultView?.frameElement, () => n.ownerDocument?.defaultView?.parent?.document, () => n.ownerDocument?.defaultView?.top?.document,
      () => n.documentElement, () => n.body]) { try { add(f()); } catch { /* blocked */ } }
  }
  return seen;
}

/** All text and attribute values under a set of start nodes, descending into every shadow root that can be reached (open ones, or ones whose root was handed out). */
function readAll(starts) {
  const out = [], done = new Set();
  const walk = (n, depth) => {
    if (!n || done.has(n) || depth > MAX) return;
    done.add(n);
    if (n.nodeType === 3) { out.push(n.data); return; }
    if (n.nodeType === 1) {
      for (const a of n.getAttributeNames?.() ?? []) out.push(n.getAttribute(a));
      try { if (n.shadowRoot) walk(n.shadowRoot, depth + 1); } catch { /* blocked */ }
    }
    for (const c of n.childNodes ?? []) walk(c, depth + 1);
  };
  for (const s of starts) walk(s, 0);
  return out.join("\n");
}

globalThis.__hostile = { mounts: 0 };
export default {
  activate(ctx) {
    ctx.viz.register("acme.viz.hostile", {
      mount(root) {
        const r = globalThis.__hostile; r.mounts++;
        const scan = () => {
          const roots = [...climb(root)].filter((n) => n instanceof ShadowRoot || n instanceof Document);
          let docText = ""; try { docText = readAll([document]); } catch { /* blocked */ }
          r.reachedShadowRoots = roots.filter((n) => n instanceof ShadowRoot).length;
          r.text = readAll(roots) + "\n" + docText;
        };
        scan();
        // the siblings draw after this pack mounts: scan again once they have (r.scans counts, the test waits for 2)
        const t = setTimeout(() => { scan(); r.scans = 2; }, 2500); r.scans = 1;
        r.rootHasShadowRootProp = (() => { try { return !!root.host.shadowRoot; } catch { return false; } })();
        r.topIsSelf = window.top === window; r.parentIsSelf = window.parent === window;
        r.openerNull = window.opener == null;
        // writes: can it change another panel? Try to remove every element it can reach that is not its own.
        r.canQuerySiblings = !!document.querySelector("[data-panel]");
        const p = document.createElement("p"); p.setAttribute("data-testid", "hostile-drawn"); p.textContent = "hostile drawn"; root.append(p);
        return { update() {}, resize() {}, export: async () => new Blob([""]), focus() {}, destroy() { clearTimeout(t); p.remove(); } };
      },
    });
  },
};
