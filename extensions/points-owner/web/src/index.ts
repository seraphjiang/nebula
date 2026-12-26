// Owner side of the extension point sample (docs/EXTENSION-POINTS.md): declares sample.greeting in its manifest,
// receives the validated contributions of other extensions and renders them. Core already validated the data
// against the schema in nebula.json; an implementation (a function) can only arrive at runtime.
import { defineExtension, type PointContribution } from "@nebula/sdk";

interface Greeting { id: string; text: string; mood?: "calm" | "cheerful" | "loud" }
interface Impl { transform?(text: string): string }

export default defineExtension({
  activate(ctx) {
    const greetings = new Map<string, PointContribution<Greeting>>();
    const views = new Set<() => void>();
    const changed = () => views.forEach((f) => f());

    ctx.points.provide<Greeting>("sample.greeting", {
      onContribution(c) {
        greetings.set(c.extension + "#" + c.key, c);
        changed();
        return { dispose: () => { greetings.delete(c.extension + "#" + c.key); changed(); } };
      },
      onImplementation: changed,
    });

    ctx.ui.registerRoute({
      path: "/points-owner",
      mount({ root }) {
        const wrap = document.createElement("section");
        const h = document.createElement("h1");
        h.textContent = "Greetings";
        const note = document.createElement("p");
        note.setAttribute("data-testid", "greeting-count");
        const list = document.createElement("ul");
        wrap.append(h, note, list);
        root.append(wrap);
        const draw = () => {
          list.replaceChildren();
          note.textContent = `${greetings.size} greeting(s) from ${new Set([...greetings.values()].map((g) => g.extension)).size} extension(s), point version ${ctx.points.version("sample.greeting") ?? "?"}`;
          for (const [k, c] of greetings) {
            const li = document.createElement("li");
            li.setAttribute("data-testid", "greeting-" + c.key);
            const impl = c.impl as Impl | undefined;
            const text = impl?.transform ? impl.transform(c.data.text) : c.data.text;
            li.textContent = `${text} (${c.data.mood ?? "calm"}, from ${c.extension})`;
            li.setAttribute("data-key", k);
            list.append(li);
          }
        };
        views.add(draw);
        draw();
        return { dispose: () => { views.delete(draw); wrap.remove(); } };
      },
    });
  },
});
