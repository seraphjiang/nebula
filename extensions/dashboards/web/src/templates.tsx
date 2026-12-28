import { useEffect, useState } from "preact/hooks";
import type { ExtensionContext } from "@nebula/sdk";
import { Alert, Button, Dialog, Select, Skeleton } from "@nebula/ui";
import { resolveType } from "./viz-adapter";
import { errText } from "../../../_shared/src/hooks";
import { COLS, layoutHeight } from "../../../_shared/src/models";
import { parseV2, type DashboardV2, type PanelV2, type TemplateAction, type TemplateContribution, type TemplateImpl, type TemplateReadiness } from "../../../_shared/src/panel-model";

export type Tpl = { c: TemplateContribution; impl?: TemplateImpl; ext: string };
const isAdmin = (ctx: ExtensionContext) => !!ctx.user?.scopes?.includes("admin") || !!ctx.user?.roles?.includes("admin");

/** A tiny picture of the panel layout, so cards tell dashboards apart at a glance. */
export function Thumb({ panels }: { panels: PanelV2[] }) {
  const rows = Math.max(layoutHeight(panels), 3), cw = 120 / COLS, rh = Math.min(10, 48 / rows);
  return (
    <svg class="db-thumb" viewBox="0 0 120 52" aria-hidden="true" preserveAspectRatio="xMidYMid meet">
      {panels.length === 0 && <rect x="1" y="1" width="118" height="50" rx="3" class="db-thumb-empty" />}
      {panels.slice(0, 24).map((q) => <rect key={q.id} x={q.x * cw + 1} y={q.y * rh + 2} width={Math.max(2, q.w * cw - 2)} height={Math.max(2, q.h * rh - 2)} rx="2" class="db-thumb-p" />)}
    </svg>
  );
}

/** "Start from a template": one card per dashboards.template contribution with a preview of its layout, what it shows and what it needs. Content comes from the contributor as data; nothing in it runs.
 *  X25.47: when the data is missing the card offers the install in a dialog (the source the template needs is preselected) and comes back to the card; the disabled button says why. */
export function Templates({ ctx, templates, busy, onUse, heading = "Start from a template" }: { ctx: ExtensionContext; templates: Tpl[]; busy: boolean; onUse: (t: Tpl) => void; heading?: string }) {
  const [info, setInfo] = useState<Record<string, { panels: PanelV2[]; ready: TemplateReadiness }>>({});
  const [rev, setRev] = useState(0); // bumped after an install: the readiness of every card is asked again
  const [inst, setInst] = useState<{ t: Tpl; a: TemplateAction } | null>(null);
  const [src, setSrc] = useState("");
  const [working, setWorking] = useState(false);
  const [problem, setProblem] = useState("");
  const [done, setDone] = useState("");
  useEffect(() => {
    let off = false;
    for (const t of templates) {
      if (!t.impl) continue;
      const impl = t.impl;
      void (async () => {
        try {
          const r = parseV2(((await impl.load()) as Record<string, unknown>) ?? {}) as { ok: boolean; dashboard?: DashboardV2 };
          const ready = impl.ready ? await impl.ready().catch((): TemplateReadiness => ({ ready: false, reason: "Could not check whether the data is there." })) : { ready: true };
          if (!off && r.ok && r.dashboard) setInfo((m) => ({ ...m, [t.c.id]: { panels: r.dashboard!.panels, ready } }));
        } catch (e) { if (!off) setInfo((m) => ({ ...m, [t.c.id]: { panels: [], ready: { ready: false, reason: errText(e) } } })); }
      })();
    }
    return () => { off = true; };
  }, [templates, rev]);
  if (templates.length === 0) return null;
  const open = (t: Tpl, a: TemplateAction) => { setInst({ t, a }); setSrc(a.install!.sources[0]!.id); setProblem(""); setDone(""); };
  const run = async () => {
    if (!inst?.a.install) return;
    setWorking(true); setProblem("");
    try { await inst.a.install.run(src); setDone(`Sample data installed for ${inst.t.c.title}. You can use the template now.`); setInst(null); setRev((n) => n + 1); }
    catch (e) { setProblem(errText(e)); }
    finally { setWorking(false); }
  };
  return (
    <section class="db-tpls" aria-label={heading} data-testid="db-templates">
      <h2 class="db-tpls-h">{heading}</h2>
      {done && <Alert tone="success"><span data-testid="db-tpl-done" role="status">{done}</span></Alert>}
      <ul class="db-tpl-list">
        {templates.map((t) => {
          const { c, impl } = t, i = info[c.id];
          const lacking = c.requires.filter((x) => resolveType(ctx, x).status !== "ok");
          const kinds = [...new Set((i?.panels ?? []).map((p) => p.viz.type.split(".").pop()))];
          const ok = !!impl && !!i?.ready.ready && lacking.length === 0;
          const why = ok ? "" : lacking.length > 0 ? `Needs ${lacking.join(", ")}.` : i && !i.ready.ready ? i.ready.reason ?? "" : "Loading the template.";
          const act = i?.ready.action;
          return (
            <li key={c.id} class="db-tpl" data-testid={`db-tpl-${c.id}`} data-ready={ok ? "true" : "false"}>
              <span class="db-tpl-prev">{i ? <Thumb panels={i.panels} /> : <Skeleton height="52px" />}</span>
              <span class="db-tpl-body"><strong>{c.title}</strong>{c.description && <span class="nb-hint">{c.description}</span>}
                {i && i.panels.length > 0 && <span class="nb-hint" data-testid={`db-tpl-meta-${c.id}`}>{i.panels.length} panels: {kinds.join(", ")}</span>}
                {lacking.length > 0 && <span class="nb-hint" data-testid={`db-tpl-needs-${c.id}`}>Needs {lacking.join(", ")}.</span>}
                {i && !i.ready.ready && <span class="nb-hint" id={`db-tpl-why-${c.id}`} data-testid={`db-tpl-reason-${c.id}`}>{i.ready.reason}</span>}</span>
              <span class="db-tpl-act">
                {lacking.length > 0 && (isAdmin(ctx) ? <Button size="sm" variant="outline" onClick={() => ctx.ui.navigate("/admin/extensions?q=" + encodeURIComponent(lacking[0]!))}>Find the extension</Button> : <span class="nb-hint">Ask an admin</span>)}
                {act && <Button size="sm" variant="outline" data-testid={`db-tpl-action-${c.id}`} onClick={() => (act.install?.sources.length ? open(t, act) : ctx.ui.navigate(act.route))}>{act.label}</Button>}
                <Button size="sm" variant="secondary" disabled={!ok || busy} title={why || undefined} aria-describedby={!ok && i && !i.ready.ready ? `db-tpl-why-${c.id}` : undefined} data-testid={`db-tpl-use-${c.id}`} onClick={() => onUse(t)}>Use template</Button>
              </span>
            </li>
          );
        })}
      </ul>
      <Dialog open={!!inst} onClose={() => !working && setInst(null)} title="Install sample data" description={inst?.a.install ? `${inst.t.c.title} needs ${inst.a.install.what}. Only sample objects are written; nothing else in the data source is touched.` : ""}
        actions={<><Button variant="ghost" disabled={working} onClick={() => setInst(null)}>Cancel</Button><Button loading={working} data-testid="db-tpl-install-go" onClick={() => void run()}>Install</Button></>}>
        {inst?.a.install && <Select label="Data source" data-testid="db-tpl-install-source" value={src} onChange={(e) => setSrc((e.currentTarget as HTMLSelectElement).value)} options={inst.a.install.sources.map((o) => ({ value: o.id, label: o.name }))} />}
        {working && <p class="nb-hint" role="status" data-testid="db-tpl-installing">Installing. This takes a few seconds.</p>}
        {problem && <Alert tone="danger"><span data-testid="db-tpl-install-error">{problem}</span></Alert>}
      </Dialog>
    </section>
  );
}
