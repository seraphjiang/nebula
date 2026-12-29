// The "Changes around this time" strip (X25.dr-2, X25.dr-5, X25.p13-3): deploys and releases found in the logs near an incident, so a person who starts from the symptom
// sees what changed. It always says something: the lines found, or in words that none was found, that there is no logs source, or why the look failed.
import { Select } from "@nebula/ui";
import { useEffect, useState } from "preact/hooks";
import type { ExtensionContext } from "@nebula/sdk";
import { findChanges, relation, type Looked } from "./changes";
import { logsLink } from "./links-lite";

const clock = (ms: number) => { const d = new Date(ms), p = (n: number) => String(n).padStart(2, "0"); return `${p(d.getHours())}:${p(d.getMinutes())}`; };
const day = (iso: string) => { const t = Date.parse(iso); return Number.isFinite(t) ? new Date(t).toISOString().slice(0, 16).replace("T", " ") + " UTC" : iso.replace(/^now-/, "").replace(/^(\d+)([mhd])$/, "$1 $2 ago"); };
/** One line of the lines found: "08:47 payment deployed payment v2.14.0 ...". */
const oneLine = (c: { timeMs: number; service: string; text: string }) => `${clock(c.timeMs)} ${c.service ? c.service + " " : ""}${c.text}`;
/** What the strip covers, in words: the service asked about, or why other services are shown (X25.p13-3). */
export function coverage(l: Looked, service?: string): string {
  if (l.status === "found") return l.scope === "service" ? `Changes for ${service}` : service ? `No change for ${service}; changes of other services` : "Changes for all services";
  return service ? `Changes for ${service}` : "Changes for all services";
}
export function ChangesStrip({ ctx, range, at, service, choices, prefer, go }: { ctx: ExtensionContext; range: { from: string; to: string }; at?: number; service?: string; choices?: string[]; prefer?: { datasource?: string; source?: string }; go: (href: string) => void }) {
  const [pick, setPick] = useState<string | undefined>(undefined); // undefined: follow the page; "": every service; else the chosen service
  const scope = pick === undefined ? service : pick || undefined;
  const key = [range.from, range.to, scope ?? "", prefer?.datasource ?? "", prefer?.source ?? ""].join("|");
  // the answer carries the question it belongs to: an answer to another question is never shown under this one's label, and a superseded question asks nothing
  const [got, setGot] = useState<{ key: string; looked: Looked } | null>(null);
  const [seen, setSeen] = useState<string[]>([]);
  const [open, setOpen] = useState(false);
  useEffect(() => { setPick(undefined); }, [service]);
  useEffect(() => { let live = true; void findChanges(ctx, range, scope, prefer, () => live).then((f) => { if (!live) return; setGot({ key, looked: f }); setSeen((l) => [...new Set([...l, ...f.changes.map((c) => c.service).filter(Boolean)])].slice(0, 20)); }); return () => { live = false; }; }, [key]);
  const found = got && got.key === key ? got.looked : null;
  if (!found) return <section class="ch" data-testid="changes" data-status="loading" aria-label="Changes around this time" aria-busy="true"><span class="ch-k">Changes around this time</span> <span class="ch-rel">Looking in the logs...</span></section>;
  const first = found.changes[0];
  const cov = coverage(found, scope);
  const link = logsLink(found.scope === "service" ? scope ?? "" : first?.service || scope || "", range);
  const text = found.status === "nosource" ? "There is no logs data source to look for deploys and releases in."
    : found.status === "failed" ? `Could not look for deploys and releases: ${found.reason}.`
    : found.status === "none" ? `No deploy or release found in this range (${day(range.from)} to ${day(range.to)}), looking for ${found.words.join(", ")} in ${found.source}.` : "";
  const services = [...new Set([...(service ? [service] : []), ...(scope ? [scope] : []), ...(choices ?? []), ...seen])];
  const picker = services.length > 0 || scope ? (
    <span class="ch-pick"><span class="ch-rel">Service</span> <Select aria-label="Show changes for service" data-testid="changes-service" value={scope ?? ""} onChange={(e: Event) => setPick((e.currentTarget as HTMLSelectElement).value)}
      options={[{ value: "", label: "All services" }, ...services.map((s) => ({ value: s, label: s }))]} /></span>
  ) : null;
  const summary = text ? `${cov}: ${text}` : `${cov}: ${oneLine(first!)}`;
  return (
    <section class="ch" data-testid="changes" data-status={found.status} data-scope={found.scope} data-open={String(open)} aria-label="Changes around this time">
      <div class="ch-bar">
        <span class="ch-k">Changes around this time</span>
        <span class="ch-cov" data-testid="changes-coverage">{cov}</span>
        <span class="ch-one" data-testid="changes-summary" title={summary}>{summary}</span>
        <button type="button" class="ch-more" data-testid="changes-toggle" aria-expanded={open} onClick={() => setOpen(!open)}>{open ? "Less" : "More"}</button>
      </div>
      <div class="ch-body" data-testid="changes-body">
        <div class="ch-h">{picker}{(scope || first?.service) && found.status === "found" && <a class="ch-link" href={link} data-testid="changes-explorer" onClick={(e) => { if (e.metaKey || e.ctrlKey || e.shiftKey || e.button !== 0) return; e.preventDefault(); go(link); }}>Open the logs in Explorer</a>}</div>
        {text ? <p class="ch-none" data-testid="changes-none">{text}</p> : (<>
          {found.scope === "all" && scope && <p class="ch-none" data-testid="changes-scope">Nothing changed for {scope} in this range. These are the changes of other services; one of them may be the cause.</p>}
          <ul class="ch-list" data-testid="changes-list">{found.changes.slice(0, 3).map((c, i) => (
            <li key={i} data-testid="change"><span class="ch-t">{clock(c.timeMs)}</span>{c.service && <strong>{c.service}</strong>}{at !== undefined ? <span class="ch-rel">{relation(c.timeMs, at)}</span> : <span />}<span class="ch-txt">{c.text}</span></li>))}</ul></>)}
      </div>
    </section>
  );
}
