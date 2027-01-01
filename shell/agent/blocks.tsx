// Generative UI: `ui_block` events render through a fixed catalog. Props are validated against the component's schema
// first; invalid props or unknown components fall back to a JSON view. Everything renders as Preact text nodes (no HTML
// injection, no dangerouslySetInnerHTML), links only http(s). Extension components mount inside their own shadow root.
import type { ComponentChildren } from "preact";
import { maskSecrets } from "../automation/mask";
import { useEffect, useRef, useState } from "preact/hooks";
import { Badge, Button, Card, ToolCallCard, type BlockRenderers } from "@nebula/ui";
import type { HostRegistry } from "../../packages/sdk/src/host";
import { digestOf, type ActionHost, type ActionSpec } from "./actions";
import { validate } from "./schema";
import { trusted } from "./trusted";

export const safeUrl = (u: unknown): string | undefined => {
  if (typeof u !== "string" || u.length > 2048) return undefined;
  try { const x = new URL(u); return x.protocol === "https:" || x.protocol === "http:" ? x.href : undefined; } catch { return undefined; }
};
const text = (v: unknown): string => (typeof v === "string" ? v : v === null || v === undefined ? "" : typeof v === "object" ? JSON.stringify(v) : String(v));

interface CatalogEntry { schema: Record<string, unknown>; render(p: any): ComponentChildren }
const MAX_ROWS = 200;

export const catalog: Record<string, CatalogEntry> = {
  stat: {
    schema: { type: "object", required: ["label", "value"], properties: { label: { type: "string", maxLength: 120 }, hint: { type: "string", maxLength: 200 } } },
    render: (p) => <Card title={text(p.label)}><div style="font-size:24px;font-weight:600">{text(p.value)}</div>{p.hint && <div class="nb-hint">{text(p.hint)}</div>}</Card>,
  },
  callout: {
    schema: { type: "object", required: ["text"], properties: { text: { type: "string", maxLength: 4000 }, title: { type: "string", maxLength: 120 }, tone: { enum: ["neutral", "primary", "success", "warning", "danger"] } } },
    render: (p) => <Card title={p.title ? <><Badge tone={p.tone ?? "neutral"}>{text(p.tone ?? "note")}</Badge> {text(p.title)}</> : undefined}><span style="white-space:pre-wrap">{text(p.text)}</span></Card>,
  },
  table: {
    schema: { type: "object", required: ["columns", "rows"], properties: { title: { type: "string", maxLength: 120 }, columns: { type: "array", maxItems: 20, items: { type: "string" } }, rows: { type: "array", maxItems: 2000, items: { type: "array", maxItems: 20 } } } },
    render: (p) => (
      <div style="overflow:auto">
        <table class="nb-table"><caption class="nb-hint">{text(p.title)}</caption>
          <thead><tr>{p.columns.map((c: unknown, i: number) => <th key={i}>{text(c)}</th>)}</tr></thead>
          <tbody>{p.rows.slice(0, MAX_ROWS).map((r: unknown[], i: number) => <tr key={i}>{r.map((c, j) => <td key={j}>{text(c)}</td>)}</tr>)}</tbody>
        </table>
        {p.rows.length > MAX_ROWS && <div class="nb-hint">{p.rows.length - MAX_ROWS} more rows not shown</div>}
      </div>),
  },
  kv: {
    schema: { type: "object", required: ["items"], properties: { items: { type: "array", maxItems: 100, items: { type: "object", required: ["key"] } } } },
    render: (p) => <dl style="margin:0;display:grid;grid-template-columns:auto 1fr;gap:2px 12px">{p.items.map((it: { key: unknown; value: unknown }, i: number) => <><dt key={"k" + i} class="nb-hint">{text(it.key)}</dt><dd key={"v" + i} style="margin:0">{text(it.value)}</dd></>)}</dl>,
  },
  link_list: {
    schema: { type: "object", required: ["links"], properties: { links: { type: "array", maxItems: 50, items: { type: "object", required: ["title", "url"] } } } },
    render: (p) => <ul style="margin:0;padding-left:18px">{p.links.map((l: { title: unknown; url: unknown }, i: number) => {
      const u = safeUrl(l.url);
      return <li key={i}>{u ? <a class="nb-link" href={u} target="_blank" rel="noopener noreferrer">{text(l.title)}</a> : <span>{text(l.title)} <span class="nb-hint">(link blocked)</span></span>}</li>;
    })}</ul>,
  },
  json: { schema: {}, render: (p) => <pre style="margin:0;white-space:pre-wrap;overflow:auto;font-family:var(--nb-mono);font-size:12px">{JSON.stringify(p?.value ?? p, null, 2)}</pre> },
};


function Safe(p: { name: string; props: unknown; children: () => ComponentChildren }) {
  try { return <>{p.children()}</>; }
  catch (e) { return <ToolCallCard name={`ui:${p.name}`} input={p.props} status="error" error={{ message: "Could not render: " + (e as Error).message }} />; }
}

/** An extension-contributed component: validated, then mounted into its own shadow root. */
function ExtBlock(p: { def: ReturnType<HostRegistry["components"]["get"]> & object; props: unknown }) {
  const host = useRef<HTMLDivElement>(null);
  useEffect(() => {
    const el = host.current; if (!el) return;
    const root = el.attachShadow({ mode: "closed" });
    const ac = new AbortController();
    let d: { dispose(): void } | void;
    try {
      d = p.def.mount({ root, route: { path: "", params: {}, query: new URLSearchParams() }, theme: { mode: "light", subscribe: () => ({ dispose() {} }) }, signal: ac.signal, props: p.props } as never);
    } catch (e) { root.textContent = "Component failed: " + (e as Error).message; }
    return () => { ac.abort(); try { d?.dispose(); } catch { /* ignore */ } };
  }, []);
  return <div ref={host} data-ext-block={p.def.key} />;
}

type Phase = "pending" | "running" | "done" | "error" | "dismissed" | "expired";

/** `frontend_action` block: shows the proposal and runs it only after the user clicks, unless the action is declared safe. */
export function FrontendActionBlock(p: { props: unknown; actions: ActionHost; id?: string; scope?: string; live?: boolean }) {
  const pr = (p.props ?? {}) as { actionId?: unknown; input?: unknown; reason?: unknown };
  const chk = p.actions.check(pr.actionId, pr.input);
  // The identity of this block: session, turn and tool call id (provider call ids repeat across sessions and turns, R118-02), else the props object.
  const key: object | string | undefined = typeof p.id === "string" && p.id ? `b:${p.scope ?? ""}:${p.id}` : typeof p.props === "object" && p.props !== null ? (p.props as object) : undefined;
  const digest = digestOf(pr.actionId, pr.input); // a different proposal under the same key never reuses an outcome
  const before = key ? p.actions.outcomes.get(key, digest) : undefined;
  // Only a block of the live stream may start by itself. One replayed from history (a reload, a new tab, a reconnect) that has no record is
  // expired: it shows the proposal and runs only when the person clicks Run again (R118-03).
  const live = p.live !== false;
  // A block that ran, failed or was dismissed before shows that again; one that was only running is not running any more (the page changed): ask again.
  const start: Phase = before && before.phase !== "running" && (live || before.phase !== "pending") ? (before.phase as Phase) : live ? "pending" : "expired";
  const [phase, setPhaseRaw] = useState<Phase>(start);
  const [out, setOut] = useState<string>(before?.out ?? "");
  const setPhase = (ph: Phase, o?: string) => { setPhaseRaw(ph); if (key && ph !== "pending" && ph !== "expired") p.actions.outcomes.set(key, { phase: ph, out: o ?? out, digest }); };
  const ac = useRef(new AbortController());
  const started = useRef(false);
  const run = async (spec: ActionSpec) => {
    if (started.current) return;
    started.current = true;
    setPhase("running");
    try { const r = await p.actions.run(spec, pr.input, ac.current.signal); const o = text(maskSecrets(r)); setOut(o); setPhase("done", o); }
    catch (e) { const o = (e as Error).message ?? String(e); setOut(o); setPhase("error", o); }
  };
  // A safe action runs by itself once per block (a remount shows the earlier outcome) and at most MAX_AUTO_PER_TURN times per turn.
  useEffect(() => {
    if (live && chk.ok && chk.spec.safe && !before) {
      if (p.actions.takeAuto()) void run(chk.spec);
      else if (key) p.actions.outcomes.set(key, { phase: "pending", out: "", digest }); // over the limit: it waits for a click, also after a remount
    }
    return () => ac.current.abort();
  }, []);
  if (!chk.ok) {
    return <div class="nb-approval" role="alert" data-frontend-action="blocked"><strong>Blocked action.</strong> <span>{chk.error}</span></div>;
  }
  const spec = chk.spec;
  return (
    <div class="nb-approval" role="group" aria-label={`Proposed action: ${spec.title}`} data-frontend-action={phase} data-action-id={spec.id}>
      <div><strong>The agent wants to:</strong> {spec.title} <code>{spec.id}</code></div>
      {typeof pr.reason === "string" && pr.reason && <div class="nb-hint">{pr.reason.slice(0, 500)}</div>}
      <pre aria-label="Input">{JSON.stringify(maskSecrets(pr.input ?? {}), null, 2)}</pre>
      {phase === "pending" && chk.spec.safe && <div class="nb-hint">This action is read only, but the limit of automatic actions for one turn is used up. Run it if you want it.</div>}
      {phase === "pending" && <div style="display:flex;gap:8px">
        <Button size="sm" onClick={trusted(() => run(spec))}>Run</Button>
        <Button size="sm" variant="outline" onClick={() => setPhase("dismissed")}>Dismiss</Button></div>}
      {phase === "expired" && <div><div class="nb-hint" data-testid="action-expired">This proposal is from earlier in the conversation and has expired. Nothing ran. Run it again only if you still want it.</div>
        <div style="display:flex;gap:8px"><Button size="sm" onClick={trusted(() => run(spec))}>Run again</Button></div></div>}
      {phase === "running" && <Badge tone="primary">running</Badge>}
      {phase === "done" && <div><Badge tone="success">done</Badge> <span class="nb-hint">{out ? out.slice(0, 300) : "It ran earlier in this conversation. The result is not kept."}</span>
        {out.length > 300 && <details><summary class="nb-hint">Result</summary><pre aria-label="Result" style="max-height:240px;overflow:auto;white-space:pre-wrap">{out.slice(0, 4000)}</pre></details>}</div>}
      {phase === "error" && <div role="alert"><Badge tone="danger">failed</Badge> <span class="nb-hint">{out ? out.slice(0, 300) : "It failed earlier in this conversation."}</span></div>}
      {phase === "dismissed" && <Badge>dismissed</Badge>}
    </div>
  );
}

/** Builds the BlockRenderers map for ChatPanel: catalog + extension components + frontend_action. Unknown names fall back to JSON in ChatPanel. */
export function makeBlockRenderers(registry: Pick<HostRegistry, "components">, actions: ActionHost): BlockRenderers {
  const out: BlockRenderers = {};
  for (const [name, c] of Object.entries(catalog)) {
    out[name] = (props) => {
      const errs = validate(c.schema, props, "props");
      if (errs.length) return <ToolCallCard name={`ui:${name}`} input={props} status="error" error={{ message: "Invalid props: " + errs.slice(0, 3).join("; ") }} />;
      return <Safe name={name} props={props}>{() => c.render(props)}</Safe>;
    };
  }
  for (const def of registry.components.values()) {
    out["ext:" + def.key] = (props) => {
      const errs = validate(def.propsSchema, props, "props");
      return errs.length ? <ToolCallCard name={`ui:${def.key}`} input={props} status="error" error={{ message: "Invalid props: " + errs.slice(0, 3).join("; ") }} /> : <ExtBlock def={def} props={props} />;
    };
  }
  out.frontend_action = (props, meta) => <FrontendActionBlock props={props} actions={actions} id={meta?.id} scope={meta?.scope} live={meta?.live} />;
  return out;
}
export const componentNames = (registry: Pick<HostRegistry, "components">) => [...Object.keys(catalog), "frontend_action", ...[...registry.components.keys()].map((k) => "ext:" + k)];
