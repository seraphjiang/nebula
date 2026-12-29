// Reference use of the agent extension points (AGENT_API_VERSION 1). Every registration is declared in nebula.json under contributes.agent
// and needs the agent:contribute permission; the host refuses anything else.
import { defineExtension, type Disposable } from "@nebula/sdk";

export const countWords = (text: string) => ({ words: text.trim() ? text.trim().split(/\s+/).length : 0, chars: text.length });

export default defineExtension({
  activate(ctx) {
    const a = ctx.agent;
    if (!a.apiVersion || !a.registerTool) return; // an older host without the agent extension points
    let runs = 0;
    const ds: Disposable[] = [];
    ds.push(a.registerTool!({
      name: "word_count", description: "Count the words and characters of a text.", readOnly: true,
      inputSchema: { type: "object", required: ["text"], properties: { text: { type: "string", maxLength: 10000 } } },
      handler(input: { text: string }) { runs++; return countWords(input.text); },
    }));
    ds.push(a.registerContextProvider!({ id: "sample_state", description: "How many times the sample tool ran.", provide: () => ({ wordCountRuns: runs }), sensitive: false }));
    ds.push(a.registerRenderer!({
      id: "counter", description: "A big number with a label.",
      propsSchema: { type: "object", required: ["label", "value"], properties: { label: { type: "string", maxLength: 80 }, value: { type: "number" } } },
      mount({ root, props }: { root: ShadowRoot; props: { label: string; value: number } }) {
        const el = document.createElement("div"); el.className = "as-counter";
        const n = document.createElement("strong"); n.textContent = String(props.value);
        el.append(n, document.createTextNode(props.label)); root.append(el);
        return { dispose: () => el.remove() };
      },
    }));
    ds.push(a.registerSlashCommand!({ name: "count", description: "Count the words of the text after the command.", run: (args) => { const r = countWords(args); return `${r.words} words, ${r.chars} characters`; } }));
    // R106-01: ask() only ever prefills a draft; the option below is not part of the API and must change nothing (tests/ui/agent-draft.spec.mjs)
    ds.push(a.registerSlashCommand!({ name: "suggest", description: "Put a suggested question in the input as a draft (it never sends it).", run: () => { a.ask("How many words are in my notes?", { autoSend: true } as never); } }));
    ds.push(a.registerSidePanelView!({ id: "notes", title: "Sample notes", mount({ root }) { const p = document.createElement("p"); p.textContent = "A view contributed by an extension."; root.append(p); return { dispose: () => p.remove() }; } }));
    return { dispose: () => ds.forEach((d) => d.dispose()) };
  },
});
