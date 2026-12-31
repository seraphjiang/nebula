// TEST FIXTURE ONLY: one self contained module (no bare imports: the frame has none to resolve). Draws a heading, writes a document with the call proxy,
// reads it back, and uses ctx.storage; every step writes its result into the page so the test can read it through the frame.
export default {
  activate(ctx) {
    ctx.ui.registerRoute({
      path: "/pages/acme.page-sbx-benign",
      mount({ root, route, theme }) {
        const h = document.createElement("h1"); h.textContent = "Framed page"; h.setAttribute("data-testid", "framed-title");
        const out = document.createElement("pre"); out.setAttribute("data-testid", "framed-out");
        const btn = document.createElement("button"); btn.textContent = "Save again"; btn.setAttribute("data-testid", "framed-save");
        root.append(h, out, btn);
        const say = (k, v) => { out.textContent += k + "=" + v + "\n"; };
        const run = async (n) => {
          const put = await ctx.api.call("extStoragePut", { params: { scope: "user", key: "framed" }, body: { value: { n } } });
          say("put", put.status);
          const got = await ctx.api.call("extStorageGet", { params: { scope: "user", key: "framed" } });
          say("get", JSON.stringify(got.body && got.body.value));
          await ctx.storage.set("viaStorage", { n });
          say("storage", JSON.stringify(await ctx.storage.get("viaStorage")));
          say("route", route.path + "|" + theme.mode);
          out.setAttribute("data-done", String(n));
        };
        let n = 0;
        btn.addEventListener("click", () => { n++; out.textContent = ""; run(n).catch((e) => say("error", e.message)); });
        run(++n).catch((e) => say("error", e.message));
        return { dispose() { h.remove(); out.remove(); btn.remove(); } };
      },
    });
  },
};
