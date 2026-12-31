import { useEffect, useMemo, useState } from "preact/hooks";
import { Alert, Button, Card, EmptyState, Icon, PageHeader, Skeleton, Tabs } from "@nebula/ui";
import { ErrorState } from "@nebula/ui/data";
import { HelpLink } from "../../../_shared/src/help-link";
import { checklist, subjects, type Check } from "./model";
import { Matrix, type Pick } from "./matrix";
import { SubjectPanel } from "./subject-panel";
import { Groups } from "./groups";
import { Roles } from "./roles";
import { Identities } from "./identities";
import { Approvals } from "./approvals";
import type { ApprovalsApi } from "./approvals-model";
import { Notifications } from "./notifications";
import type { NotifyApi } from "./notifications-model";
import { useStore } from "./common";
import type { Store } from "./store";

export type Tab = "matrix" | "groups" | "roles" | "identities" | "approvals" | "notifications";
const TAB_NAME: Record<Tab, string> = { matrix: "Who can do what", groups: "Groups", roles: "Roles", identities: "Service identities", approvals: "Approvals", notifications: "Notifications" };
const DISMISS = "nebula.access.checklist.dismissed";
const dismissed = () => { try { return localStorage.getItem(DISMISS) === "1"; } catch { return false; } };
const setDismissed = (v: boolean) => { try { if (v) localStorage.setItem(DISMISS, "1"); else localStorage.removeItem(DISMISS); } catch { /* no storage: the list comes back on the next visit */ } };

function Checklist({ items, onGo, onHide }: { items: Check[]; onGo: (t: Tab) => void; onHide: () => void }) {
  const left = items.filter((i) => !i.done).length;
  return (
    <Card title={left ? `Set up access: ${left} of ${items.length} to do` : "Access is set up"} actions={<Button variant="ghost" size="sm" data-testid="checklist-hide" onClick={onHide}>Hide</Button>}>
      {left === 1 && <p class="ac-note" data-testid="checklist-done-count">{items.length - 1} of {items.length} are done.</p>}
      <ul class="ac-check" data-testid="checklist">{items.filter((i) => left !== 1 || !i.done).map((i) => (
        <li key={i.id} data-done={i.done ? "yes" : "no"} data-testid={`check-${i.id}`}>
          <Icon name={i.done ? "check" : "alert-circle"} size={16} />
          <span class="ac-check-t"><strong>{i.title}</strong><span class="ac-why">{i.done ? "Done. " : ""}{i.detail}</span></span>
          {!i.done && <Button size="sm" variant="outline" data-testid={`check-go-${i.id}`} onClick={() => onGo(i.tab)}>{`Go to ${TAB_NAME[i.tab]}`}</Button>}
        </li>
      ))}</ul>
    </Card>
  );
}

export function AccessApp({ x, tab, onTab, go, approvals, notify, focus }: { x: Store; tab: Tab; onTab: (t: Tab) => void; go?: (path: string) => void; approvals?: ApprovalsApi; notify?: NotifyApi; focus?: string }) {
  const st = useStore(x);
  const { mode, pick, group, identity } = st.ui;
  const setMode = (m: "person" | "resource") => x.setUi({ mode: m });
  const setPick = (p: Pick | null) => x.setUi({ pick: p });
  const setGroup = (g: string) => x.setUi({ group: g });
  const setIdentity = (i: string) => x.setUi({ identity: i });
  const [hidden, setHidden] = useState(dismissed());
  const [removed, setRemoved] = useState("");
  useEffect(() => { void x.load(); }, [x]);
  const { dir, actor, busy } = st;
  const subject = useMemo(() => (pick ? subjects(dir).find((s) => s.kind === pick.kind && s.id === pick.id) ?? null : null), [dir, pick]);
  const items = useMemo(() => checklist(dir), [dir]);

  const matrix = (
    <>
    {removed && <Alert tone="success"><span role="status" data-testid="person-removed">{removed}</span></Alert>}
    <div class="ac-split">
      <Matrix dir={dir} picked={pick} onPick={setPick} mode={mode} onMode={setMode} />
      {subject && <SubjectPanel go={go} routes={notify ? () => notify.policy().then((p) => p.receivers.some((r) => r.recipients?.length)) : undefined} x={x} dir={dir} actor={actor} subject={subject} busy={busy} onClose={() => setPick(null)} onRemoved={(n) => setRemoved(`Removed ${n}. What they owned that others use was handed over; what was only theirs is erased.`)} />}
    </div>
    </>
  );
  return (
    <div class="ac-page" data-testid="access">
      <PageHeader title="Access" description="Who can do what in this workspace. Give people and groups roles, and see what each role allows."
        actions={<><HelpLink topic="access" section="matrix" />{hidden && <Button variant="outline" size="sm" data-testid="checklist-show" onClick={() => { setHidden(false); setDismissed(false); }}>Setup checklist</Button>}</>} />
      {st.error?.code === "not_implemented" ? (
        <div data-testid="access-unavailable"><EmptyState icon="lock" title="Sign-in is not enabled on this server" description="Access is managed through people who sign in, and this server runs without sign-in. Ask your administrator to turn it on, then come back here." /></div>
      ) : st.error && (st.error.code === "forbidden" || st.error.code === "insufficient_scope") && st.loaded ? (
        <div data-testid="access-no-longer"><EmptyState icon="lock" title="You are no longer an administrator" description="Another administrator can give it back. Until then you can use the rest of the workspace as before." actions={<Button data-testid="access-home" onClick={() => (go ? go("/") : window.location.assign("/"))}>Go Home</Button>} /></div>
      ) : st.error ? <ErrorState title="Could not load access" message={st.error.text} retryAfter={st.error.retryAfter} onRetry={() => void x.load()} retrying={st.loading} testId="load-error" />
        : !st.loaded ? <div data-testid="loading"><Skeleton lines={6} /></div> : (
          <>
            {!hidden && tab === "matrix" && !subject && <Checklist items={items} onGo={onTab} onHide={() => { setHidden(true); setDismissed(true); }} />}
            {st.truncated && <Alert tone="info">Only the first 200 data sources are listed.</Alert>}
            <div class="ac-tabs"><Tabs label="Access" value={tab} onChange={(t) => onTab(t as Tab)} tabs={[
              { id: "matrix", label: "Who can do what", content: matrix },
              { id: "groups", label: "Groups", content: <Groups x={x} dir={dir} actor={actor} busy={busy} selected={group} onSelect={setGroup} /> },
              { id: "roles", label: "Roles", content: <Roles x={x} dir={dir} actor={actor} busy={busy} /> },
              { id: "identities", label: "Service identities", content: <Identities svc={st.svc} actor={actor} x={x} dir={dir} identities={st.identities} busy={busy} selected={identity} onSelect={setIdentity} /> },
              ...(approvals ? [{ id: "approvals", label: "Approvals", content: <Approvals api={approvals} names={st.identities} focus={focus} go={go} /> }] : []),
              ...(notify ? [{ id: "notifications", label: "Notifications", content: <Notifications api={notify} go={go} /> }] : []),
            ]} /></div>
          </>
        )}
    </div>
  );
}
