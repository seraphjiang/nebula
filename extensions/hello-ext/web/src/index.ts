import { defineExtension } from "@nebula/sdk";

export default defineExtension({
  activate(ctx) {
    ctx.ui.registerRoute({
      path: "/hello",
      mount({ root, theme, signal }) {
        const wrap = document.createElement("section");
        wrap.className = "hello";
        const h = document.createElement("h1");
        h.textContent = "Hello from " + ctx.extension.id;
        const p = document.createElement("p");
        p.id = "hello-user";
        p.textContent = `Signed in as ${ctx.user.id} (tenant ${ctx.tenant.id}), ${theme.mode} theme.`;
        const status = document.createElement("p");
        status.id = "hello-health";
        status.textContent = "Checking API…";
        wrap.append(h, p, status);
        root.append(wrap);
        ctx.api
          .fetch("/v1/boot", { signal })
          .then((r) => (status.textContent = r.ok ? "API reachable through ctx.api" : "API error " + r.status))
          .catch(() => {});
        return { dispose: () => wrap.remove() };
      },
    });
    ctx.log.info("activated");
  },
});
