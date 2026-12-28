// Developer diagnostics (M2d.5): what the shell knows about itself that a browser cannot show an extension, published read-only as
// window.nebula.diagnostics for the nebula.devtools extension, Playwright and AI agents. See docs/DEVTOOLS.md.
//   - requests: the last 200 API calls made through the shell's own fetch wrappers (shell views, extensions' ctx.api, ctx.data, ctx.storage).
//     Method, path with the query VALUES dropped, status, duration, the server's X-Request-Id, the W3C trace id the shell sent, and the source label.
//     Never a header, a body or a query value: a token or a query text cannot end up here.
//   - extensions: per extension the import and activate times and the error that stopped it.
// Off unless config ui.devtools.enabled (boot.ui.devtools.enabled) and the user is an administrator: otherwise nothing is recorded and every method rejects.
export interface RequestRecord { at: number; method: string; path: string; status: number; ms: number; requestId: string; traceId: string; source: string; error?: string }
export interface ExtensionTiming { id: string; version: string; importMs: number; activateMs: number; at: number; error?: string }

const hex = (n: number) => Array.from(crypto.getRandomValues(new Uint8Array(n)), (b) => b.toString(16).padStart(2, "0")).join("");
/** "/v1/x?a=1&b=2" -> "/v1/x?a&b": the shape of the query without its values. Never throws: malformed percent-encoding keeps the raw key. */
export const redactPath = (u: string): string => {
  const [p, q] = u.split("?", 2) as [string, string | undefined];
  const key = (kv: string) => { const k = kv.split("=")[0]!; try { return decodeURIComponent(k); } catch { return k; } };
  return q ? p + "?" + q.split("&").map(key).filter(Boolean).join("&") : p;
};

export interface PageAccessRecord { at: number; extension: string; what: string; result: string; reason?: string }
export interface Diagnostics {
  enabled(): boolean;
  /** A fetch that records one entry per call and adds a W3C traceparent header (the server honours it when --telemetry is on). */
  fetch(source: string, f?: typeof fetch): typeof fetch;
  extension(t: ExtensionTiming): void;
  requests(): RequestRecord[];
  extensions(): ExtensionTiming[];
  /** R36-01: every ctx.page.capture / ctx.page.context call an extension made, allowed or refused (the last 200). */
  pageAccess(): PageAccessRecord[];
  recordPageAccess(a: PageAccessRecord): void;
  /** Journeys recorded in this tab (local mode), newest last. Empty unless the journey module is on and devtools are enabled. */
  journeys(): unknown[];
  setJourneys(f: () => unknown[]): void;
  clear(): void;
}

export function createDiagnostics(o: { enabled(): boolean; base: string; /** The journey step API calls are made under (server mode only); becomes the traceparent parent, so server spans hang off the step (X33.2d). */ parent?(): { traceId: string; spanId: string } | null }): Diagnostics {
  const reqs: RequestRecord[] = [];
  const exts = new Map<string, ExtensionTiming>();
  const access: PageAccessRecord[] = [];
  let journeys: () => unknown[] = () => [];
  const self: Diagnostics = {
    enabled: o.enabled,
    fetch(source, f = (...a) => fetch(...a)) {
      return async (input, init) => {
        // Devtools must never break a request: any problem while preparing the record means the call goes out untouched.
        let rec: RequestRecord | undefined, headers: Headers | undefined;
        try {
          const parent = o.parent?.() ?? null;
          if (!o.enabled() && !parent) return f(input, init);
          const req = typeof input === "string" || input instanceof URL ? undefined : input;
          const url = new URL(typeof input === "string" ? input : input instanceof URL ? input.href : input.url, globalThis.location?.href ?? "http://localhost/");
          // Only Nebula's own API (same origin, under the base path) is recorded and gets a traceparent; a call to another origin is left alone.
          if (url.origin !== (globalThis.location?.origin ?? url.origin) || !url.pathname.startsWith(o.base + "/")) return f(input, init);
          headers = new Headers(init?.headers ?? req?.headers);
          if (!headers.has("traceparent")) headers.set("traceparent", parent ? `00-${parent.traceId}-${parent.spanId}-01` : `00-${hex(16)}-${hex(8)}-01`);
          const tp = /^00-([0-9a-f]{32})-/.exec(headers.get("traceparent") ?? "");
          rec = { at: Date.now(), method: (init?.method ?? req?.method ?? "GET").toUpperCase(), path: redactPath(url.pathname.slice(o.base.length) + url.search),
            status: 0, ms: 0, requestId: "", traceId: tp?.[1] ?? "", source: headers.get("x-nebula-source") === "automation" ? "automation" : source };
        } catch { return f(input, init); }
        const t0 = performance.now();
        const push = () => { try { if (!o.enabled()) return; rec!.ms = Math.round(performance.now() - t0); reqs.push(rec!); if (reqs.length > 200) reqs.splice(0, reqs.length - 200); } catch { /* recording is best effort */ } };
        try {
          const r = await f(input, { ...init, headers });
          try { rec.status = r.status; rec.requestId = r.headers.get("x-request-id") ?? ""; if (!r.ok) rec.error = `HTTP ${r.status}`; } catch { /* best effort */ }
          push();
          return r;
        } catch (e) { rec.error = String((e as Error)?.name ?? "error"); push(); throw e; }
      };
    },
    extension(t) { if (o.enabled()) exts.set(t.id, t); },
    requests: () => reqs.map((r) => ({ ...r })),
    extensions: () => [...exts.values()].map((e) => ({ ...e })),
    pageAccess: () => access.map((a) => ({ ...a })),
    // Always kept (it is an audit trail of what extensions read), unlike requests, which are only recorded while devtools are on.
    recordPageAccess(a) { access.push(a); if (access.length > 200) access.splice(0, access.length - 200); },
    // every journey carries its trust label: content is a claim of the client until extension bound tokens exist (X32.2, R48-01)
    journeys: () => (o.enabled() ? journeys().map((j) => ({ ...(j as object), trust: "client-claimed" })) : []),
    setJourneys(f) { journeys = f; },
    clear() { reqs.length = 0; },
  };
  return self;
}
