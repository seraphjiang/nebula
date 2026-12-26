// User > My extensions: what the admin approved, with an on/off switch per extension.
import { useMemo, useState } from "preact/hooks";
import { Badge, Button, Card, ToastProvider, useToast } from "@nebula/ui";
import { describeError, type Api } from "./api";
import { Alert, useAsync } from "./kit";
import { canToggle, isEnabled, myExtensions, signedBadge } from "./logic";
import { ops } from "./ops";

function Mine(p: { api: Api; isAdmin: boolean; reload(): void }) {
  const o = useMemo(() => ops(p.api), [p.api]);
  const list = useAsync(() => o.extensions().then(myExtensions), []);
  const { toast } = useToast();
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
      <h2>My extensions</h2>
      <p class="nbv-muted">Extensions your administrator approved. Turn on the ones you want.</p>
      {changed && <div class="nbv-alert nbv-info" role="status">Your changes apply after the page reloads. <Button size="sm" onClick={p.reload}>Reload now</Button></div>}
      {list.error ? <Alert>{list.error}</Alert> : list.loading && !list.data ? <p role="status">Loading...</p> : (list.data ?? []).length === 0 ? (
        <p class="nbv-muted">No extensions have been approved for you yet.{p.isAdmin ? " Install and approve some under Extensions." : " Ask an administrator."}</p>
      ) : (
        <div style="display:grid;gap:12px">
          {list.data!.map((e) => {
            const name = e.name || e.id;
            const fixed = !canToggle(e);
            const lid = "sw-" + e.id.replace(/[^a-z0-9]/gi, "-");
            return (
              <Card key={e.id} title={<span>{name} <span class="nbv-muted">{e.version}</span></span>}
                actions={<label class="nbv-check" for={lid} style="margin:0">
                  <input id={lid} type="checkbox" role="switch" checked={isEnabled(e)} disabled={fixed || busy === e.id}
                    onChange={(ev) => toggle(e.id, name, (ev.target as HTMLInputElement).checked)} />
                  <span>{fixed ? "Always on" : isEnabled(e) ? "On" : "Off"}<span class="nb-sr"> for {name}</span></span></label>}>
                <div data-ext={e.id}>
                  {e.manifest?.description && <p>{e.manifest.description}</p>}
                  <Badge tone={signedBadge(e.verified).tone}>{signedBadge(e.verified).text}</Badge>{" "}
                  {e.policy === "required" && <Badge tone="primary">Required by your admin</Badge>}
                  {e.policy === "default-on" && <Badge>On by default</Badge>}
                  <span class="nbv-sub">{e.id}{e.publisher ? ` by ${e.publisher}` : ""}</span>
                </div>
              </Card>
            );
          })}
        </div>
      )}
    </div>
  );
}

export function MyExtensions(p: { api: Api; isAdmin: boolean; reload(): void }) {
  return <ToastProvider><Mine {...p} /></ToastProvider>;
}
