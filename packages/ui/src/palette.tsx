// Command palette v2: a keyboard-first ARIA combobox over navigation, commands and actions.
//   - fuzzy matching with highlighted characters and a ranking that prefers prefixes and word starts
//   - sections (Recent, Go to, Commands, ...) when the query is empty; a flat ranked list with the section as sub text when typing
//   - a command may declare input fields (from its JSON schema): choosing it opens an inline form, Enter runs it, the result shows below
//   - focus returns to where it was when the palette closes
import type { ComponentChildren } from "preact";
import { useEffect, useId, useLayoutEffect, useMemo, useRef, useState } from "preact/hooks";
import { Icon } from "./components.js";
import { Button } from "./primitives.js";

export interface CommandField { name: string; type: "string" | "number" | "integer" | "boolean" | "enum"; required?: boolean; description?: string; options?: string[]; default?: unknown;
  /** A secret-like string (format password, writeOnly or a name that looks like a credential): masked, never autofilled, hidden from the page context, cleared after the run. */
  secret?: boolean }
export interface Command {
  id: string; label: string;
  /** A short human line under the title (a section or a place, never a command id or a path). */
  hint?: string;
  /** Developer data (a command id, an extension id): shown as the row's tooltip only. */
  tip?: string;
  run: (input?: Record<string, unknown>) => unknown | Promise<unknown>;
  /** Section title (Go to, Commands, Agent, ...). */
  group?: string; icon?: string; keywords?: string; shortcut?: string;
  /** Input fields; when present the palette asks for them before running. */
  fields?: CommandField[];
}
export interface ScoredMatch { score: number; marks: number[] }

/** Scattered-letter matches are for titles, not sentences (X25.p38-5). */
const SCATTER_MAX_TEXT = 40;

/** Subsequence match: every query character must appear in order. Prefix, word start and run bonuses; null when it does not match. */
export function fuzzy(query: string, text: string): ScoredMatch | null {
  const q = query.toLowerCase().replace(/\s+/g, ""), t = text.toLowerCase();
  if (!q) return { score: 0, marks: [] };
  const direct = t.indexOf(query.trim().toLowerCase());
  if (direct >= 0 && query.trim()) return { score: 1000 - direct * 3 + (direct === 0 ? 200 : /\W/.test(t[direct - 1] ?? " ") ? 100 : 0), marks: Array.from({ length: query.trim().length }, (_, i) => direct + i) };
  // Scattered letters across a long text are not a match a person meant: the matched span must stay close to the query length (a description of 80
  // characters contains "signout" in order by chance), and a scattered match always ranks below any whole-text match (score under 900).
  const marks: number[] = []; let ti = 0, score = 0, run = 0;
  for (const ch of q) {
    const at = t.indexOf(ch, ti);
    if (at < 0) return null;
    run = at === ti && marks.length ? run + 1 : 0;
    score += 10 + run * 8 + (at === 0 || /\W/.test(t[at - 1]) ? 14 : 0) - Math.min(at - ti, 8);
    marks.push(at); ti = at + 1;
  }
  if (marks.length > 1 && marks[marks.length - 1] - marks[0] + 1 > q.length * 2 + 4) return null;
  if (t.length > SCATTER_MAX_TEXT || !(marks[0] === 0 || /\W/.test(t[marks[0]! - 1] ?? " "))) return null; // X25.p38-5: scattered letters only match a short title, and only from the start of a word: a sentence always has the letters somewhere
  return { score: Math.min(score, 899), marks };
}

function Marked({ text, marks }: { text: string; marks: number[] }) {
  if (!marks.length) return <>{text}</>;
  const set = new Set(marks); const out: ComponentChildren[] = []; let i = 0;
  while (i < text.length) {
    if (set.has(i)) { let j = i; while (j < text.length && set.has(j)) j++; out.push(<mark class="nb-cmd-mark">{text.slice(i, j)}</mark>); i = j; }
    else { let j = i; while (j < text.length && !set.has(j)) j++; out.push(text.slice(i, j)); i = j; }
  }
  return <>{out}</>;
}

interface Row { c: Command; marks: number[]; group: string }
const GROUP_ORDER = ["Recent", "Go to", "Commands", "Extensions", "Agent", "Actions"];

export function CommandPalette(p: {
  open: boolean; onClose: () => void; commands: Command[]; placeholder?: string;
  /** Ids to show first under "Recent" while the query is empty. */
  recent?: string[]; onRan?: (c: Command) => void;
  /** A last row for a query nothing matched (for example "Ask the agent"). */
  fallback?: (query: string) => Command | undefined;
  /** Where focus goes on close when nothing useful had it at open (the page body, a shortcut): the button that opens the palette (X25.p38-5). */
  returnTo?: () => HTMLElement | null | undefined;
}) {
  const [q, setQ] = useState(""); const [idx, setIdx] = useState(0);
  const [form, setForm] = useState<{ c: Command; vals: Record<string, unknown>; busy: boolean; out?: string; err?: string } | null>(null);
  const uid = useId(); const prev = useRef<Element | null>(null); const wasOpen = useRef(false); const listRef = useRef<HTMLUListElement>(null); const inputRef = useRef<HTMLInputElement | null>(null);
  const rows = useMemo<Row[]>(() => {
    const s = q.trim();
    if (!s) {
      const byId = new Map(p.commands.map((c) => [c.id, c]));
      const rec = (p.recent ?? []).map((id) => byId.get(id)).filter((c): c is Command => !!c).slice(0, 5).map((c) => ({ c, marks: [], group: "Recent" }));
      const seen = new Set(rec.map((r) => r.c.id));
      const rest = p.commands.filter((c) => !seen.has(c.id)).map((c) => ({ c, marks: [], group: c.group ?? "Commands" }));
      return [...rec, ...rest].sort((a, b) => (GROUP_ORDER.indexOf(a.group) + 1 || 99) - (GROUP_ORDER.indexOf(b.group) + 1 || 99));
    }
    const out: (Row & { score: number })[] = [];
    for (const c of p.commands) {
      const m = fuzzy(s, c.label);
      const k = m ? null : fuzzy(s, (c.keywords ?? "") + " " + (c.hint ?? ""));
      if (m) out.push({ c, marks: m.marks, group: c.group ?? "Commands", score: m.score });
      else if (k && k.score >= 1000) out.push({ c, marks: [], group: c.group ?? "Commands", score: k.score - 500 });
    }
    out.sort((a, b) => b.score - a.score);
    const fb = out.length === 0 ? p.fallback?.(s) : undefined;
    return fb ? [{ c: fb, marks: [], group: fb.group ?? "Agent" }] : out;
  }, [q, p.commands, p.recent, p.fallback]);
  // Remember what had focus before the dialog mounts (render runs before the input takes focus), so Escape can give it back.
  if (p.open && !prev.current) prev.current = document.activeElement;
  useEffect(() => { setIdx(0); }, [q]);
  useEffect(() => {
    if (p.open) { wasOpen.current = true; setForm(null); return; }
    setQ(""); setForm(null);
    const was = wasOpen.current; wasOpen.current = false;
    let el = prev.current as HTMLElement | null; prev.current = null;
    if (!was) return; // first render, closed: nothing to give back
    if (!el || el === document.body || el === document.documentElement || !el.isConnected) el = p.returnTo?.() ?? null;
    if (el?.focus) el.focus();
  }, [p.open]);
  useEffect(() => { listRef.current?.querySelector('[aria-selected="true"]')?.scrollIntoView({ block: "nearest" }); }, [idx, rows]);
  // The list never ends in a half row: its height is the bottom of the last option that fits under the cap (the cap is the CSS max-height).
  useLayoutEffect(() => {
    const el = listRef.current; if (!el) return;
    el.style.maxHeight = "";
    const cap = Math.min(430, (globalThis.innerHeight || 800) * 0.56), top = el.getBoundingClientRect().top;
    if (el.scrollHeight <= cap) return; // everything fits: nothing is cut
    const pad = parseFloat(getComputedStyle(el).paddingBottom) || 0;
    let fit = 0;
    for (const ch of Array.from(el.children) as HTMLElement[]) { const b = ch.getBoundingClientRect().bottom - top + el.scrollTop; if (ch.getAttribute("role") === "option" && b + pad <= cap) fit = b + pad; }
    if (fit > 0) el.style.maxHeight = fit + "px";
  }, [rows, p.open, form]);
  if (!p.open) return null;

  const exec = async (c: Command, input?: Record<string, unknown>) => {
    p.onRan?.(c);
    if (!input) { p.onClose(); c.run(); return; }
    setForm((f) => (f ? { ...f, busy: true, err: undefined, out: undefined } : f));
    try {
      const r = await c.run(input);
      setForm((f) => (f ? { ...f, busy: false, out: r === undefined || r === null ? "Done." : typeof r === "string" ? r : JSON.stringify(r, null, 2) } : f));
    } catch (e) { setForm((f) => (f ? { ...f, busy: false, err: String((e as Error)?.message ?? e) } : f)); }
    finally { setForm((f) => (f ? { ...f, vals: dropSecrets(f.c.fields ?? [], f.vals) } : f)); } // a secret is not kept in the field state
  };
  const choose = (c?: Command) => {
    if (!c) return;
    if (c.fields && c.fields.length) { const vals: Record<string, unknown> = {}; for (const f of c.fields) if (f.default !== undefined) vals[f.name] = f.default; else if (f.type === "boolean") vals[f.name] = false; setForm({ c, vals, busy: false }); return; }
    exec(c);
  };
  const missing = (f: NonNullable<typeof form>) => (f.c.fields ?? []).some((x) => x.required && (f.vals[x.name] === undefined || f.vals[x.name] === ""));
  const submit = () => { if (form && !form.busy && !missing(form)) exec(form.c, coerce(form.c.fields ?? [], form.vals)); };
  const onKey = (e: KeyboardEvent) => {
    if (e.key === "ArrowDown") { e.preventDefault(); setIdx((i) => Math.min(i + 1, rows.length - 1)); }
    else if (e.key === "ArrowUp") { e.preventDefault(); setIdx((i) => Math.max(i - 1, 0)); }
    else if (e.key === "Home" && e.ctrlKey) { e.preventDefault(); setIdx(0); }
    else if (e.key === "Enter") { e.preventDefault(); choose(rows[idx]?.c); }
    else if (e.key === "Escape") { e.preventDefault(); p.onClose(); }
  };
  let lastGroup = "";
  return (
    <div class="nb-overlay" onMouseDown={(e) => { if (e.target === e.currentTarget) p.onClose(); }}>
      <div class="nb-cmd" role="dialog" aria-modal="true" aria-label="Command palette" data-testid="palette">
        <div class="nb-cmd-search"><Icon name="search" size={18} />
          <input class="nb-input" ref={(el) => { inputRef.current = el; if (el && document.activeElement !== el && !el.dataset.focused) { el.dataset.focused = "1"; el.focus(); } }} role="combobox" aria-expanded="true" aria-controls={`${uid}-l`} aria-autocomplete="list" aria-label="Search commands"
            aria-activedescendant={rows[idx] ? `${uid}-o-${idx}` : undefined} placeholder={p.placeholder ?? "Type a command or search..."} spellcheck={false} autocomplete="off"
            value={q} onInput={(e) => { setForm(null); setQ((e.target as HTMLInputElement).value); }} onKeyDown={onKey} data-testid="palette-input" />
          <kbd class="nb-kbd" aria-hidden="true">esc</kbd></div>
        <ul class="nb-cmd-list" role="listbox" id={`${uid}-l`} ref={listRef} aria-label="Results">
          {rows.map((r, i) => {
            const head = !q.trim() && r.group !== lastGroup ? (lastGroup = r.group) : null;
            return [
              head && <li role="presentation" class="nb-cmd-group" key={"g" + head}>{head}</li>,
              <li key={r.c.id} id={`${uid}-o-${i}`} role="option" class="nb-cmd-item" aria-selected={i === idx} data-testid={`palette-item`} data-cmd={r.c.id} title={r.c.tip}
                onMouseMove={() => idx !== i && setIdx(i)} onClick={() => choose(r.c)}>
                {r.c.icon && <Icon name={r.c.icon} size={16} />}
                <span class="nb-cmd-main"><span class="nb-cmd-title"><Marked text={r.c.label} marks={r.marks} /></span>{(q.trim() ? `${r.group}${r.c.hint ? " · " + r.c.hint : ""}` : r.c.hint) && <span class="nb-cmd-sub">{q.trim() ? `${r.group}${r.c.hint ? " · " + r.c.hint : ""}` : r.c.hint}</span>}</span>
                {r.c.fields?.length ? <Icon name="chevron-right" size={14} /> : r.c.shortcut ? <kbd class="nb-kbd">{r.c.shortcut}</kbd> : null}
              </li>,
            ];
          })}
        </ul>
        {!rows.length && <div class="nb-cmd-empty" role="status">No results</div>}
        {form && (
          <form class="nb-cmd-form" aria-label={form.c.label} data-testid="palette-form" onSubmit={(e) => { e.preventDefault(); submit(); }}>
            <strong>{form.c.label}</strong>
            <div class="nb-formrow">
              {(form.c.fields ?? []).map((f, i) => {
                const id = `${uid}-f-${f.name}`; const v = form.vals[f.name];
                const set = (x: unknown) => setForm((s) => (s ? { ...s, vals: { ...s.vals, [f.name]: x } } : s));
                return (
                  <div class="nb-field" key={f.name}>
                    <label class="nb-label" for={id}>{f.name}{f.required && <span class="nb-req" aria-hidden="true">*</span>}</label>
                    {f.type === "enum" ? <select id={id} class="nb-select" autoFocus={i === 0} value={String(v ?? "")} onChange={(e) => set((e.target as HTMLSelectElement).value)}>{!f.required && <option value="" />}{(f.options ?? []).map((o) => <option value={o}>{o}</option>)}</select>
                      : f.type === "boolean" ? <input id={id} type="checkbox" class="nb-switch" autoFocus={i === 0} checked={v === true} onChange={(e) => set((e.target as HTMLInputElement).checked)} />
                      : <input id={id} class="nb-input" autoFocus={i === 0} type={f.secret ? "password" : f.type === "string" ? "text" : "number"} autoComplete={f.secret ? "new-password" : undefined} data-nebula-redact={f.secret ? "" : undefined} value={v === undefined ? "" : String(v)} onInput={(e) => set((e.target as HTMLInputElement).value)} />}
                    {f.description && <span class="nb-hint">{f.description}</span>}
                  </div>
                );
              })}
            </div>
            <div><Button type="submit" size="sm" loading={form.busy} disabled={missing(form)}>Run</Button> <Button type="button" size="sm" variant="ghost" onClick={() => setForm(null)}>Back</Button></div>
            {form.err && <div class="nb-error" role="alert"><Icon name="alert-circle" size={14} />{form.err}</div>}
            {form.out && <pre class="nb-cmd-result" role="status">{form.out}</pre>}
          </form>
        )}
        <div class="nb-cmd-foot" aria-hidden="true"><span><kbd class="nb-kbd">↑</kbd><kbd class="nb-kbd">↓</kbd> navigate</span><span><kbd class="nb-kbd">↵</kbd> select</span><span><kbd class="nb-kbd">esc</kbd> close</span></div>
      </div>
    </div>
  );
}

function dropSecrets(fields: CommandField[], vals: Record<string, unknown>): Record<string, unknown> {
  const out = { ...vals };
  for (const f of fields) if (f.secret) delete out[f.name];
  return out;
}

// Same idea as the redaction rule of the page context (shell/automation/context.ts SECRET_NAME).
const SECRET_NAME = /token|secret|key|passw|credential|bearer|connection.?string|dsn/i;
const isSecretProp = (name: string, d: Record<string, unknown>) => d.format === "password" || d.writeOnly === true || SECRET_NAME.test(name);

function coerce(fields: CommandField[], vals: Record<string, unknown>): Record<string, unknown> {
  const out: Record<string, unknown> = {};
  for (const f of fields) {
    const v = vals[f.name];
    if (v === undefined || v === "") continue;
    out[f.name] = f.type === "number" || f.type === "integer" ? Number(v) : v;
  }
  return out;
}

/** Turn the properties of a JSON schema object into palette fields (flat primitives and enums; anything else is left to the agent). */
export function fieldsFromSchema(schema: Record<string, unknown> | undefined): CommandField[] | undefined {
  const props = (schema?.properties ?? {}) as Record<string, Record<string, unknown>>;
  const req = new Set(Array.isArray(schema?.required) ? (schema!.required as string[]) : []);
  const out: CommandField[] = [];
  for (const [name, d] of Object.entries(props)) {
    const t = d.type;
    if (Array.isArray(d.enum)) out.push({ name, type: "enum", options: (d.enum as unknown[]).map(String), required: req.has(name), description: d.description as string | undefined });
    else if (t === "string" || t === "number" || t === "integer" || t === "boolean") out.push({ name, type: t, ...(t === "string" && isSecretProp(name, d) ? { secret: true } : {}), required: req.has(name), description: d.description as string | undefined });
    else if (req.has(name)) return undefined; // a required structured input cannot be asked for here
  }
  return out.length ? out : undefined;
}
