// Admin > Extensions: installed list, store, revocations, audit log, settings (unsigned policy, trusted keys).
import { looksSecret, SECRET_KEY_TEXT } from "../../extensions/_shared/src/plain";
import { hasOwnKit } from "../kitmode";
import { useEffect, useMemo, useState } from "preact/hooks";
import { RowMenu } from "@nebula/ui/data";
import { Alert as UiAlert, Badge, Button, Dialog, EmptyState, Icon, Input, PageHeader, Select, Table, Tabs, ToastProvider, useToast } from "@nebula/ui";
import { describeError, type Api } from "./api";
import { Alert, Confirm, Fold, Loading, NoClickActions, PermList, useAsync, useNarrow } from "./kit";
import { LoadError } from "./loaderror";
import { scanModeNotice, scanSentence } from "./scan";
import { bundleGroups, formatTime, isFirstPartyId, needsAction, permDiff, safeActionsOf, signedBadge, stateBadge, storeCategories } from "./logic";
import type { HelpApi } from "@nebula/sdk";
import { ShellHelpLink } from "./helplink";
import { type Ops } from "./ops";
import { uiOps } from "./commands";
import { compareVersions } from "./centerlogic";
import { AddCenterDialog, CenterReview, CenterUpdateDialog, CentersPanel, useCenterReview, useCenters } from "./centers";
import { InstallDeps, RemoveDeps, installOptions, removeOptions, useInstallPlan, useRemovePlan } from "./deps";
import { POLICIES, type CenterOffer, type Ext, type ExtVersions, type Policy, type StoreEntry } from "./types";

type Row = { e: Ext; v: ExtVersions | null };
const label = (e: { name?: string; id: string }) => e.name || e.id;
const POLICY_SHORT: Record<Policy, string> = { blocked: "Blocked", "opt-in": "Opt-in", "default-on": "On by default", required: "Required" };
const APPROVE_POLICIES = POLICIES.filter((p) => p !== "blocked");
const POLICY_HELP: Record<Policy, string> = {
  blocked: "Blocked: nobody can use it",
  "opt-in": "Opt-in: users turn it on themselves",
  "default-on": "Default on: on for everyone, users may turn it off",
  required: "Required: on for everyone, cannot be turned off",
};

/** Runs an action with a busy flag and inline error; returns true when it succeeded. */
// X25.31: the granted permissions as one short line (first two, then "+n"), so the wide table says something in the space right of the name; phones keep the two column cards
export const permsText = (g?: string[]) => !g || g.length === 0 ? "No permissions" : g.length <= 2 ? g.join(", ") : `${g.slice(0, 2).join(", ")} +${g.length - 2}`;
function useAction() {
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string>();
  return { busy, error, clear: () => setError(undefined),
    async run(fn: () => Promise<unknown>): Promise<boolean> {
      setBusy(true); setError(undefined);
      try { await fn(); return true; } catch (e) { setError(describeError(e)); return false; } finally { setBusy(false); }
    } };
}

function ScanNote(p: { sec: Ext["security"]; phase?: "before-install" | "review"; mode?: string }) {
  const l = scanSentence(p.sec, p.phase ?? "review", p.mode);
  return <p class="nbv-note nbv-note-scan" data-testid="scan-note" data-tone={l.tone}>{l.tone !== "neutral" && <span class="nb-dot" data-tone={l.tone} aria-hidden="true" />}{l.text}</p>;
}

function ApproveDialog(p: { ext: Ext; o: Ops; onClose(): void; onDone(msg: string): void }) {
  const { ext } = p;
  const [policy, setPolicy] = useState<Policy>(ext.policy === "blocked" ? "opt-in" : ext.policy);
  const act = useAction();
  const pending = ext.pendingPermissions ?? [];
  const requested = ext.requestedPermissions ?? [];
  return (
    <Dialog open onClose={p.onClose} title={`Review and approve ${label(ext)}`} description={`Version ${ext.version} by ${ext.publisher || "an unknown publisher"}.`}
      actions={<Confirm busy={act.busy} onCancel={p.onClose} ok="Approve and grant" onOk={async () => {
        if (await act.run(() => p.o.approve(ext.id, policy, pending))) p.onDone(`${label(ext)} approved (${policy}).`);
      }} />}>
      <p><Badge tone={signedBadge(ext.verified).tone}>{signedBadge(ext.verified).text}</Badge></p>
      <ScanNote sec={ext.security} />
      <h3 id="perm-h">Permissions it asks for</h3>
      <PermList perms={requested} mark={pending} firstParty={isFirstPartyId(ext.id)} vizOnly={ext.vizOnly} />
      <NoClickActions ids={safeActionsOf(ext.manifest)} />
      <Select label="Who can use it" value={policy} onChange={(e) => setPolicy((e.target as HTMLSelectElement).value as Policy)}
        options={APPROVE_POLICIES.map((x) => ({ value: x, label: POLICY_HELP[x] }))} />
      {act.error && <Alert>{act.error}</Alert>}
    </Dialog>
  );
}

function UpdateDialog(p: { ext: Ext; v: ExtVersions; o: Ops; onClose(): void; onDone(msg: string): void }) {
  const { ext, v } = p;
  const pend = v.pending!;
  const act = useAction();
  const diff = permDiff(v.active?.permissions, pend.permissions);
  return (
    <Dialog open onClose={p.onClose} title={`Update ${label(ext)} to ${pend.version}`} description={`Currently ${v.active?.version ?? ext.version}. Users keep the current version until you approve.`}
      actions={<Confirm busy={act.busy} onCancel={p.onClose} ok="Approve update" disabled={pend.revoked} onOk={async () => {
        if (await act.run(() => p.o.approveUpdate(ext.id, pend.version, pend.newPermissions))) p.onDone(`${label(ext)} updated to ${pend.version}.`);
      }} />}>
      <p><Badge tone={signedBadge(pend.signed).tone}>{signedBadge(pend.signed).text}</Badge>{pend.revoked && <> <Badge tone="danger">Revoked</Badge></>}</p>
      <ScanNote sec={pend.security} />
      {pend.trustsKey && <Alert>Approving also trusts the signing key {pend.trustsKey} for every source of this workspace.</Alert>}
      <h3>New permissions (need your approval)</h3>
      <PermList perms={diff.added} empty="This update asks for no new permissions." mark={diff.added} firstParty={isFirstPartyId(ext.id)} vizOnly={ext.vizOnly} />
      {diff.removed.length > 0 && <><h3>No longer requested</h3><PermList perms={diff.removed} /></>}
      <h3>Unchanged</h3>
      <PermList perms={diff.kept} empty="None." firstParty={isFirstPartyId(ext.id)} vizOnly={ext.vizOnly} />
      {act.error && <Alert>{act.error}</Alert>}
    </Dialog>
  );
}

function SimpleConfirm(p: { title: string; text: string; ok: string; danger?: boolean; run(): Promise<unknown>; onClose(): void; onDone(): void; children?: import("preact").ComponentChildren }) {
  const act = useAction();
  return (
    <Dialog open onClose={p.onClose} title={p.title} description={p.text}
      actions={<Confirm busy={act.busy} danger={p.danger} ok={p.ok} onCancel={p.onClose} onOk={async () => { if (await act.run(p.run)) p.onDone(); }} />}>
      {p.children}
      {act.error && <Alert>{act.error}</Alert>}
    </Dialog>
  );
}

function UninstallDialog(p: { o: Ops; row: Row; onClose(): void; onDone(): void }) {
  const plan = useRemovePlan(p.o, p.row.e.id);
  return (
    <SimpleConfirm danger title={`Uninstall ${label(p.row.e)}?`} text="It stops loading for every user. Their saved preferences for it are lost." ok="Uninstall"
      run={() => p.o.uninstall(p.row.e.id, removeOptions(plan.data))} onClose={p.onClose} onDone={p.onDone}><RemoveDeps plan={plan} /></SimpleConfirm>
  );
}

type Dlg = { kind: "approve" | "update" | "rollback" | "uninstall" | "center-update"; row: Row };

function InstalledTab(p: { o: Ops; version: number; changed(): void; focus?: string; onFilter?(f: string): void }) {
  const { toast } = useToast();
  const list = useAsync<Row[]>(async () => {
    const items = await p.o.extensions();
    const vs = await Promise.all(items.map((e) => p.o.versions(e.id).catch(() => null)));
    return items.map((e, i) => ({ e, v: vs[i] }));
  }, [p.version]);
  const [dlg, setDlg] = useState<Dlg | null>(null);
  const centers = useCenters(p.o, p.version);
  const narrow = useNarrow();
  const [filter, setFilter] = useState(p.focus ?? ""), [chip, setChip] = useState<"all" | "attention" | "active" | "blocked">("all");
  const done = (msg: string) => { setDlg(null); toast({ title: msg, variant: "success" }); p.changed(); list.reload(); };
  const revoked = (list.data ?? []).filter((r) => r.e.state === "revoked");
  const changePolicy = async (r: Row, policy: Policy) => {
    if (policy !== "blocked" && (r.e.pendingPermissions?.length ?? 0) > 0) { setDlg({ kind: "approve", row: r }); return; }
    try { await p.o.setPolicy(r.e.id, policy); toast({ title: `${label(r.e)}: ${policy}`, variant: "success" }); p.changed(); list.reload(); }
    catch (e) { toast({ title: "Could not change policy", description: describeError(e), variant: "error" }); }
  };
  // One extension row. Status is a dot when all is well and a badge only when something needs the admin; policy and uninstall live in a quiet row menu.
  const renderRow = (r: Row) => {
    const sb = stateBadge(r.e), sg = signedBadge(r.e.verified), act = needsAction(r.e, r.v), pend = r.e.pendingPermissions?.length ?? 0;
    return (
      <tr key={r.e.id} data-ext={r.e.id}>
        <td data-label="Extension">
          <span class="nbv-title">{act === null && <span class="nb-dot nbv-status" data-tone={sb.tone === "success" ? "success" : "neutral"} role="img" aria-label={sb.text} title={sb.text} />}{label(r.e)}</span> <span class="nbv-muted nb-num">{r.e.version}</span>
          {act !== null && <> <Badge tone={sb.tone} dot>{sb.text}</Badge></>}
          {hasOwnKit(r.e.id) && <> <span title="engines.ui does not match the shared kit, so this extension runs on its own bundled copy of preact and the kit (larger download)"><Badge tone="warning">own kit copy</Badge></span></>}
          {r.v?.pending && <> <Badge tone="primary">Update {r.v.pending.version}</Badge></>}
          {pend > 0 && <> <span data-testid={`pending-${r.e.id}`}><Badge tone="warning">{pend} permission{pend === 1 ? "" : "s"} to review</Badge></span></>}
          <span class="nbv-sub">{r.e.id}{r.e.publisher ? ` by ${r.e.publisher}` : ""}{r.e.verified && <> <span class="nbv-sig"><span class="nb-dot" data-tone="success" aria-hidden="true" />{sg.text}</span></>}</span></td>
        {!narrow && <td data-label="Permissions" class="nbv-pol" data-testid={`perms-${r.e.id}`} title={(r.e.grantedPermissions ?? []).join(", ")}>{permsText(r.e.grantedPermissions)}</td>}
        <td data-label="Who can use it" class="nbv-pol" data-testid={`policy-${r.e.id}`}>{POLICY_SHORT[r.e.policy]}</td>
        <td data-label="Actions" class="nbv-act"><div class="nbv-actions nbv-row-actions">
          {act === "approve" && <Button size="sm" data-testid={`approve-${r.e.id}`} onClick={() => setDlg({ kind: "approve", row: r })}>Review and approve</Button>}
          {r.v?.pending && <Button size="sm" onClick={() => setDlg({ kind: "update", row: r })}>Review update</Button>}
          {!r.v?.pending && r.e.state !== "revoked" && (() => { const of = centers.data?.offers.get(r.e.id); return of && compareVersions(of.version, r.e.version) > 0
            ? <Button size="sm" variant="outline" data-testid={`center-update-${r.e.id}`} aria-label={`Update ${label(r.e)} to ${of.version} from ${of.registry}`} onClick={() => setDlg({ kind: "center-update", row: r })}>Update to {of.version}</Button> : null; })()}
          <RowMenu label={`Actions for ${label(r.e)}`} testId={`row-menu-${r.e.id}`} items={[
            ...(r.v?.rollbackAvailable ? [{ id: "rollback", label: "Roll back", icon: "refresh", onSelect: () => setDlg({ kind: "rollback", row: r }) } as const] : []),
            ...POLICIES.map((x) => ({ id: "policy-" + x, label: `Policy: ${POLICY_SHORT[x]}`, checked: x === r.e.policy, hint: x === r.e.policy ? "current" : undefined, testId: `policy-${r.e.id}-${x}`, onSelect: () => { if (x !== r.e.policy) void changePolicy(r, x); } })),
            "separator" as const,
            { id: "uninstall", label: "Uninstall", icon: "trash", danger: true, testId: `uninstall-${r.e.id}`, onSelect: () => setDlg({ kind: "uninstall", row: r }) },
          ]} />
        </div></td>
      </tr>
    );
  };
  if (list.loading && !list.data) return <Loading />;
  if (list.error) return <LoadError a={list} />;
  const all = list.data ?? [];
  const needle = filter.trim().toLowerCase();
  const rows = all.filter((r) => (!needle || `${label(r.e)} ${r.e.id} ${r.e.publisher ?? ""}`.toLowerCase().includes(needle))
    && (chip === "all" || (chip === "attention" ? needsAction(r.e, r.v) !== null : chip === "blocked" ? r.e.policy === "blocked" : r.e.policy !== "blocked" && needsAction(r.e, r.v) === null)));
  const chips: [typeof chip, string, number][] = [["all", "All", all.length], ["attention", "Needs attention", all.filter((r) => needsAction(r.e, r.v) !== null).length],
    ["active", "Approved", all.filter((r) => r.e.policy !== "blocked" && needsAction(r.e, r.v) === null).length], ["blocked", "Blocked", all.filter((r) => r.e.policy === "blocked").length]];
  return (
    <div>
      {all.length > 0 && (
        <div class="nbv-bar" role="search">
          <div class="nbv-grow"><Input aria-label="Filter installed extensions" type="search" data-testid="installed-search" value={filter} onInput={(e) => { const v = (e.target as HTMLInputElement).value; setFilter(v); p.onFilter?.(v); }} placeholder="Filter by name, id or publisher" /></div>
          <Select aria-label="Status" data-testid="installed-status" value={chip} onChange={(e) => setChip((e.target as HTMLSelectElement).value as typeof chip)} options={chips.map(([k, text, n]) => ({ value: k, label: `${text} (${n})` }))} />
        </div>
      )}
      {all.some((r) => !r.e.verified) && <p class="nbv-note" data-testid="unsigned-note"><span class="nb-dot" data-tone="warning" aria-hidden="true" />{all.filter((r) => !r.e.verified).length === all.length ? `All ${all.length} extensions are unsigned` : `${all.filter((r) => !r.e.verified).length} of ${all.length} extensions are unsigned`}: none carries a trusted publisher signature.</p>}
      {revoked.map((r) => (
        <Alert key={r.e.id}><strong>{label(r.e)} {r.e.version} was revoked by its registry.</strong> It is disabled for everyone. Roll back or uninstall it.</Alert>
      ))}
      {all.length === 0 ? <EmptyState icon="puzzle" title="Nothing is installed yet" description="Use the Store tab to find and install an extension." />
        : rows.length === 0 ? <EmptyState icon="search" title="No extensions match" description="Change the filter or choose All." /> : (
        <>
          {[{ id: "attention", title: "Needs attention", rs: rows.filter((r) => needsAction(r.e, r.v) !== null) }, { id: "approved", title: "Approved", rs: rows.filter((r) => needsAction(r.e, r.v) === null) }]
            .filter((g) => g.rs.length > 0).map((g, _i, gs) => (
              <section key={g.id} class="nbv-group" data-group={g.id}>
                {gs.length > 1 && <h3 class="nbv-group-h">{g.title} <span class="nbv-muted nb-num">{g.rs.length}</span></h3>}
                {(() => {
                  // X25.23: on a phone the many extensions of one publisher fold into one collapsed group (open while a filter or status is active)
                  const tbl = (rs: Row[], cap: string) => (
                    <div class="nbv-wrap nbv-cards"><Table caption={cap}>
                      <thead><tr><th scope="col">Extension</th>{!narrow && <th scope="col">Permissions</th>}<th scope="col">Who can use it</th><th scope="col"><span class="nb-sr">Actions</span></th></tr></thead>
                      <tbody>{rs.map((r) => renderRow(r))}</tbody>
                    </Table></div>
                  );
                  if (!narrow || g.id !== "approved") return tbl(g.rs, `${g.title} extensions`);
                  const b = bundleGroups(g.rs, (r) => r.e);
                  return <>{b.loose.length > 0 && tbl(b.loose, `${g.title} extensions`)}{b.groups.map((x) => <Fold key={x.key} title={x.label} count={x.items.length} open={needle !== "" || chip !== "all"} testId={`group-${x.key}`}>{tbl(x.items, x.label)}</Fold>)}</>;
                })()}
              </section>
            ))}
        </>
      )}
      {dlg?.kind === "approve" && <ApproveDialog ext={dlg.row.e} o={p.o} onClose={() => setDlg(null)} onDone={done} />}
      {dlg?.kind === "update" && dlg.row.v?.pending && <UpdateDialog ext={dlg.row.e} v={dlg.row.v} o={p.o} onClose={() => setDlg(null)} onDone={done} />}
      {dlg?.kind === "center-update" && centers.data?.offers.get(dlg.row.e.id) && <CenterUpdateDialog id={dlg.row.e.id} name={label(dlg.row.e)} current={dlg.row.e.version} offer={centers.data.offers.get(dlg.row.e.id)!} o={p.o} onClose={() => setDlg(null)} onDone={done} />}
      {dlg?.kind === "rollback" && <SimpleConfirm title={`Roll back ${label(dlg.row.e)}?`} text={`Return to ${dlg.row.v?.previous?.version ?? "the previous version"}. Users switch immediately.`} ok="Roll back"
        run={() => p.o.rollback(dlg.row.e.id)} onClose={() => setDlg(null)} onDone={() => done(`${label(dlg.row.e)} rolled back.`)} />}
      {dlg?.kind === "uninstall" && <UninstallDialog o={p.o} row={dlg.row} onClose={() => setDlg(null)} onDone={() => done(`${label(dlg.row.e)} uninstalled.`)} />}
    </div>
  );
}

/** Same set, ignoring order: the permissions the install answered with must be exactly the ones the dialog showed before it grants them. */
export const samePerms = (a: readonly string[], b: readonly string[]) => a.length === b.length && [...a].sort().join("\n") === [...b].sort().join("\n");
/** page: false when the extension has no page of its own (no nav entry), so there is nothing to reload for. */
type InstallResult = { message: string; ok: boolean; active: boolean; page?: boolean };
const TAB = "nebula.admin-ext-tab"; // the tab open when the person chose to reload

function InstallDialog(p: { scanMode?: string; entry: StoreEntry; offer?: CenterOffer; o: Ops; onClose(): void; onDone(r: InstallResult): void }) {
  const { entry, offer } = p;
  // X45.3b: an extension a center offers is reviewed by the server first; the center's attestation stands in for "signed by a trusted publisher" and a new signer is trusted only by the ticked box
  const review = useCenterReview(p.o, offer, entry.id);
  const [trust, setTrust] = useState(false);
  const rv = review.data;
  const needTrust = !!offer && !!rv && !rv.signerTrusted;
  const signed = offer ? true : !!entry.verified;
  const [accept, setAccept] = useState(false);
  const [policy, setPolicy] = useState<Policy>("opt-in");
  const [forMe, setForMe] = useState(true);
  const act = useAction();
  const plan = useInstallPlan(p.o, entry.id);
  const deps = (plan.data?.steps.length ?? 1) > 1; // dependencies are approved one by one in Installed: only the plain install is offered
  const requested = offer ? (rv?.permissions ?? []) : (entry.requestedPermissions ?? []);
  const blocked = (!signed && !accept) || plan.loading || !plan.data?.ok || (!!offer && (!rv || !rv.attested || (needTrust && !trust)));
  const center = offer ? { registry: offer.registry, ...(needTrust && trust ? { trustSigner: rv!.signerFingerprint } : {}) } : {};
  const installOnly = () => act.run(async () => { await p.o.install(entry.id, !signed, { ...installOptions(plan.data), ...center }); p.onDone({ message: `${label(entry)} installed. Approve it to make it available.`, ok: true, active: false }); });
  // X25.8: install, approve the permissions listed above (and only those) and turn it on, in one action. The unsigned acknowledgement and the permission list are
  // on the dialog itself; if the server asks for anything else than was shown, nothing is granted.
  const installAndEnable = async () => {
    let installed: Ext | undefined, failure = "";
    const ok = await act.run(async () => {
      try {
        installed = await p.o.install(entry.id, !signed, { ...installOptions(plan.data), ...center });
        const pending = installed.pendingPermissions ?? [];
        if (!pending.every((x) => requested.includes(x))) throw new Error("The server asks for permissions that were not listed here. It is installed but blocked: review it under Installed.");
        await p.o.approve(entry.id, policy, pending);
        if (policy === "opt-in" && forMe) await p.o.setMine(entry.id, true);
      } catch (e) { failure = describeError(e); throw e; }
    });
    if (ok) p.onDone({ message: `${label(entry)} installed and ${policy === "opt-in" ? (forMe ? "turned on for you" : "available to opt in") : "on for everyone"} (${POLICY_SHORT[policy]}).`, ok: true, active: policy !== "opt-in" || forMe, page: installed?.manifest ? (installed.manifest.contributes?.nav?.length ?? 0) > 0 : undefined });
    else if (installed) p.onDone({ message: `${label(entry)} was installed but not approved: ${failure}`, ok: false, active: false });
  };
  return (
    <Dialog open onClose={p.onClose} title={`Install ${label(entry)}`} description={`Version ${offer?.version ?? entry.latestVersion} by ${entry.publisher || "an unknown publisher"}.`}
      actions={<>
        <Button variant="outline" data-testid="dialog-cancel" onClick={p.onClose} disabled={act.busy}>Cancel</Button>
        <Button variant="outline" data-testid="install-only" onClick={() => void installOnly()} disabled={act.busy || blocked}>{deps ? `Install with ${plan.data!.steps.length - 1} dependenc${plan.data!.steps.length === 2 ? "y" : "ies"}` : "Install only"}</Button>
        {!deps && <Button variant="primary" data-testid="install-enable" onClick={() => void installAndEnable()} disabled={act.busy || blocked}>{act.busy ? "Working..." : "Install and enable"}</Button>}
      </>}>
      {!offer && <p><Badge tone={signedBadge(signed).tone}>{signedBadge(signed).text}</Badge></p>}
      {entry.description && <p>{entry.description}</p>}
      {offer ? <CenterReview review={review} center={offer.registry} trust={trust} onTrust={setTrust} scanMode={p.scanMode} /> : <>
      <ScanNote sec={undefined} phase="before-install" mode={p.scanMode} />
      <h3>Permissions it will be granted</h3>
      <PermList perms={requested} firstParty={isFirstPartyId(entry.id)} fold={4} /></>}
      <InstallDeps plan={plan} />
      {!signed && (
        <label class="nbv-check"><input type="checkbox" checked={accept} data-testid="install-unsigned-ack" onChange={(e) => setAccept((e.target as HTMLInputElement).checked)} />
          <span>I understand this extension is not signed by a trusted publisher.</span></label>
      )}
      {!signed && !accept && <p class="nbv-muted" role="status" data-testid="install-disabled-hint">Tick the box above to continue: the Install buttons stay off until you do.</p>}
      {!deps && <>
        <Select label="Who can use it" value={policy} onChange={(e) => setPolicy((e.target as HTMLSelectElement).value as Policy)} options={APPROVE_POLICIES.map((x) => ({ value: x, label: POLICY_HELP[x] }))} />
        {policy === "opt-in" && <label class="nbv-check"><input type="checkbox" checked={forMe} data-testid="install-for-me" onChange={(e) => setForMe((e.target as HTMLInputElement).checked)} /><span>Turn it on for me now</span></label>}
        <p class="nbv-muted">Install and enable grants exactly the permissions listed above. Choose Install only to review it later.</p>
      </>}
      {act.error && <Alert>{act.error}</Alert>}
    </Dialog>
  );
}

const permText = (n: number) => (n ? `${n} permission${n === 1 ? "" : "s"}` : "No permissions");

function StoreTab(p: { scanMode?: string; o: Ops; version: number; onInstalled(r: InstallResult): void }) {
  const [cv, setCv] = useState(0), [addOpen, setAddOpen] = useState(false);
  const centers = useCenters(p.o, p.version + cv);
  const [q, setQ] = useState(""), [applied, setApplied] = useState(""), [cat, setCat] = useState("");
  const cats = useAsync(() => p.o.store("", ""), [p.version]);
  const res = useAsync(() => p.o.store(applied, cat), [applied, cat, p.version]);
  const [pick, setPick] = useState<StoreEntry | null>(null);
  const [showInstalled, setShowInstalled] = useState(false); // X25.p12-06: what is already installed is not a choice, so it stays folded away
  const { toast } = useToast();
  const categories = useMemo(() => storeCategories(cats.data ?? []), [cats.data]);
  const allUnsigned = (res.data ?? []).length > 1 && (res.data ?? []).every((x) => !x.verified); // said once above the table, not on every row
  const hasCats = (res.data ?? []).some((x) => (x.categories ?? []).length > 0); // an empty column says nothing
  return (
    <div>
      <form class="nbv-bar" role="search" onSubmit={(e) => { e.preventDefault(); setApplied(q.trim()); }}>
        <div class="nbv-grow"><Input aria-label="Search the store" type="search" value={q} onInput={(e) => setQ((e.target as HTMLInputElement).value)} placeholder="Search the store by name, publisher or keyword" /></div>
        <Select aria-label="Category" value={cat} onChange={(e) => setCat((e.target as HTMLSelectElement).value)} options={[{ value: "", label: "All categories" }, ...categories.map((c) => ({ value: c, label: c }))]} />
        <Button type="submit">Search</Button>
      </form>
      <CentersPanel centers={centers.data?.centers ?? []} o={p.o} onAdd={() => setAddOpen(true)} onRemoved={() => { setCv((v) => v + 1); toast({ title: "No longer following that center", variant: "success" }); res.reload(); }} />
      <ul class="nbv-strip" data-testid="store-summary" aria-label="Store summary">
        {([["Available", (cats.data ?? []).filter((x) => !x.installed).length, "not installed yet"], ["Installed", (cats.data ?? []).filter((x) => x.installed).length, "already in this workspace"], ["Signed", (cats.data ?? []).filter((x) => x.verified).length, "by a trusted publisher"], ["Unsigned", (cats.data ?? []).filter((x) => !x.verified).length, "you confirm each install"]] as [string, number, string][])
          .map(([k, v, sub]) => <li key={k}><span class="nbv-k">{k}</span><span class="nbv-v">{v}</span><span class="nbv-s">{sub}</span></li>)}
      </ul>
      {allUnsigned && <p class="nbv-note" data-testid="store-unsigned-note"><span class="nb-dot" data-tone="warning" aria-hidden="true" />None of these extensions is signed by a trusted publisher. Installing one asks you to confirm.</p>}
      {res.error ? <LoadError a={res} /> : res.loading && !res.data ? <Loading /> : (res.data ?? []).length === 0 ? <EmptyState icon="search" title="No extensions match" description="Try another search or choose All categories." /> : (
        <div class="nbv-cols"><div class="nbv-main">
        {!showInstalled && res.data!.every((x) => x.installed) ? <p class="nbv-note" data-testid="store-all-installed">Everything this search finds is already installed.</p> : <div class="nbv-wrap nbv-cards"><Table caption="Store">
          <thead><tr><th scope="col">Extension</th>{hasCats && <th scope="col">Categories</th>}<th scope="col">Permissions</th><th scope="col"><span class="nb-sr">Install</span></th></tr></thead>
          <tbody>
            {res.data!.filter((x) => showInstalled || !x.installed).map((x) => (
              <tr key={x.id} data-store={x.id}>
                <td data-label="Extension"><span class="nbv-title">{label(x)}</span> <span class="nbv-muted nb-num">{x.latestVersion}</span>{!allUnsigned && <> <span class="nbv-sig"><span class="nb-dot" data-tone={x.verified ? "success" : "warning"} aria-hidden="true" />{signedBadge(x.verified).text}</span></>}
                  <span class="nbv-sub">{x.description}</span></td>
                {hasCats && <td data-label="Categories"><div class="nbv-actions">{(x.categories ?? []).map((c) => <Badge key={c}>{c}</Badge>)}</div></td>}
                <td data-label="Permissions">{permText((x.requestedPermissions ?? []).length)}</td>
                <td data-label="">{x.installed ? <span class="nbv-got"><Icon name="check" size={14} />Installed</span> : <Button size="sm" data-testid={`install-${x.id}`} aria-label={`Install ${label(x)}`} onClick={() => setPick(x)}>Install</Button>}</td>
              </tr>
            ))}
          </tbody>
        </Table></div>}
        {(() => { const n = res.data!.filter((x) => x.installed).length; return n > 0 && <p class="nbv-note" data-testid="store-installed-fold">{showInstalled ? "Showing" : "Hiding"} {n} extension{n === 1 ? "" : "s"} you already installed. <Button variant="ghost" size="sm" data-testid="store-installed-toggle" aria-expanded={showInstalled} onClick={() => setShowInstalled((v) => !v)}>{showInstalled ? "Hide installed" : "Show installed"}</Button></p>; })()}
        </div>
        <aside class="nbv-side" aria-label="How installing works" data-testid="store-help">
          <h2 class="nbv-sh">How installing works</h2>
          <ol><li>Install an extension. It starts blocked.</li><li>Review the permissions it asks for and approve them on the Installed tab.</li><li>Choose who gets it: required, on by default or opt-in.</li></ol>
          <p class="nbv-sub">Signed extensions come from a publisher you trust. Unsigned ones need your explicit confirmation. Registries are managed in the Trust tab.</p>
        </aside></div>
      )}
      {addOpen && <AddCenterDialog o={p.o} onClose={() => setAddOpen(false)} onDone={(name, n) => { setAddOpen(false); setCv((v) => v + 1); res.reload(); toast({ title: `Following ${name}: ${n} extension${n === 1 ? "" : "s"} offered. Nothing was installed.`, variant: "success" }); }} />}
      {pick && <InstallDialog scanMode={p.scanMode} entry={pick} offer={centers.data?.offers.get(pick.id)} o={p.o} onClose={() => setPick(null)} onDone={(r) => { setPick(null); toast({ title: r.message, variant: r.ok ? "success" : "error" }); p.onInstalled(r); res.reload(); }} />}
    </div>
  );
}

function RevocationsTab(p: { o: Ops; open(id: string): void }) {
  const rev = useAsync(() => p.o.revocations(), []);
  const act = useAction();
  const { toast } = useToast();
  return (
    <div>
      <div class="nbv-row"><p class="nbv-grow nbv-muted">Registries can revoke a version. A revoked version is disabled everywhere.</p>
        <Button variant="outline" disabled={act.busy} onClick={async () => {
          let r: Awaited<ReturnType<Ops["refreshRevocations"]>> | undefined;
          if (await act.run(async () => { r = await p.o.refreshRevocations(); })) { toast({ title: `Checked ${r!.registries} registries, ${r!.revoked.length} new revocations`, variant: "success" }); rev.reload(); }
        }}>Check registries now</Button></div>
      {act.error && <Alert>{act.error}</Alert>}
      {rev.error ? <LoadError a={rev} /> : rev.loading && !rev.data ? <Loading /> : (rev.data ?? []).length === 0 ? <EmptyState icon="check-circle" title="No revocations" description="No registry has revoked any version you use." /> : (
        <div class="nbv-wrap"><Table caption="Revocations">
          <thead><tr><th scope="col">Extension</th><th scope="col">Version</th><th scope="col">Registry</th><th scope="col">Reason</th></tr></thead>
          <tbody>{rev.data!.map((r) => <tr key={r.registry + r.id + r.version}><td><Button variant="ghost" data-testid="revocation-ext" onClick={() => p.open(r.id)}>{r.id}</Button></td><td>{r.version === "*" ? "all versions" : r.version}</td><td>{r.registry}</td><td>{r.reason ?? ""}</td></tr>)}</tbody>
        </Table></div>
      )}
    </div>
  );
}

function AuditTab(p: { o: Ops }) {
  const [f, setF] = useState({ action: "", actor: "", target: "" }), [applied, setApplied] = useState(f);
  const [extra, setExtra] = useState<{ items: import("./types").AuditEvent[]; next?: string | null }>({ items: [] });
  const first = useAsync(() => { setExtra({ items: [] }); return p.o.audit(applied); }, [applied]);
  const more = useAction();
  const items = [...(first.data?.items ?? []), ...extra.items];
  const next = extra.items.length ? extra.next : first.data?.nextCursor;
  const set = (k: keyof typeof f) => (e: Event) => setF({ ...f, [k]: (e.target as HTMLInputElement).value });
  return (
    <div>
      <form class="nbv-row" role="search" onSubmit={(e) => { e.preventDefault(); setApplied({ ...f }); }}>
        <Input label="Action" value={f.action} onInput={set("action")} placeholder="extension.install" />
        <Input label="Actor" value={f.actor} onInput={set("actor")} />
        <Input label="Target" value={f.target} onInput={set("target")} />
        <Button type="submit">Filter</Button>
      </form>
      {first.error ? <LoadError a={first} /> : first.loading && !first.data ? <Loading /> : items.length === 0 ? <EmptyState icon="clock" title="No events" description="Nothing matches these filters yet." /> : (
        <div class="nbv-wrap"><Table caption="Audit log, newest first">
          <thead><tr><th scope="col">Time</th><th scope="col">Actor</th><th scope="col">Action</th><th scope="col">Target</th><th scope="col">Outcome</th><th scope="col">Detail</th></tr></thead>
          <tbody>{items.map((a) => (
            <tr key={a.seq}><td class="nb-num" style="white-space:nowrap">{formatTime(a.time)}</td><td>{a.actor}</td><td><code>{a.action}</code></td><td>{a.target}</td>
              <td><Badge tone={a.outcome === "ok" ? "success" : a.outcome === "denied" ? "warning" : "danger"} dot>{a.outcome}</Badge></td>
              <td><details class="nbv-detail"><summary>View</summary><pre>{JSON.stringify(a.detail, null, 2)}</pre></details></td></tr>
          ))}</tbody>
        </Table></div>
      )}
      {more.error && <Alert>{more.error}</Alert>}
      {next && <p><Button variant="outline" disabled={more.busy} onClick={() => more.run(async () => {
        const page = await p.o.audit(applied, next);
        setExtra((x) => ({ items: [...x.items, ...page.items], next: page.nextCursor }));
      })}>Load more</Button></p>}
    </div>
  );
}

/** One line, warning tone (the person did nothing wrong; the operator turned the scan down), on Installed, Store and Trust (X25.49). */
function ScanModeNotice(p: { text: string; testId: string }) {
  return <div data-testid={p.testId} class="nbv-scanmode"><UiAlert tone="warning">{p.text}</UiAlert></div>;
}

function SettingsTab(p: { o: Ops }) {
  const pol = useAsync(() => p.o.storePolicy(), []);
  const act = useAction();
  const { toast } = useToast();
  const [key, setKey] = useState(""), [lbl, setLbl] = useState("");
  if (pol.error) return <LoadError a={pol} />;
  if (!pol.data) return <Loading />;
  const d = pol.data;
  const notice = scanModeNotice(d.scanMode);
  return (
    <div>
      {notice && <ScanModeNotice text={notice} testId="scan-mode-notice" />}
      <label class="nbv-check"><input type="checkbox" role="switch" class="nb-switch" checked={d.allowUnsigned} disabled={act.busy || d.blockedByOperator === true}
        onChange={(e) => { const v = (e.target as HTMLInputElement).checked; act.run(async () => { pol.set(await p.o.setAllowUnsigned(v)); toast({ title: v ? "Unsigned extensions allowed" : "Unsigned extensions refused", variant: "success" }); }); }} />
        <span><strong>Allow installing unsigned extensions</strong><span class="nbv-sub">Unsigned extensions have no verified publisher. Leave this off unless you trust the source.{d.blockedByOperator ? " This server's operator does not allow unsigned extensions." : ""}</span></span></label>
      <h3>Trusted publisher keys</h3>
      {d.trustedKeys.length === 0 ? <EmptyState icon="key" title="No trusted keys yet" description="Add a publisher's public key below to trust signed extensions from them." /> : (
        <div class="nbv-wrap"><Table caption="Trusted publisher keys"><thead><tr><th scope="col">Key id</th><th scope="col">Label</th><th scope="col">Trusted for</th><th scope="col"><span class="nb-sr">Remove</span></th></tr></thead>
          <tbody>{d.trustedKeys.map((k) => (
            <tr key={k.keyId}><td><code>{k.keyId}</code></td><td>{k.label}</td><td>{k.scope ?? "Every extension"}</td>
              <td><Button size="sm" variant="outline" aria-label={`Remove the trusted key ${k.keyId}`} disabled={act.busy} onClick={() => act.run(async () => { await p.o.removeKey(k.keyId); pol.reload(); })}>Remove</Button></td></tr>
          ))}</tbody></Table></div>
      )}
      <form class="nbv-row" onSubmit={(e) => { e.preventDefault(); if (looksSecret(key)) return; act.run(async () => { await p.o.addKey(key, lbl); setKey(""); setLbl(""); pol.reload(); }); }}>
        <div class="nbv-grow nb-field"><label class="nb-label" for="trust-key">Public key (the whole .pub file)</label><textarea id="trust-key" class="nb-input nbv-key" rows={3} style="min-height:76px" value={key} required spellcheck={false} data-testid="trust-key" aria-describedby="trust-key-hint" onInput={(e) => setKey((e.target as HTMLTextAreaElement).value)} /><span id="trust-key-hint" class="nb-hint">Paste both lines of the file, or only its second line of letters and digits.</span>{looksSecret(key) && <span role="alert" class="nb-hint" style="color:var(--nb-danger)" data-testid="trust-key-secret">{SECRET_KEY_TEXT}</span>}</div>
        <Input label="Label" value={lbl} onInput={(e) => setLbl((e.target as HTMLInputElement).value)} />
        <Button type="submit" disabled={act.busy || !key.trim() || looksSecret(key)}>Trust key</Button>
      </form>
      {act.error && <Alert>{act.error}</Alert>}
    </div>
  );
}


export function AdminExtensions(p: { help?: () => HelpApi | undefined; api: Api; initialTab?: string; /** The Installed filter the address asked for (`?filter=`). */ initialFilter?: string; /** Inside Settings: the page already has a title. */ embedded?: boolean; /** Reloads the page: a newly turned on extension joins the navigation once the page loads again (extensions load at start). */ reload?(): void }) {
  const o = useMemo(() => uiOps(p.api), [p.api]);
  const [tab, setTab] = useState(() => { let kept: string | undefined; try { kept = sessionStorage.getItem(TAB) ?? undefined; sessionStorage.removeItem(TAB); } catch { /* storage blocked */ } return p.initialTab ?? kept ?? "installed"; }); // R172-05: a tab the link asked for beats the one kept for a reload
  const [version, setVersion] = useState(0), [focus, setFocus] = useState<string | undefined>(p.initialFilter);
  // X25.p52-1: the address follows the tab and the Installed filter (replaceState, no new history entry), so a reload or a shared link lands where the person is
  const address = (t: string, f?: string) => { if (p.embedded) return; try { const u = new URL(location.href); u.searchParams.set("tab", t); if (t === "installed" && f) u.searchParams.set("filter", f); else u.searchParams.delete("filter"); history.replaceState(history.state, "", u); dispatchEvent(new Event("nebula:address")); } catch { /* no history */ } };
  const pick = (t: string) => { setTab(t); address(t, t === "installed" ? focus : undefined); };
  const [newNav, setNewNav] = useState(false); // an extension was turned on: its page joins the navigation at the next page load, which the person chooses
  // the scan mode is an operator setting; it is read once and shown above the Installed and Store tabs (the Trust tab shows it with the policy)
  const policy = useAsync(() => o.storePolicy(), []);
  const mode = policy.data?.scanMode;
  const modeNotice = scanModeNotice(mode);
  const bump = () => setVersion((v) => v + 1);
  return (
    <ToastProvider>
      <div class="nbv" data-view="admin-extensions">
        {!p.embedded && <PageHeader title="Extensions" description="Install, approve and control the extensions available in this workspace." actions={<ShellHelpLink help={p.help} topic="extensions" section="install" />} />}
        {modeNotice && tab !== "settings" && <ScanModeNotice text={modeNotice} testId="scan-mode-bar" />}
        {newNav && p.reload && <div data-testid="reload-for-nav"><UiAlert tone="info">The new extension joins the navigation after the page loads again. <Button size="sm" variant="outline" data-testid="reload-now" onClick={() => { try { sessionStorage.setItem(TAB, tab); } catch { /* storage blocked */ } p.reload!(); }}>Reload now</Button></UiAlert></div>}
        <Tabs label="Extension administration" variant={p.embedded ? "pill" : "line"} value={tab} onChange={pick} tabs={[
          { id: "installed", label: "Installed", content: <InstalledTab o={o} version={version} changed={bump} focus={focus} onFilter={(f) => { setFocus(f || undefined); address("installed", f); }} /> },
          { id: "store", label: "Store", content: <StoreTab scanMode={mode} o={o} version={version} onInstalled={(r) => {
            bump(); // stay on the Store tab: the row is marked Installed and the place in the list is kept (P10-10, P11-02: also after "Install and enable", no page load)
            if (r.ok && r.active && r.page !== false && p.reload) setNewNav(true); // X25.p12-06: no reload notice for an extension without a page
          }} /> },
          { id: "revocations", label: "Revocations", content: <RevocationsTab o={o} open={(id) => { setFocus(id); setTab("installed"); address("installed", id); }} /> },
          { id: "audit", label: "Audit log", content: <AuditTab o={o} /> },
          { id: "settings", label: "Trust", content: <SettingsTab o={o} /> },
        ]} />
      </div>
    </ToastProvider>
  );
}
