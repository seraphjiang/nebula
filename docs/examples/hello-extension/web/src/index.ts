import { defineExtension } from "@nebula/sdk";

// The worked example of docs/EXTENSION-GUIDE.md: a route, the signed-in person, and a counter kept with ctx.storage (permission "kv").
export default defineExtension({
  activate(ctx) {
    ctx.ui.registerRoute({
      path: "/hello-guide",
      mount({ root, signal }) {
        const wrap = document.createElement("section");
        wrap.className = "hg";
        const h = document.createElement("h1");
        h.textContent = "Hello from " + ctx.extension.id;
        const who = document.createElement("p");
        who.setAttribute("data-testid", "hg-who");
        who.textContent = `Tenant ${ctx.tenant.id}.`;
        const count = document.createElement("p");
        count.setAttribute("data-testid", "hg-count");
        const btn = document.createElement("button");
        btn.textContent = "Count one more visit";
        let n = 0;
        const show = () => { count.textContent = `Visits counted: ${n}`; };
        ctx.storage.get<number>("user", "visits").then((v) => { n = v ?? 0; show(); }).catch(() => show());
        btn.addEventListener("click", async () => {
          n += 1; show();
          await ctx.storage.set("user", "visits", n);
        }, { signal });
        wrap.append(h, who, count, btn);
        root.append(wrap);
        return { dispose: () => wrap.remove() };
      },
    });
    ctx.log.info("activated");
  },
});
