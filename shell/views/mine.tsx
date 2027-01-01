// User > My extensions: what the admin approved, with an on/off switch per extension.
import type { HelpApi } from "@nebula/sdk";
import { ShellHelpLink } from "./helplink";
import { useMemo, useState } from "preact/hooks";
import { Alert as UiAlert, Badge, Button, Card, EmptyState, PageHeader, ToastProvider, useToast } from "@nebula/ui";
import { describeError, type Api } from "./api";
import { Alert, Fold, Loading, useAsync, useNarrow } from "./kit";
import { LoadError } from "./loaderror";
import type { Ext } from "./types";
import { bundleGroups, canToggle, isEnabled, myExtensions, signedBadge } from "./logic";
import { uiOps } from "./commands";

function Mine(p: { help?: () => HelpApi | undefined; api: Api; isAdmin: boolean; reload(): void; emit?(topic: string, v: unknown): void }) {
  const o = useMemo(() => uiOps(p.api), [p.api]);
  const list = useAsync(() => o.extensions().then(myExtensions), []);
  const { toast } = useToast();
  const narrow = useNarrow();
  const [busy, setBusy] = useState<string>();
  const [changed, setChanged] = useState(false);
  const toggle = async (id: string, name: string, on: boolean) => {
    setBusy(id);
    try {
      const e = await o.setMine(id, on);
      list.set((list.data ?? []).map((x) => (x.id === id ? e : x)));
      setChanged(true);
      toast({ title: `${name} ${on ? "enabled" : "disabled"}`, variant: "success" });
    } catch (err) { toast({ title: `Could not change ${name}`, description: describeError(err), variant: "error" }); }
    finally { setBusy(undefined); }
  };
  return (
    <div class="nbv" data-view="my-extensions">
      <PageHeader title="My extensions" description="Extensions your administrator approved. Turn on the ones you want." actions={<ShellHelpLink help={p.help} topic="extensions" section="mine" />} />
      {changed && <UiAlert tone="info" actions={<Button size="sm" onClick={p.reload}>Reload now</Button>}>Your changes apply after the page reloads.</UiAlert>}
      {/* X25.p34-3: Your settings sit below every card (25 cards is about 2,000 px), so a link at the top jumps there */}
      {!list.error && (list.data ?? []).length > 0 && <p style="margin:0 0 8px"><Button variant="outline" data-testid="mine-settings-link" onClick={(ev) => { const h = ((ev.currentTarget as HTMLElement).getRootNode() as Document | ShadowRoot).querySelector<HTMLElement>("#mine-settings-h"); h?.scrollIntoView({ block: "start" }); h?.focus(); }}>Go to your settings</Button></p>}
      {list.error ? <LoadError a={list} /> : list.loading && !list.data ? <Loading rows={5} /> : (list.data ?? []).length === 0 ? (
        <EmptyState icon="puzzle" title="No extensions yet"
          description={p.isAdmin ? "No extensions have been approved for you yet. Install and approve some under Extensions." : "No extensions have been approved for you yet. Ask an administrator."} />
      ) : (
        <>
        {list.data!.length > 1 && list.data!.every((e) => !e.verified) && <p class="nbv-note" data-testid="mine-unsigned-note"><span class="nb-dot" data-tone="warning" aria-hidden="true" />None of these extensions is signed by a trusted publisher.</p>}
        {(() => {
          // X25.23: on a phone the extensions of one publisher fold into one collapsed group
          const grid = (rs: Ext[]) => (
        <div class="nbv-ext-grid">
          {rs.map((e) => {
            const name = e.name || e.id;
            const fixed = !canToggle(e);
            const lid = "sw-" + e.id.replace(/[^a-z0-9]/gi, "-");
            return (
              <Card key={e.id} title={<span>{name} <span class="nb-muted nb-num" style="font-weight:400">{e.version}</span></span>}
                actions={<label class="nb-switch-row" for={lid}>
                  <input id={lid} type="checkbox" role="switch" class="nb-switch" data-testid={`enable-${e.id}`} checked={isEnabled(e)} disabled={fixed || busy === e.id}
                    onChange={(ev) => toggle(e.id, name, (ev.target as HTMLInputElement).checked)} />
                  <span>{fixed ? "Always on" : isEnabled(e) ? "On" : "Off"}<span class="nb-sr"> for {name}</span></span></label>}>
                <div data-ext={e.id}>
                  {e.manifest?.description && <p style="margin:0">{e.manifest.description}</p>}
                  <div class="nbv-ext-meta">
                    {(e.verified || !list.data!.every((x) => !x.verified) || list.data!.length < 2) && <Badge tone={signedBadge(e.verified).tone}>{signedBadge(e.verified).text}</Badge>}
                    {e.policy === "required" && <Badge tone="primary">Required by your admin</Badge>}
                    {e.policy === "default-on" && <Badge>On by default</Badge>}
                  </div>
                  <span class="nbv-sub">{e.id}{e.publisher ? ` by ${e.publisher}` : ""}</span>
                </div>
              </Card>
            );
          })}
        </div>
          );
          if (!narrow) return grid(list.data!);
          const b = bundleGroups(list.data!, (e) => e);
          return <>{b.loose.length > 0 && grid(b.loose)}{b.groups.map((g) => <Fold key={g.key} title={g.label} count={g.items.length} testId={`group-${g.key}`}>{grid(g.items)}</Fold>)}</>;
        })()}
        </>
      )}
      {!list.error && (list.data ?? []).length > 0 && <MySettings api={p.api} emit={p.emit} />}
    </div>
  );
}

/** X25.p33-1: the settings that belong to each person ("You change yours") are changed here, by whoever they are, not only on the administrators' Settings page. */
function MySettings(p: { api: Api; emit?(topic: string, v: unknown): void }) {
  const m = useAsync(() => import("./extsettings"), []);
  if (!m.data) return null;
  const E = m.data.ExtSettings;
  return (
    <section class="nbv-mysettings" data-testid="mine-settings" aria-labelledby="mine-settings-h">
      <h2 id="mine-settings-h" tabIndex={-1} class="nbv-h2" style="margin:24px 0 4px;font-size:var(--nb-text-lg)">Your settings</h2>
      <p class="nbv-muted" style="margin:0 0 8px">Settings your extensions let each person choose. Only you see and change yours.</p>
      <E api={p.api} mine emit={p.emit} />
    </section>
  );
}

export function MyExtensions(p: { help?: () => HelpApi | undefined; api: Api; isAdmin: boolean; reload(): void; emit?(topic: string, v: unknown): void }) {
  return <ToastProvider><Mine {...p} /></ToastProvider>;
}
