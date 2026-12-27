// The one query bar (X24.2 S4): plain field:value search by default, PPL and SQL as power modes (inferred, or forced from the mode label),
// pills for the filters in the text, an assist list (fields, values, recent, saved), the compiled PPL on request, and saved queries in a menu.
import { useEffect, useId, useMemo, useRef, useState } from "preact/hooks";
import { Badge, Button, Icon, Input } from "@nebula/ui";
import { Chips } from "@nebula/ui/data";
import { MODE_LABEL, parseSearch, removeTerm, searchValue, tokenize, type Mode } from "./logic";
import { plain } from "./logic";
import { fieldStats } from "./logic";
import type { Explorer, State } from "./store";

const tid = (s: string) => s.replace(/[^a-z0-9_-]/gi, "_");
interface Opt { id: string; kind: "field" | "value" | "recent" | "saved" | "ppl" | "example"; label: string; detail?: string; apply(): void }

/** The token being typed (last, no trailing space) and where it starts. */
const lastToken = (text: string): { tok: string; start: number } => {
  if (!text || /\s$/.test(text)) return { tok: "", start: text.length };
  const toks = tokenize(text);
  const tok = toks[toks.length - 1] ?? "";
  return { tok, start: text.length - tok.length };
};

function useOutside(ref: { current: HTMLElement | null }, on: boolean, close: () => void) {
  useEffect(() => {
    if (!on) return;
    const away = (e: Event) => { if (ref.current && !e.composedPath().includes(ref.current)) close(); };
    document.addEventListener("pointerdown", away, true);
    return () => document.removeEventListener("pointerdown", away, true);
  }, [on]);
}

function SavedMenu({ x, st, copy, copied }: { x: Explorer; st: State; copy: () => void; copied: string }) {
  const [open, setOpen] = useState(false);
  const [name, setName] = useState("");
  const wrap = useRef<HTMLDivElement>(null), btn = useRef<HTMLButtonElement>(null);
  const uid = useId();
  useOutside(wrap, open, () => setOpen(false));
  const save = () => x.save(name, st.savedScope).then(() => setName(""), (e) => x.setNotice(String(e.message ?? e)));
  return (
    <div class="ex-saved-wrap" ref={wrap} onKeyDown={(e) => { if (e.key === "Escape" && open) { e.stopPropagation(); setOpen(false); btn.current?.focus(); } }}>
      <button ref={btn} type="button" class="ex-qbtn" aria-haspopup="dialog" aria-expanded={open} aria-controls={uid} data-testid="saved-open" title="Saved queries" onClick={() => setOpen(!open)}>
        <Icon name="layers" size={15} /><span class="ex-qbtn-t">Saved</span>{st.saved.length > 0 && <span class="nbd-count">{st.saved.length}</span>}
      </button>
      {open && (
        <div id={uid} class="ex-pop" role="dialog" aria-label="Saved queries" data-testid="saved">
          <form class="ex-save" onSubmit={(e) => { e.preventDefault(); if (name.trim() && st.text.trim()) void save(); }}>
            <Input aria-label="Name for this query" data-testid="save-name" placeholder="Name this query" value={name} onInput={(e) => setName((e.currentTarget as HTMLInputElement).value)} />
            <Button size="sm" variant="outline" type="submit" data-testid="save" disabled={!name.trim() || !st.text.trim()}>Save</Button>
            <select class="nb-select nb-select-sm ex-scope" aria-label="Who can see it" value={st.savedScope} onChange={(e) => x.setSavedScope((e.currentTarget as HTMLSelectElement).value as "user" | "tenant")}>
              <option value="user">Only me</option><option value="tenant">Workspace (admin)</option>
            </select>
          </form>
          {!st.saved.length ? <p class="nb-hint ex-sidehint">Nothing saved yet.</p> : (
            <ul class="ex-saved">
              {st.saved.map((q) => (
                <li key={q.scope + q.id}>
                  <button type="button" class="ex-open" data-testid={`saved-${tid(q.name)}`} onClick={() => { void x.openSaved(q.id); setOpen(false); }} title={q.text}>
                    <span class="ex-open-name">{q.name}</span><Badge>{q.language === "search" ? "search" : q.language}</Badge>{q.scope === "tenant" && <Badge tone="info">shared</Badge>}
                  </button>
                  {q.scope === "tenant" && <span class="nb-hint ex-owner" data-testid={`owner-${tid(q.name)}`}>by {q.createdBy ?? "unknown"}</span>}
                  {x.canModify(q) && <button type="button" class="ex-del" aria-label={`Delete ${q.name}`} onClick={() => void x.deleteSaved(q.id).catch((e) => x.setNotice(String(e.message ?? e)))}><Icon name="trash" size={14} /></button>}
                </li>
              ))}
            </ul>
          )}
          <div class="ex-pop-foot"><Button size="sm" variant="ghost" data-testid="share" disabled={!st.text.trim() && !st.compiled.text} onClick={copy} title="Copy a link to this query"><Icon name="copy" size={14} />Copy link</Button>{copied && <span class="nb-hint" data-testid="copied">{copied}</span>}</div>
        </div>
      )}
    </div>
  );
}

function ModeMenu({ x, st }: { x: Explorer; st: State }) {
  const [open, setOpen] = useState(false);
  const wrap = useRef<HTMLDivElement>(null), btn = useRef<HTMLButtonElement>(null);
  const uid = useId();
  useOutside(wrap, open, () => setOpen(false));
  const modes = x.modesOf();
  const pick = (m: Mode | null) => { x.setMode(m); setOpen(false); btn.current?.focus(); };
  return (
    <div class="ex-mode-wrap" ref={wrap} onKeyDown={(e) => { if (e.key === "Escape" && open) { e.stopPropagation(); setOpen(false); btn.current?.focus(); } }}>
      <button ref={btn} type="button" class="ex-mode" data-testid="query-mode" data-mode={st.mode} aria-haspopup="menu" aria-expanded={open} aria-controls={uid} aria-label={`Query mode: ${MODE_LABEL[st.mode]}. Change`} onClick={() => setOpen(!open)}>
        {MODE_LABEL[st.mode]}<Icon name="chevron-down" size={12} />
      </button>
      {open && (
        <div id={uid} class="ex-pop ex-pop-sm" role="menu" aria-label="Query mode">
          <button type="button" role="menuitemradio" aria-checked={st.forced === null} class="ex-menuitem" data-testid="mode-auto" onClick={() => pick(null)}>Detect from the text</button>
          {modes.map((m) => <button key={m} type="button" role="menuitemradio" aria-checked={st.forced === m} class="ex-menuitem" data-testid={`mode-${m}`} onClick={() => pick(m)}>{MODE_LABEL[m]}</button>)}
        </div>
      )}
    </div>
  );
}

export function QueryBar({ x, st, copy, copied }: { x: Explorer; st: State; copy: () => void; copied: string }) {
  const ta = useRef<HTMLTextAreaElement>(null);
  const [navigated, setNavigated] = useState(false);
  const [focus, setFocus] = useState(false), [showPpl, setShowPpl] = useState(false), [active, setActive] = useState(-1), [dismissed, setDismissed] = useState(false);
  const uid = useId(), list = uid + "-assist";
  const frame = st.out?.frames.find((f) => (f.meta as { shape?: string } | undefined)?.shape !== "trace");
  const stats = useMemo(() => (frame ? fieldStats(frame, 5) : []), [frame]);
  const terms = useMemo(() => (st.mode === "search" ? parseSearch(st.text) : []), [st.mode, st.text]);
  const pills = terms.filter((t) => t.kind === "field");
  const errs = st.analysis?.diagnostics.filter((d) => d.severity === "error") ?? [];
  const problems = [...errs, ...(st.analysis?.diagnostics.filter((d) => d.severity === "warning") ?? [])];

  const replaceToken = (start: number, add: string, keepOpen = false) => { x.setText(st.text.slice(0, start) + add + (keepOpen ? "" : " ")); ta.current?.focus(); };
  const opts = useMemo<Opt[]>(() => {
    if (!focus || dismissed) return [];
    const out: Opt[] = [];
    const { tok, start } = lastToken(st.text);
    const names = [...new Set([...stats.map((f) => f.name), ...st.fieldNames])];
    if (st.mode === "search" && tok) {
      const m = /^(-?)([\w.@-]+):(.*)$/.exec(tok);
      if (m) {
        const f = stats.find((s) => s.name === m[2]);
        for (const t of f?.top ?? []) if (searchValue(t.value) !== null && t.value.toLowerCase().startsWith(m[3]!.replace(/^"/, "").toLowerCase()) && out.length < 8) out.push({ id: `v${out.length}`, kind: "value", label: `${m[1]}${m[2]}:${searchValue(t.value)}`, detail: `${t.pct}%`, apply: () => replaceToken(start, `${m[1]}${m[2]}:${searchValue(t.value)}`) });
      } else {
        const p = tok.replace(/^-/, "").toLowerCase();
        for (const n of names) if (n.toLowerCase().startsWith(p) && out.length < 8) out.push({ id: `f${out.length}`, kind: "field", label: n + ":", detail: stats.find((s) => s.name === n)?.type, apply: () => replaceToken(start, (tok.startsWith("-") ? "-" : "") + n + ":", true) });
      }
    }
    if (!st.text.trim()) {
      for (const r of st.recent.slice(0, 5)) out.push({ id: `r${out.length}`, kind: "recent", label: r, detail: "Recent", apply: () => { x.setText(r); } });
      for (const q of st.saved.slice(0, 3)) out.push({ id: `s${out.length}`, kind: "saved", label: q.name, detail: "Saved", apply: () => void x.openSaved(q.id) });
      for (const n of names.slice(0, 3)) out.push({ id: `f${out.length}`, kind: "field", label: n + ":", detail: "Field", apply: () => replaceToken(0, n + ":", true) });
      out.push({ id: "ppl", kind: "ppl", label: `source=${st.source} | head 100`, detail: "Write it as PPL", apply: () => x.setText(`source=${st.source} | head 100`) });
    }
    return out;
  }, [focus, dismissed, st.text, st.mode, st.recent, st.saved, st.fieldNames, st.source, stats]);
  const open = opts.length > 0;
  useEffect(() => { setNavigated(false); setActive(opts[0]?.kind === "field" || opts[0]?.kind === "value" ? 0 : -1); }, [opts.map((o) => o.label).join("|")]);
  const accept = (o: Opt | undefined) => { if (o) { o.apply(); setActive(-1); setNavigated(false); } };

  const onKey = (e: KeyboardEvent) => {
    if ((e.ctrlKey || e.metaKey) && e.key === "Enter") { e.preventDefault(); void x.run(); return; }
    if (open && e.key === "ArrowDown") { e.preventDefault(); setNavigated(true); setActive((a) => (a + 1) % opts.length); return; }
    if (open && e.key === "ArrowUp") { e.preventDefault(); setNavigated(true); setActive((a) => (a <= 0 ? opts.length - 1 : a - 1)); return; }
    if (open && e.key === "Tab" && !e.shiftKey && active >= 0) { e.preventDefault(); accept(opts[active]); return; }
    if (e.key === "Enter" && !e.shiftKey) {
      e.preventDefault();
      if (open && active >= 0 && navigated) { accept(opts[active]); return; } // Enter takes a suggestion only after the arrows chose it; otherwise it runs
      setDismissed(true); void x.run(); return;
    }
    if (e.key === "Escape") { if (open) { e.preventDefault(); e.stopPropagation(); setDismissed(true); } else ta.current?.blur(); }
  };
  const placeholder = st.mode === "search" || !st.text ? "Search events: type words, or field:value such as severity_text:ERROR" : "";
  const noteMode = st.forced ? `${MODE_LABEL[st.forced]} (chosen)` : "";
  return (
    <div class="ex-query" data-mode={st.mode} data-testid="query-bar">
      <div class="ex-qrow">
        <ModeMenu x={x} st={st} />
        <div class="ex-qwrap">
          <textarea ref={ta} class="ex-text" data-testid="query-text" role="combobox" aria-label={`${MODE_LABEL[st.mode]} query`} aria-expanded={open} aria-controls={list} aria-autocomplete="list"
            aria-activedescendant={open && active >= 0 ? `${uid}-o${active}` : undefined} aria-describedby="ex-diag"
            rows={st.mode === "search" ? 1 : 3} spellcheck={false} value={st.text} placeholder={placeholder}
            aria-invalid={errs.length ? "true" : undefined}
            onInput={(e) => { setDismissed(false); x.setText((e.currentTarget as HTMLTextAreaElement).value); }}
            onFocus={() => { setFocus(true); setDismissed(false); }} onBlur={() => setTimeout(() => setFocus(false), 120)} onKeyDown={onKey as never} />
          {open && (
            <ul id={list} class="ex-assist" role="listbox" aria-label="Suggestions" data-testid="assist">
              {opts.map((o, i) => (
                <li key={o.id} id={`${uid}-o${i}`} role="option" aria-selected={i === active} class="ex-opt" data-kind={o.kind} data-testid={`assist-${o.kind}`} onPointerDown={(e) => { e.preventDefault(); accept(o); }}>
                  <span class="ex-opt-l">{o.label}</span><span class="ex-opt-d">{o.detail}</span>
                </li>
              ))}
              <li class="ex-opt-foot" role="presentation"><span><kbd class="nb-kbd">Tab</kbd> accept</span><span><kbd class="nb-kbd">Esc</kbd> close</span></li>
            </ul>
          )}
        </div>
        <SavedMenu x={x} st={st} copy={copy} copied={copied} />
      </div>
      {pills.length > 0 && (
        <ul class="ex-pills" data-testid="pills" aria-label="Filters in the search">
          {pills.map((t, i) => t.kind === "field" && (
            <li key={t.raw} class="ex-pill" data-neg={t.op === "!="}>
              <button type="button" class="ex-pill-b" data-testid={`pill-${i}`} title="Click to include or exclude" onClick={() => x.setText(st.text.replace(t.raw, t.op === "!=" ? t.raw.replace(/^-/, "") : "-" + t.raw))}>{t.raw}</button>
              <button type="button" class="ex-pill-x" data-testid={`pill-remove-${i}`} aria-label={`Remove ${t.raw}`} onClick={() => x.setText(removeTerm(st.text, t.raw))}><Icon name="x" size={12} /></button>
            </li>
          ))}
        </ul>
      )}
      <div id="ex-diag" class="ex-diag" aria-live="polite" data-testid="diagnostics">
        {st.typos.map((t) => <p key={t.field} class="nb-hint" data-testid="typo">Did you mean <b>{t.suggestion}</b> instead of {t.field}? <button type="button" class="ex-linkbtn" data-testid="apply-suggestion" onClick={() => x.applySuggestion(t.field, t.suggestion)}>Apply suggestion</button></p>)}
        {st.compiled.notes.map((n) => <p key={n} class="nb-hint">{n}</p>)}
        {problems.slice(0, 1).map((d, i) => <p key={i} class={d.severity === "error" ? "nb-error" : "nb-hint"} role={d.severity === "error" ? "alert" : undefined}>Line {d.line}, column {d.column}: {plain(d.message) || d.message}</p>)}
        {problems.length > 1 && <details class="ex-more-problems"><summary>{problems.length - 1} more {problems.length === 2 ? "problem" : "problems"}</summary>
          {problems.slice(1).map((d, i) => <p key={i} class={d.severity === "error" ? "nb-error" : "nb-hint"}>Line {d.line}, column {d.column}: {plain(d.message) || d.message}</p>)}</details>}
        {st.analysis?.valid && !errs.length && st.analysis.summary && <p class="nb-hint" data-testid="query-summary">{st.analysis.summary}</p>}
      </div>
      {st.mode === "search" && (
        <div class="ex-compiled">
          <button type="button" class="ex-linkbtn" data-testid="show-compiled" aria-expanded={showPpl} onClick={() => setShowPpl(!showPpl)}>{showPpl ? "Hide" : "Show"} the {MODE_LABEL[st.compiled.lang]} this runs</button>
          {showPpl && <pre class="ex-compiled-pre" data-testid="compiled-ppl">{st.compiled.text}</pre>}
        </div>
      )}
      {noteMode && <p class="nb-hint">Mode: {noteMode}. <button type="button" class="ex-linkbtn" onClick={() => x.setMode(null)}>Detect it from the text instead</button></p>}
      {st.mode !== "search" && st.analysis && st.analysis.completions.length > 0 && st.text.trim() && (
        <Chips label="Suggestions" mono testId="completions" items={st.analysis.completions.slice(0, 12).map((c) => ({ key: c.kind + c.label, label: c.label, title: c.detail, onPick: () => { const add = c.insert ?? c.label, t = st.text; const base = /\w$/.test(t) && add.toLowerCase().startsWith(/\w+$/.exec(t)?.[0]?.toLowerCase() ?? "\0") ? t.replace(/\w+$/, "") : t + (t && !/[\s|(,=]$/.test(t) ? " " : ""); x.setText(base + add); ta.current?.focus(); } }))} />
      )}
    </div>
  );
}
