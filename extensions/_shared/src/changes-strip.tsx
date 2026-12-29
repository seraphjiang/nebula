// The "Changes around this time" strip (X25.dr-2): deploys and releases found in the logs near an incident, so a person who starts from the symptom
// sees what changed. Drawn only when something was found; a missing logs source, a refusal or an empty result draws nothing.
import { useEffect, useState } from "preact/hooks";
import type { ExtensionContext } from "@nebula/sdk";
import { findChanges, relation, type Found } from "./changes";
import { logsLink } from "./links-lite";

const clock = (ms: number) => { const d = new Date(ms), p = (n: number) => String(n).padStart(2, "0"); return `${p(d.getHours())}:${p(d.getMinutes())}`; };
export function ChangesStrip({ ctx, range, at, service, prefer, go }: { ctx: ExtensionContext; range: { from: string; to: string }; at?: number; service?: string; prefer?: { datasource?: string; source?: string }; go: (href: string) => void }) {
  const [found, setFound] = useState<Found | null>(null);
  useEffect(() => { let live = true; setFound(null); void findChanges(ctx, range, service, prefer).then((f) => { if (live) setFound(f); }); return () => { live = false; }; }, [range.from, range.to, service, prefer?.datasource, prefer?.source]);
  if (!found?.changes.length) return null;
  const link = logsLink(service || found.changes[0]!.service || "", range);
  return (
    <section class="ch" data-testid="changes" aria-label="Changes around this time">
      <div class="ch-h"><span class="ch-k">Changes around this time</span>{(service || found.changes[0]!.service) && <a class="ch-link" href={link} data-testid="changes-explorer" onClick={(e) => { if (e.metaKey || e.ctrlKey || e.shiftKey || e.button !== 0) return; e.preventDefault(); go(link); }}>Open the logs in Explorer</a>}</div>
      <ul class="ch-list" data-testid="changes-list">{found.changes.slice(0, 3).map((c, i) => (
        <li key={i} data-testid="change"><span class="ch-t">{clock(c.timeMs)}</span>{c.service && <strong>{c.service}</strong>}{at !== undefined ? <span class="ch-rel">{relation(c.timeMs, at)}</span> : <span />}<span class="ch-txt">{c.text}</span></li>))}</ul>
    </section>
  );
}
