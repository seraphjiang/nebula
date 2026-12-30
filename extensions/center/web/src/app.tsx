// The Extension center page: a status bar that says whether this instance serves a center, then Publishers, Submit, Review (administrators) and Published.
import { useEffect, useState } from "preact/hooks";
import { Alert, Badge, Button, PageHeader, Tabs } from "@nebula/ui";
import { HelpLink } from "../../../_shared/src/help-link";
import type { Nav } from "./common";
import { MyAccount, PublisherTable } from "./publishers";
import { PublishedView } from "./published";
import { ReviewView } from "./review";
import { SubmitView } from "./submit";
import { keyLine, said, statusLine, type CenterStatus, type Publisher } from "./model";
import type { Api } from "./store";

export type Tab = "publishers" | "submit" | "review" | "published";
export const TABS: Tab[] = ["publishers", "submit", "review", "published"];

export function StatusBar({ status }: { status: CenterStatus }) {
  const l = statusLine(status);
  const tone = l.tone === "neutral" || l.tone === "primary" ? "info" : l.tone;
  return (
    <div data-testid="center-status" data-kind={status.kind}>
      <Alert tone={tone} title={l.title}><span data-testid="center-status-text">{l.text}</span></Alert>
      {status.kind === "on" && status.info?.indexKey && (
        <p class="ce-note ce-key" data-testid="index-key">Index key to pin on other instances (id <code class="ce-code">{status.info.indexKeyId}</code>): <code class="ce-code ce-break">{keyLine(status.info.indexKey)}</code></p>
      )}
    </div>
  );
}

/** X25 first-run bar: an instance that does not publish yet. The three states of the center in one card: install what you need now, publishing (off), review (nothing waits). The main action is on the first. */
function OffCard({ admin, nav }: { admin: boolean; nav?: Nav }) {
  return (
    <section class="ce-first" data-testid="center-first" aria-labelledby="ce-first-h">
      <h2 id="ce-first-h" class="ce-first-h">Nothing is published from here yet</h2>
      <p class="ce-first-lead">An extension center lets this instance publish extensions to other instances and lets administrators review what people submit. It is switched off on this instance, so there is nothing to publish, review or withdraw yet.</p>
      <ol class="ce-steps" data-testid="center-states">
        <li class="ce-step"><h3>Install what you need</h3>
          <p>Extensions for this instance come from the Store on the Extensions page. You do not need publishing for that.</p>
          {admin && nav ? <Button size="sm" onClick={() => nav.go("/admin/extensions")} data-testid="center-store">Open the Store</Button> : <p class="ce-note">An administrator installs extensions from the Store.</p>}</li>
        <li class="ce-step"><h3>Publish to other instances</h3>
          <p data-testid="center-state-publish">Publishing is off. Your operator switches it on. After that, administrators invite publishers, and a publisher submits a package.</p></li>
        <li class="ce-step"><h3>Review what is submitted</h3>
          <p data-testid="center-state-review">Nothing is waiting, because publishing is off. Once it is on, each submission waits here until an administrator approves it, and an approved version can be withdrawn later.</p></li>
      </ol>
    </section>
  );
}

export function CenterApp({ api, nav, admin, tab: first }: { api: Api; nav?: Nav; admin: boolean; tab: string }) {
  const [tab, setTab] = useState(first); // the tab is page state: the keyboard focus stays on the tab bar when it changes
  const [status, setStatus] = useState<CenterStatus>({ kind: "checking" });
  const [me, setMe] = useState<Publisher | null>(null);
  const [meLoaded, setMeLoaded] = useState(false);
  const probe = async () => {
    let on = true;
    try {
      const info = admin ? await api.info() : undefined;
      if (info && info.enabled === false) { setStatus({ kind: "off" }); on = false; } // X25.p14-8b: an instance without a center answers 200 enabled:false, so asking logs no error
      else setStatus({ kind: "on", info });
    } catch (e) {
      const x = said(e);
      if (x.code === "center_disabled") { setStatus({ kind: "off" }); on = false; } else setStatus({ kind: "error", text: x.text });
    }
    if (!on) { setMeLoaded(true); return; }
    try { setMe(await api.me()); } catch (e) {
      const x = said(e);
      if (x.status !== 404) { if (x.code === "center_disabled") setStatus({ kind: "off" }); else setStatus((s) => (s.kind === "on" ? s : { kind: "error", text: x.text })); }
      setMe(null);
    }
    setMeLoaded(true);
    if (!admin) setStatus((s) => (s.kind === "checking" ? { kind: "on" } : s));
  };
  useEffect(() => { void probe(); }, []);
  const current: Tab = (TABS as string[]).includes(tab) && (tab !== "review" || admin) ? (tab as Tab) : "publishers";
  const off = status.kind === "off";
  const refused = tab === "review" && !admin;
  const tabs = [
    { id: "publishers", label: "Publishers", content: <div class="ce-stack" data-testid="tab-publishers">{admin && <PublisherTable api={api} onChanged={() => void probe()} />}<MyAccount api={api} me={me} loaded={meLoaded} onChange={(p) => { setMe(p); void probe(); }} standalone={!admin} /></div> },
    { id: "submit", label: "Submit", content: <div data-testid="tab-submit"><SubmitView api={api} me={me} loaded={meLoaded} nav={{ go: () => setTab("publishers") }} /></div> },
    ...(admin ? [{ id: "review", label: "Review", content: <div data-testid="tab-review"><ReviewView api={api} me={me} /></div> }] : []),
    { id: "published", label: "Published", content: <div data-testid="tab-published"><PublishedView api={api} admin={admin} /></div> },
  ];
  return (
    <div class="ce-page" data-testid="center">
      <PageHeader title="Publish extensions" description="The extension center: publish extensions to other instances, review what is submitted, and withdraw versions when you must." actions={<><Badge tone={admin ? "primary" : "neutral"}>{admin ? "Administrator" : "Publisher"}</Badge><HelpLink topic="center" section="status" /></>} />
      <StatusBar status={status} />
      {off && <OffCard admin={admin} nav={nav} />}
      {refused && <div data-testid="review-denied"><Alert tone="warning" title="Only administrators review submissions"><span>You can submit packages and manage your own versions. Reviews are done by an administrator.</span></Alert></div>}
      {off || status.kind === "checking" ? null : <Tabs label="Extension center" value={current} onChange={setTab} tabs={tabs} />}
    </div>
  );
}
