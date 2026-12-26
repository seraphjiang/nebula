// Contributor side of the extension point sample: the two greetings are declared in nebula.json (data, checked by
// core against the owner's schema). What JSON cannot carry, a function, is attached at runtime to the declared
// contribution with the same id. The owner receives it through its contribution; nothing else is shared.
import { defineExtension } from "@nebula/sdk";

export default defineExtension({
  activate(ctx) {
    ctx.points.contribute("sample.greeting", "loud", { transform: (s: string) => s.toUpperCase() + "!" });
  },
});
