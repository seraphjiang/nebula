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
        // X25.p15-6: a generated id (u_<hex>) is not a name; say who only when the id reads as one
        const who = /^u_[0-9a-f]{6,}$/i.test(ctx.user.id) ? "Signed in" : `Signed in as ${ctx.user.id}`;
        p.textContent = `${who} (tenant ${ctx.tenant.id}), ${theme.mode} theme.`;
        const status = document.createElement("p");
        status.id = "hello-health";
        status.textContent = "Checking API…";
        // P8-12: the loud red and green are the style isolation test of this sample; say so instead of leaving a reader to wonder
        const note = document.createElement("div");
        note.id = "hello-note";
        note.textContent = "This is a sample extension. Its strong colours check that extension styles stay inside the extension.";
        wrap.append(h, p, status, note);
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
