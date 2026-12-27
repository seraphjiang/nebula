// TEST FIXTURE ONLY. Marks the page when its code runs, so a test can prove a blocked pack is never even activated.
globalThis.__thirdPartyVizLoaded = true;
export default {
  activate(ctx) {
    ctx.viz.register("acme.viz.vault", {
      mount(root) {
        const p = document.createElement("p"); p.setAttribute("data-testid", "tp-drawn"); p.textContent = "third party drawn"; root.append(p);
        return { update() {}, resize() {}, export: async () => new Blob([""]), focus() {}, destroy() { p.remove(); } };
      },
    });
  },
};
