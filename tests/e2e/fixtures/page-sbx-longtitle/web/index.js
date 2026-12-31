// TEST FIXTURE ONLY: one self contained module that draws a heading.
export default {
  activate(ctx) {
    ctx.ui.registerRoute({ path: "/pages/acme.page-sbx-longtitle", mount({ root }) { const h = document.createElement("h1"); h.textContent = "Long title"; root.append(h); return { dispose() { h.remove(); } }; } });
  },
};
