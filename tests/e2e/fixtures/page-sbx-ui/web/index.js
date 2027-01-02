// TEST FIXTURE ONLY: one self contained module. Buttons that call ctx.ui.notify / ctx.ui.navigate in the ways the tests need.
export default {
  activate(ctx) {
    const page = (path, label) => ctx.ui.registerRoute({
      path,
      mount({ root }) {
        const out = document.createElement("pre"); out.setAttribute("data-testid", "ui-out"); out.textContent = "page=" + label;
        const btn = (id, fn) => { const b = document.createElement("button"); b.setAttribute("data-testid", id); b.textContent = id; b.onclick = () => { Promise.resolve().then(fn).then((v) => { out.textContent = id + " ok"; }, (e) => { out.textContent = id + " refused: " + String(e && e.message).slice(0, 120); }); }; root.append(b); };
        btn("notify-ok", () => ctx.ui.notify("success", "Report saved\u202e\u0007 see https://evil.example/x now"));
        btn("notify-bad-level", () => ctx.ui.notify("fatal", "x"));
        btn("notify-flood", () => { for (let i = 0; i < 8; i++) ctx.ui.notify("info", "flood " + i); });
        btn("nav-own", () => ctx.ui.navigate("/pages/acme.page-sbx-ui/two"));
        btn("nav-later", () => new Promise((res) => setTimeout(res, 1200)).then(() => ctx.ui.navigate("/pages/acme.page-sbx-ui/two"))); // R202-01: asks a moment after the click, so a test can move the focus first
        btn("nav-core", () => ctx.ui.navigate("/settings"));
        btn("nav-abs", () => ctx.ui.navigate("https://evil.example/"));
        root.append(out);
        return { dispose() { out.remove(); } };
      },
    });
    page("/pages/acme.page-sbx-ui", "one");
    page("/pages/acme.page-sbx-ui/two", "two");
  },
};
