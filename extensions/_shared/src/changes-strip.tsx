// The "Changes around this time" strip (X25.dr-2, X25.dr-5): deploys and releases found in the logs near an incident, so a person who starts from the symptom
// sees what changed. It always says something: the lines found, or in words that none was found, that there is no logs source, or why the look failed.
import { useEffect, useState } from "preact/hooks";
import type { ExtensionContext } from "@nebula/sdk";
import { findChanges, relation, type Looked } from "./changes";
import { logsLink } from "./links-lite";

const clock = (ms: number) => { const d = new Date(ms), p = (n: number) => String(n).padStart(2, "0"); return `${p(d.getHours())}:${p(d.getMinutes())}`; };
const day = (iso: string) => { const t = Date.parse(iso); return Number.isFinite(t) ? new Date(t).toISOString().slice(0, 16).replace("T", " ") + " UTC" : iso.replace(/^now-/, "").replace(/^(\d+)([mhd])$/, "$1 $2 ago"); };
export function ChangesStrip({ ctx, range, at, service, prefer, go }: { ctx: ExtensionContext; range: { from: string; to: string }; at?: number; service?: string; prefer?: { datasource?: string; source?: string }; go: (href: string) => void }) {
  const [found, setFound] = useState<Looked | null>(null);
  useEffect(() => { let live = true; setFound(null); void findChanges(ctx, range, service, prefer).then((f) => { if (live) setFound(f); }); return () => { live = false; }; }, [range.from, range.to, service, prefer?.datasource, prefer?.source]);
  if (!found) return <section class="ch" data-testid="changes" data-status="loading" aria-label="Changes around this time" aria-busy="true"><span class="ch-k">Changes around this time</span> <span class="ch-rel">Looking in the logs...</span></section>;
  const first = found.changes[0];
  const link = logsLink(found.scope === "service" ? service ?? "" : first?.service || service || "", range);
  const head = <span class="ch-k">Changes around this time</span>;
  const say = (text: string) => <section class="ch" data-testid="changes" data-status={found.status} aria-label="Changes around this time"><div class="ch-h">{head}</div><p class="ch-none" data-testid="changes-none">{text}</p></section>;
  if (found.status === "nosource") return say("There is no logs data source to look for deploys and releases in.");
  if (found.status === "failed") return say(`Could not look for deploys and releases: ${found.reason}.`);
  if (found.status === "none") return say(`No deploy or release found in this range (${day(range.from)} to ${day(range.to)}), looking for ${found.words.join(", ")} in ${found.source}.`);
  return (
    <section class="ch" data-testid="changes" data-status="found" data-scope={found.scope} aria-label="Changes around this time">
      <div class="ch-h">{head}{(service || first?.service) && <a class="ch-link" href={link} data-testid="changes-explorer" onClick={(e) => { if (e.metaKey || e.ctrlKey || e.shiftKey || e.button !== 0) return; e.preventDefault(); go(link); }}>Open the logs in Explorer</a>}</div>
      {found.scope === "all" && service && <p class="ch-none" data-testid="changes-scope">Nothing changed for {service} in this range. These are the changes of other services; one of them may be the cause.</p>}
      <ul class="ch-list" data-testid="changes-list">{found.changes.slice(0, 3).map((c, i) => (
        <li key={i} data-testid="change"><span class="ch-t">{clock(c.timeMs)}</span>{c.service && <strong>{c.service}</strong>}{at !== undefined ? <span class="ch-rel">{relation(c.timeMs, at)}</span> : <span />}<span class="ch-txt">{c.text}</span></li>))}</ul>
    </section>
  );
}
