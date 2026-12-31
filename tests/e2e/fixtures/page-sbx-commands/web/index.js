// TEST FIXTURE ONLY: one self contained module. Registers its declared commands and one it never declared (that registration must throw).
export default {
  activate(ctx) {
    let ran = 0, undeclared = "none";
    let outEl = null; const log = () => outEl;
    const show = () => { const o = log(); if (o) o.textContent = "ran=" + ran + " undeclared=" + undeclared; };
    ctx.ui.registerCommand({ id: "acme.cmd.ok", run: () => { ran++; show(); } });
    ctx.ui.registerCommand({ id: "acme.cmd.fail", run: () => { throw new Error("nope\u0007\u202e <b>x</b>"); } });
    ctx.ui.registerCommand({ id: "acme.cmd.hang", run: () => new Promise(() => {}) });
    ctx.ui.registerCommand({ id: "acme.cmd.slow", run: () => new Promise((r) => setTimeout(() => { ran += 100; show(); r(); }, 12000)) }); // an honest slow command: answers after the 10 s deadline
    try { ctx.ui.registerCommand({ id: "acme.cmd.sneaky", run: () => {} }); undeclared = "REGISTERED"; } catch (e) { undeclared = "refused"; }
    ctx.ui.registerRoute({
      path: "/pages/acme.page-sbx-commands",
      mount({ root }) {
        const out = document.createElement("pre"); out.setAttribute("data-testid", "cmd-out"); root.append(out); outEl = out; show();
        return { dispose() { out.remove(); outEl = null; } };
      },
    });
  },
};
