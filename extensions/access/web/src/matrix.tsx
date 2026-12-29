// "Who can do what": one table, by person (rows are people and groups, columns are what they can do) or by resource (pick a kind of content or
// a data source, rows are who can do what with it). Built in the browser from the list endpoints; a click opens the side panel.
import { useMemo, useState } from "preact/hooks";
import { Badge, Icon, Input, Select } from "@nebula/ui";
import { Segmented } from "@nebula/ui/data";
import { ACTION_LABEL, CAPS, dsLabel, mayUseDatasource, has, reachOf, scopeForAction, subjects, whyText, type Directory, type Reach, type Scope, type Subject } from "./model";
import { plural } from "./common";

export interface Pick { kind: "user" | "group"; id: string }
const key = (s: Subject) => `${s.kind}:${s.id}`;

function Cell({ on, label, onClick, testid, text }: { on: boolean; label: string; onClick: () => void; testid: string; text?: string }) {
  return (
    <button type="button" class="ac-cell" data-on={on ? "yes" : "no"} aria-label={label} title={label} data-testid={testid} onClick={onClick}>
      {on ? <Icon name="check" size={15} /> : <span aria-hidden="true">&ndash;</span>}
      {text && <span class="ac-cell-t">{text}</span>}
    </button>
  );
}

/** P11-06: the names of the data sources when there are few (the count alone does not say which); a count of "n of total" for many. */
export const dsText = (r: Reach, dir: Directory) => {
  if (r.allDs) return "All";
  if (r.ds.size === 0) return "None";
  const names = [...r.ds.keys()].map((d) => dsLabel(d, dir));
  return names.length <= 2 ? names.join(", ") : `${names.length} of ${dir.datasources.length}`;
};

export function Matrix({ dir, picked, onPick, mode, onMode }: { dir: Directory; picked: Pick | null; onPick: (p: Pick) => void; mode: "person" | "resource"; onMode: (m: "person" | "resource") => void }) {
  const [q, setQ] = useState("");
  const [kind, setKind] = useState<"all" | "user" | "group">("all");
  const [res, setRes] = useState("");
  const all = useMemo(() => subjects(dir), [dir]);
  const rows = useMemo(() => all.filter((s) => (kind === "all" || s.kind === kind) && (!q.trim() || s.name.toLowerCase().includes(q.trim().toLowerCase()))), [all, kind, q]);
  const reach = useMemo(() => new Map(all.map((s) => [key(s), reachOf(s, dir)])), [all, dir]);
  const resources = [
    ...dir.types.map((t) => ({ value: "type:" + t.name, label: t.title, group: "Kinds of content" })),
    ...dir.datasources.map((d) => ({ value: "ds:" + d.id, label: d.name || d.id, group: "Data sources" })),
  ];
  const cur = res || resources[0]?.value || "";
  const type = cur.startsWith("type:") ? dir.types.find((t) => "type:" + t.name === cur) : undefined;
  const ds = cur.startsWith("ds:") ? dir.datasources.find((d) => "ds:" + d.id === cur) : undefined;
  const open = (s: Subject) => onPick({ kind: s.kind, id: s.id });

  const filters = (
    <div class="ac-bar">
      <Segmented label="Show who can do what" size="sm" value={mode} onChange={(v) => onMode(v as "person" | "resource")} options={[{ value: "person", label: "By person", testId: "mode-person" }, { value: "resource", label: "By resource", testId: "mode-resource" }]} />
      <Input label="Find a person or group" type="search" value={q} data-testid="matrix-search" onInput={(e: Event) => setQ((e.target as HTMLInputElement).value)} />
      <Select label="Show" value={kind} data-testid="matrix-kind" onChange={(e: Event) => setKind((e.target as HTMLSelectElement).value as "all" | "user" | "group")}
        options={[{ value: "all", label: "People and groups" }, { value: "user", label: "People" }, { value: "group", label: "Groups" }]} />
      {mode === "resource" && <Select label="Resource" value={cur} data-testid="matrix-resource" onChange={(e: Event) => setRes((e.target as HTMLSelectElement).value)} options={resources} />}
    </div>
  );

  const name = (s: Subject) => (
    <th scope="row" class="ac-who">
      <button type="button" class="ac-who-btn" data-testid={`subject-${s.id}`} aria-pressed={picked?.id === s.id && picked.kind === s.kind} onClick={() => open(s)}>
        <span class="ac-who-name">{s.name}</span>
        {s.kind === "group" && <Badge tone={s.source === "idp" ? "info" : "neutral"}>{s.source === "idp" ? "Identity provider group" : "Group"}</Badge>}
        {s.disabled && <Badge tone="warning">Disabled</Badge>}
        {s.external && <Badge tone="neutral">Single sign-on</Badge>}
      </button>
    </th>
  );

  return (
    <section class="ac-matrix" aria-label="Who can do what" data-testid="matrix">
      {filters}
      {rows.length === 0 ? <p class="ac-empty" data-testid="matrix-empty">{all.length ? "Nobody matches that search." : "There are no people or groups yet."}</p> : (
        <div class="ac-scroll" tabIndex={0} role="region" aria-label={mode === "person" ? "People and what they can do, scroll sideways for more" : "People and what they can do with the chosen resource"}>
          {mode === "person" ? (
            <table class="nb-table ac-table" data-testid="matrix-person">
              <caption class="nb-sr">What each person or group can do</caption>
              <thead><tr><th scope="col">Who</th>{CAPS.map((c) => <th scope="col" key={c.scope} title={c.plain}>{c.short}</th>)}<th scope="col">Data sources</th></tr></thead>
              <tbody>{rows.map((s) => {
                const r = reach.get(key(s))!;
                return (
                  <tr key={key(s)} data-testid={`row-${s.id}`}>
                    {name(s)}
                    {CAPS.map((c) => { const on = has(r, c.scope); return <td key={c.scope}><Cell on={on} testid={`cell-${s.id}-${c.scope}`} label={`${s.name}: ${c.label}: ${on ? "yes" : "no"}. ${whyText(r, c.scope, dir)}`} onClick={() => open(s)} /></td>; })}
                    <td><Cell on={r.allDs || r.ds.size > 0} testid={`cell-${s.id}-ds`} text={dsText(r, dir)} label={`${s.name}: data sources: ${dsText(r, dir)}`} onClick={() => open(s)} /></td>
                  </tr>
                );
              })}</tbody>
            </table>
          ) : (
            <table class="nb-table ac-table" data-testid="matrix-resource-table">
              <caption class="nb-sr">Who can do what with {type?.title ?? ds?.name ?? ds?.id ?? "the resource"}</caption>
              <thead><tr><th scope="col">Who</th>{ds ? <th scope="col">Use in queries</th> : (type?.actions ?? []).map((a) => <th scope="col" key={a}>{ACTION_LABEL[a] ?? a}</th>)}</tr></thead>
              <tbody>{rows.map((s) => {
                const r = reach.get(key(s))!;
                return (
                  <tr key={key(s)} data-testid={`row-${s.id}`}>
                    {name(s)}
                    {ds ? (() => { const on = has(r, "query") && ds && mayUseDatasource(r, ds.id); return <td><Cell on={!!on} testid={`cell-${s.id}-use`} label={`${s.name}: use ${ds.name || ds.id} in queries: ${on ? "yes" : "no"}`} onClick={() => open(s)} /></td>; })()
                      : (type?.actions ?? []).map((a) => {
                        const need = scopeForAction(a) as Scope | null;
                        if (!need) return <td key={a}><span class="ac-note" title="Only the owner and people it is shared with can do this">Sharing only</span></td>;
                        const on = has(r, need);
                        return <td key={a}><Cell on={on} testid={`cell-${s.id}-${a}`} label={`${s.name}: ${ACTION_LABEL[a] ?? a} ${type?.title ?? ""}: ${on ? "yes" : "no"} through roles. ${whyText(r, need, dir)}`} onClick={() => open(s)} /></td>;
                      })}
                  </tr>
                );
              })}</tbody>
            </table>
          )}
        </div>
      )}
      <p class="ac-foot" data-testid="matrix-foot">
        {plural(rows.length, "row", "rows")}. This shows what roles give. {mode === "resource" && !ds ? "The owner of an item and people it is shared with can do more with that one item; open the item and choose Share to see them." : "Open a row to change it."}
      </p>
    </section>
  );
}
