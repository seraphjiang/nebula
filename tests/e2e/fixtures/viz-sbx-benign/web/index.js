// TEST FIXTURE ONLY. Self contained (no imports): the frame has no module resolution.
export default {
  activate(ctx) {
    ctx.viz.register("acme.viz.sbx-benign", {
      mount(root, props) {
        const box = document.createElement("div");
        box.innerHTML = '<p data-testid="benign-rows"></p><p data-testid="benign-stored"></p><button data-testid="benign-click" type="button">pick</button>';
        root.append(box);
        const $ = (id) => box.querySelector(`[data-testid=${id}]`);
        const draw = (p) => {
          const f = p.input.frames[0];
          $("benign-rows").textContent = "benign:" + (f ? f.values[0].join(",") : "") + ":" + p.size.width + "x" + p.size.height + ":" + p.theme.mode;
        };
        draw(props);
        // storage through the bridge: the extension-bound token is attached by the shell, the pack never sees it
        ctx.storage.set("seen", { n: (props.input.frames[0]?.values[0] ?? []).length }).then(() => ctx.storage.get("seen")).then((v) => { $("benign-stored").textContent = "stored:" + JSON.stringify(v); }, (e) => { $("benign-stored").textContent = "storage-error:" + e.message; });
        $("benign-click").addEventListener("click", () => props.emit({ type: "click", selection: { frame: 0, row: 0, fields: { service: "web" } } }));
        let current = props;
        return {
          update(p) { current = { ...current, ...p }; draw(current); },
          resize() {}, focus() { $("benign-click").focus(); }, highlight() {},
          export: async (kind) => new Blob(['<svg xmlns="http://www.w3.org/2000/svg" width="10" height="10"><rect width="10" height="10" fill="red"/></svg>'], { type: "image/svg+xml" }),
          destroy() { box.remove(); },
        };
      },
    });
  },
};
