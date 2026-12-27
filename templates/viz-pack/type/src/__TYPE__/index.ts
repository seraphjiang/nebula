// __TITLE__ (__TYPE_ID__): horizontal bars, one per row of the first frame (first string column = label, first number
// column = value). A starting point: replace draw() with your drawing, keep the rules the conformance kit checks:
// colours from the theme or CSS variables only, text at least 12 px, a named role on the root, focusable parts,
// events only for the interactions declared in nebula.json, no timers or listeners left after destroy().
import type { Frame, VizEvent, VizExportKind, VizInstance, VizProps, VizType } from "@nebula/sdk";

interface Options { unit?: string; maxBars?: number; showValues?: boolean }

const css = `
:host { display: block; }
.wrap { font: 12px/1.4 var(--nb-font, system-ui, sans-serif); color: var(--nb-text); }
svg { display: block; width: 100%; height: 100%; }
text { font-size: 12px; fill: currentColor; }
.bar { fill: var(--nb-accent); }
.bar:focus-visible { outline: 2px solid var(--nb-accent); outline-offset: 2px; }
.empty { padding: 12px; color: var(--nb-text-muted); }
`;

function columns(f: Frame): { label: unknown[]; value: unknown[]; labelName: string; valueName: string } | null {
  const li = f.fields.findIndex((x) => x.type === "string"), vi = f.fields.findIndex((x) => x.type === "number");
  if (li < 0 || vi < 0) return null;
  return { label: f.values[li], value: f.values[vi], labelName: f.fields[li].name, valueName: f.fields[vi].name };
}

function csv(f: Frame | undefined): string {
  if (!f) return "";
  const esc = (v: unknown) => { let s = v == null ? "" : String(v); if (/^[=+\-@\t\r]/.test(s)) s = "'" + s; return /[",\n]/.test(s) ? `"${s.replace(/"/g, '""')}"` : s; };
  const rows = f.values[0]?.length ?? 0, out = [f.fields.map((x) => esc(x.name)).join(",")];
  for (let i = 0; i < rows; i++) out.push(f.values.map((c) => esc(c[i])).join(","));
  return out.join("\n");
}

const type: VizType = {
  mount(root: ShadowRoot, initial: VizProps): VizInstance {
    let p = initial, dead = false;
    const doc = root.ownerDocument;
    const style = doc.createElement("style"); style.textContent = css;
    const wrap = doc.createElement("div"); wrap.className = "wrap";
    root.append(style, wrap);

    function draw(): void {
      if (dead) return;
      const o = (p.options ?? {}) as Options, f = p.input.frames[0], c = f && columns(f);
      wrap.replaceChildren();
      if (!f || !c || !c.label.length) {
        const m = doc.createElement("p"); m.className = "empty"; m.setAttribute("role", "status"); m.textContent = "No data to show.";
        wrap.append(m); p.report?.({ state: "empty" }); return;
      }
      const n = Math.min(c.label.length, o.maxBars ?? 20), row = 28, left = 96, w = Math.max(p.size.width, 160), h = n * row + 4;
      const nums = c.value.slice(0, n).map((v) => (typeof v === "number" && Number.isFinite(v) ? v : 0)), max = Math.max(...nums, 1);
      const ns = "http://www.w3.org/2000/svg", svg = doc.createElementNS(ns, "svg");
      svg.setAttribute("role", "img"); svg.setAttribute("viewBox", `0 0 ${w} ${h}`);
      svg.setAttribute("aria-label", `${c.valueName} by ${c.labelName}, ${n} bars`);
      for (let i = 0; i < n; i++) {
        const label = String(c.label[i] ?? ""), len = Math.max(1, ((w - left - 64) * nums[i]) / max);
        const t = doc.createElementNS(ns, "text"); t.setAttribute("x", "0"); t.setAttribute("y", String(i * row + 17)); t.textContent = label.slice(0, 14);
        const r = doc.createElementNS(ns, "rect"); r.setAttribute("class", "bar"); r.setAttribute("x", String(left)); r.setAttribute("y", String(i * row + 4));
        r.setAttribute("width", String(len)); r.setAttribute("height", "18"); r.setAttribute("tabindex", "0"); r.setAttribute("role", "button");
        r.setAttribute("aria-label", `${label}: ${nums[i]}${o.unit ? " " + o.unit : ""}`);
        const pick = (): void => p.emit({ type: "click", selection: { frame: 0, row: i, fields: { [c.labelName]: c.label[i], [c.valueName]: nums[i] } } } as VizEvent);
        r.addEventListener("click", pick);
        r.addEventListener("keydown", (e) => {
          const k = (e as KeyboardEvent).key, bars = [...svg.querySelectorAll<SVGElement>(".bar")];
          if (k === "Enter" || k === " ") { e.preventDefault(); pick(); }
          else if (k === "ArrowDown" || k === "ArrowRight") bars[Math.min(i + 1, bars.length - 1)]?.focus();
          else if (k === "ArrowUp" || k === "ArrowLeft") bars[Math.max(i - 1, 0)]?.focus();
          else if (k === "Home") bars[0]?.focus(); else if (k === "End") bars[bars.length - 1]?.focus();
        });
        svg.append(t, r);
        if (o.showValues !== false) { const v = doc.createElementNS(ns, "text"); v.setAttribute("x", String(left + len + 6)); v.setAttribute("y", String(i * row + 17)); v.textContent = String(nums[i]); svg.append(v); }
      }
      wrap.append(svg);
      p.report?.({ state: "ready" });
    }
    draw();

    return {
      update(next) { p = { ...p, ...next }; draw(); },
      resize(size) { p = { ...p, size }; draw(); },
      async export(kind: VizExportKind) {
        if (kind === "csv") return new Blob([csv(p.input.frames[0])], { type: "text/csv" });
        throw new Error(`export ${kind} is not supported`);
      },
      focus() { wrap.querySelector<SVGElement>(".bar")?.focus(); },
      destroy() { dead = true; root.replaceChildren(); },
    };
  },
  score(input) { const f = input.frames[0]; return f && columns(f) ? 0.6 : 0; },
  suggest() { return { maxBars: 20 }; },
};

export default type;
