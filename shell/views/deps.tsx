// Dependency bits of the store screens (X15.4): what installing pulls in, and what removing breaks. Kept apart from
// admin.tsx so the screens only gain a hook and a summary. Everything shown comes from POST /v1/extensions/plan.
import { Badge } from "@nebula/ui";
import { Alert, Loading, useAsync, type Async } from "./kit";
import type { Ops } from "./ops";
import { problemText } from "./problem-text";

export interface PlanStep { action: string; id: string; version?: string; source?: string; trust?: string; signed?: boolean; reason?: string }
export interface PlanProblem { code: string; id: string; message: string; hint?: string }
export interface Plan { action: string; id: string; ok: boolean; steps: PlanStep[]; problems: PlanProblem[]; dependents: string[]; requiresConfirmation: boolean; confirm?: string }

/** The install plan of an extension: dependencies first, then the extension itself. */
export const useInstallPlan = (o: Ops, id: string): Async<Plan> => useAsync(() => o.plan({ action: "install", id }), [id]);
/** What uninstalling would take with it (the extensions that require it). */
export const useRemovePlan = (o: Ops, id: string): Async<Plan> => useAsync(() => o.plan({ action: "uninstall", id, cascade: true }), [id]);

/** The options the real install call needs for this plan (the confirm token pins source and digest of every step). */
export const installOptions = (p?: Plan) => (p && p.steps.length > 1 ? { withDependencies: true, confirm: p.confirm } : {});

export function InstallDeps(p: { plan: Async<Plan> }) {
  const { data, loading, error } = p.plan;
  if (loading) return <Loading rows={1} />;
  if (error) return <Alert>{problemText({ message: error })}</Alert>;
  if (!data) return null;
  const deps = data.steps.filter((s) => s.id !== data.id);
  return (
    <div data-testid="install-deps">
      {data.problems.length > 0 && <Alert>{data.problems.map((x) => <div key={x.code + x.id} data-code={x.code}>{problemText(x)}</div>)}</Alert>}
      {deps.length > 0 && (
        <>
          <h3>Also installed with it</h3>
          <ul class="nbv-list" data-testid="install-dep-list">
            {deps.map((s) => <li key={s.id}><code>{s.id}</code> {s.version} <Badge tone={s.trust === "tenant" ? "warning" : "neutral"}>{s.source ?? "local"}</Badge>{s.signed ? <> <Badge tone="success">signed</Badge></> : null}</li>)}
          </ul>
          <p class="nbv-sub">They start blocked like any install; approving this extension raises them with it.</p>
        </>
      )}
    </div>
  );
}

export function RemoveDeps(p: { plan: Async<Plan> }) {
  const { data, loading } = p.plan;
  if (loading || !data || data.dependents.length === 0) return null;
  return (
    <Alert tone="info">
      <span data-testid="remove-dependents">These extensions need it and will be removed with it: {data.dependents.map((d) => <code key={d}> {d}</code>)}.</span>
    </Alert>
  );
}

/** Options for the real uninstall call when the plan has dependents (explicit cascade, confirmed with the plan's token). */
export const removeOptions = (p?: Plan) => (p && p.dependents.length > 0 ? { cascade: true, confirm: p.confirm } : {});
