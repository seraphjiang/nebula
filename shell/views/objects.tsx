// Export and import of the objects of a kind (My extensions, lazy chunk, G10.3b). Walks the pages of GET /v1/ext-objects/{kind}/export
// (`next` token) into one file, and sends a file back in pages through the dry run and the real POST .../import. The server decides
// everything (what is valid, the limits); this page only reads the answers. Ruling G10.3b: a Settings tab for administrators, because the server lets only
// an administrator session (or the extension itself, through ctx.storage) reach an extension's objects; a person without that scope has no page here. A file is DATA from outside: ids and
// problem texts are drawn as text, never as HTML. Each page of an import is all or nothing, but a later page may fail after earlier
// ones were written, and the page says so before and after.
import { useMemo, useRef, useState } from "preact/hooks";
import { Alert as UiAlert, Button, FormField, Select, Switch } from "@nebula/ui";
import { describeError, type Api } from "./api";
import { Loading, useAsync } from "./kit";
import { LoadError } from "./loaderror";

export interface Kind { id: string; ext: string; version: number; title: string; description?: string }
export interface Item { id: string; value: unknown }
export type Scope = "user" | "tenant";
export interface Bundle { format: string; kind: { id: string; version: number }; exportedAt?: string; truncated?: boolean; next?: string; items: Item[] }
interface Line { id: string; pos?: number; status: "create" | "update" | "skip" | "invalid"; problems?: string[] }
interface Report { dryRun: boolean; applied: boolean; created: number; createdBytes: number; updated: number; skipped: number; invalid: number; items?: Line[] }
export interface Totals { created: number; updated: number; skipped: number; invalid: number; lines: Line[] }

export const FORMAT = "nebula.objects/1";
export const PAGE_ITEMS = 500; // the server's limit of objects in a page
export const PAGE_BYTES = 700 * 1024; // under the server's 1 MiB body, with room for the wrapper
/** 72 MiB: an extension may hold 64 MiB (ExtTotalBytes) and a full export adds ids, keys and braces, so a file the page wrote must be one it takes back (R183-02). */
export const MAX_FILE = 72 * 1024 * 1024;
export const TOO_LARGE = `This file is too large to import (over ${MAX_FILE / (1024 * 1024)} MB).`;
const MAX_PAGES = 200; // an export that never ends stops here
const SHOWN = 20;
const enc = encodeURIComponent;

/** Splits items into pages that stay under the count and the size the server takes. */
export function pagesOf(items: Item[]): Item[][] {
  const pages: Item[][] = []; let cur: Item[] = [], bytes = 0;
  for (const it of items) {
    const n = JSON.stringify(it).length + 1;
    if (cur.length && (cur.length >= PAGE_ITEMS || bytes + n > PAGE_BYTES)) { pages.push(cur); cur = []; bytes = 0; }
    cur.push(it); bytes += n;
  }
  if (cur.length) pages.push(cur);
  return pages;
}

/** Reads a file's text. The refusal is plain words; a file is never trusted past the checks here (the server checks again). */
export function parseFile(text: string, kind: Kind): { ok: true; items: Item[]; version: number } | { ok: false; msg: string } {
  let j: unknown;
  try { j = JSON.parse(text); } catch { return { ok: false, msg: "This is not an export file: it is not valid JSON." }; }
  const b = j as Partial<Bundle> | null;
  if (!b || typeof b !== "object" || b.format !== FORMAT || !Array.isArray(b.items) || !b.kind || typeof b.kind.id !== "string") return { ok: false, msg: "This is not an export file from Nebula." };
  if (b.kind.id !== kind.id) return { ok: false, msg: "This file holds a different kind of object than the one chosen above." };
  const seen = new Map<string, number>(); // R182-03: one name twice in a file would be counted twice by the check (the server checks each page on its own)
  for (let i = 0; i < b.items.length; i++) {
    const it = b.items[i] as Partial<Item> | null;
    if (!it || typeof it !== "object" || typeof it.id !== "string" || it.id === "" || !("value" in it)) return { ok: false, msg: `Item ${i + 1} in the file has no name or no content, so nothing can be checked.` };
    const first = seen.get(it.id);
    if (first !== undefined) return { ok: false, msg: `Item ${i + 1} has the same name as item ${first}. Each name may appear once in a file, so nothing can be checked.` };
    seen.set(it.id, i + 1);
  }
  return { ok: true, items: b.items as Item[], version: Number(b.kind.version) || kind.version };
}

/** Walks every page of an export. Stops with a plain error when the server says it is cut off without a way on, or never ends. */
export async function walkExport(api: Api, kind: string, scope: Scope, onPage?: (pages: number, items: number) => void): Promise<{ items: Item[]; pages: number }> {
  const items: Item[] = []; let after = "", pages = 0;
  for (;;) {
    const b = await api.get<Bundle>(`/v1/ext-objects/${enc(kind)}/export`, { scope, limit: PAGE_ITEMS, ...(after ? { after } : {}) });
    pages++; items.push(...(b.items ?? []));
    onPage?.(pages, items.length);
    if (!b.next) {
      if (b.truncated) throw new Error("The export stopped early and the server gave no way to continue. Try again.");
      return { items, pages };
    }
    if (b.next === after || pages >= MAX_PAGES) throw new Error("The export did not end, so it was stopped. Nothing was saved.");
    after = b.next;
  }
}

const body = (kind: Kind, version: number, items: Item[], scope: Scope, replace: boolean, carry?: { objects: number; bytes: number }) =>
  ({ bundle: { format: FORMAT, kind: { id: kind.id, version }, items }, scope, replace, ...(carry ? { carry } : {}) });

/** The dry run of every page; from the second page the totals of the earlier pages go along as `carry` so the limits are judged for the whole file. */
export async function checkPages(api: Api, kind: Kind, version: number, pages: Item[][], scope: Scope, replace: boolean, onPage?: (n: number) => void): Promise<Totals> {
  const t: Totals = { created: 0, updated: 0, skipped: 0, invalid: 0, lines: [] }; let objects = 0, bytes = 0, base = 0;
  for (let i = 0; i < pages.length; i++) {
    onPage?.(i + 1);
    const r = await api.request<Report>("POST", `/v1/ext-objects/${enc(kind.id)}/import`, { query: { dryRun: "true" }, body: body(kind, version, pages[i]!, scope, replace, i ? { objects, bytes } : undefined) });
    t.created += r.created; t.updated += r.updated; t.skipped += r.skipped; t.invalid += r.invalid;
    objects += r.created; bytes += r.createdBytes;
    (r.items ?? []).forEach((l, j) => { if (l.status === "invalid" && t.lines.length < 200) t.lines.push({ ...l, pos: base + j + 1 }); }); // the server blanks a bad id: the place in the file says which object
    base += pages[i]!.length;
  }
  return t;
}

export interface Outcome { done: number; of: number; failed?: string; created: number; updated: number; skipped: number }
/** The real import, page by page; stops at the first page that fails (the pages before it stay written). */
export async function importPages(api: Api, kind: Kind, version: number, pages: Item[][], scope: Scope, replace: boolean, onPage?: (n: number) => void): Promise<Outcome> {
  const o: Outcome = { done: 0, of: pages.length, created: 0, updated: 0, skipped: 0 };
  for (let i = 0; i < pages.length; i++) {
    onPage?.(i + 1);
    try {
      const r = await api.request<Report>("POST", `/v1/ext-objects/${enc(kind.id)}/import`, { body: body(kind, version, pages[i]!, scope, replace) });
      o.created += r.created; o.updated += r.updated; o.skipped += r.skipped; o.done++;
    } catch (e) { o.failed = describeError(e); return o; }
  }
  return o;
}

export const stoppedText = (o: Outcome, replace: boolean): string => o.done === 0
  ? `Nothing was imported. The first page failed: ${o.failed}`
  : `Stopped at page ${o.done + 1} of ${o.of}: ${o.failed} Pages 1 to ${o.done} were imported and stay in place. Nothing from page ${o.done + 1} or later was imported. Run the import again to carry on: objects already there are ${replace ? "replaced" : "skipped"}.`;

/** Which object a problem is about: its name when the server kept one, always its place in the file (a bad name comes back blank). */
export const lineName = (l: { id: string; pos?: number }): string => (l.pos ? `Item ${l.pos}` : "An item") + (l.id ? ` (${l.id})` : " (no usable name)");
const plural = (n: number, one: string, many: string) => `${n.toLocaleString("en-US")} ${n === 1 ? one : many}`;
const slug = (s: string) => s.toLowerCase().replace(/[^a-z0-9]+/g, "-").replace(/^-|-$/g, "").slice(0, 40) || "objects";

/** Compact on purpose: the same page refuses a file over 72 MB, and an extension may hold that much, so the export must not grow it with indentation. */
function download(name: string, data: unknown) {
  const url = URL.createObjectURL(new Blob([JSON.stringify(data)], { type: "application/json" }));
  const a = document.createElement("a"); a.href = url; a.download = name; document.body.appendChild(a); a.click(); a.remove();
  setTimeout(() => URL.revokeObjectURL(url), 1000);
}

export function ObjectsTransfer(p: { api: Api }) {
  const nm = useAsync(() => p.api.get<{ items: { id: string; name?: string }[] }>("/v1/extensions", { limit: 200 }).then((r) => Object.fromEntries(r.items.map((e) => [e.id, e.name ?? "another extension"]))).catch(() => ({} as Record<string, string>)), []);
  const ks = useAsync(() => p.api.get<{ items: Kind[] }>("/v1/ext-objects/kinds").then((r) => r.items ?? []), []);
  const [kindId, setKind] = useState(""); const [scope, setScope] = useState<Scope>("user"); const [replace, setReplace] = useState(false);
  const [busy, setBusy] = useState(""); const [progress, setProgress] = useState("");
  const [note, setNote] = useState<{ tone: "success" | "danger" | "info"; text: string }>();
  const [file, setFile] = useState<{ name: string; items: Item[]; version: number; pages: Item[][] }>();
  const [fileErr, setFileErr] = useState("");
  const [check, setCheck] = useState<{ key: string; t: Totals }>();
  const fileRef = useRef<HTMLInputElement>(null);
  const kinds = ks.data ?? [];
  const kind = kinds.find((k) => k.id === kindId) ?? kinds[0];
  const label = (k: Kind) => kinds.filter((x) => x.title === k.title).length > 1 ? `${k.title} (${nm.data?.[k.ext] ?? "another extension"})` : k.title;
  const key = `${kind?.id}|${scope}|${replace}|${file?.name}|${file?.items.length}`;
  const checked = check?.key === key ? check.t : undefined;
  const reset = () => { setNote(undefined); setCheck(undefined); };
  const opts = useMemo(() => kinds.map((k) => ({ value: k.id, label: label(k) })), [kinds]); // eslint-disable-line

  if (ks.error) return <LoadError a={ks} />;
  if (!ks.data) return <Loading rows={2} />;
  if (!kind) return <p class="nbv-muted" data-testid="objects-none">None of your extensions keep objects that can be exported.</p>;

  const run = async (what: string, fn: () => Promise<void>) => {
    setBusy(what); setProgress(""); reset();
    try { await fn(); } catch (e) { setNote({ tone: "danger", text: describeError(e) }); } finally { setBusy(""); setProgress(""); }
  };
  const doExport = () => run("export", async () => {
    const r = await walkExport(p.api, kind.id, scope, (pg, n) => setProgress(`Reading page ${pg}, ${plural(n, "item", "items")} so far`));
    download(`${slug(kind.title)}-${scope === "user" ? "mine" : "workspace"}.json`, { format: FORMAT, kind: { id: kind.id, version: kind.version }, exportedAt: new Date().toISOString(), items: r.items });
    setNote({ tone: "success", text: r.items.length ? `Exported ${plural(r.items.length, "item", "items")} to a file.` : "There was nothing to export, so the file is empty." });
  });
  const pick = async (f: File | undefined) => {
    reset(); setFile(undefined); setFileErr("");
    if (!f) return;
    if (f.size > MAX_FILE) { setFileErr(TOO_LARGE); return; }
    const r = parseFile(await f.text(), kind);
    if (!r.ok) { setFileErr(r.msg); return; }
    setFile({ name: f.name, items: r.items, version: r.version, pages: pagesOf(r.items) });
  };
  const doCheck = () => run("check", async () => {
    const f = file!; const k = key;
    const t = await checkPages(p.api, kind, f.version, f.pages, scope, replace, (n) => setProgress(`Checking page ${n} of ${f.pages.length}`));
    setCheck({ key: k, t });
  });
  const doImport = () => run("import", async () => {
    const f = file!;
    const o = await importPages(p.api, kind, f.version, f.pages, scope, replace, (n) => setProgress(`Importing page ${n} of ${f.pages.length}`));
    setNote(o.failed ? { tone: "danger", text: stoppedText(o, replace) }
      : { tone: "success", text: `Imported: ${plural(o.created, "object", "objects")} added, ${o.updated.toLocaleString("en-US")} replaced, ${o.skipped.toLocaleString("en-US")} left as they were (already there).` });
    if (!o.failed) { setFile(undefined); setCheck(undefined); if (fileRef.current) fileRef.current.value = ""; } // X25.p36-4: done with this file: no stale "check first" hint, nothing left loaded
  });

  return (
    <div data-testid="objects-transfer">
      <p class="nbv-muted" style="margin:0 0 8px">Nothing is changed until you choose Import.</p>
      <Select label="What to export or import" value={kind.id} options={opts} data-testid="objects-kind" onChange={(e) => { setKind((e.target as HTMLSelectElement).value); setFile(undefined); setFileErr(""); reset(); }}
        hint={kind.description} />
      <Select label="Whose objects" value={scope} data-testid="objects-scope" onChange={(e) => { setScope(((e.target as HTMLSelectElement).value) as Scope); reset(); }}
        options={[{ value: "user", label: "Only mine" }, { value: "tenant", label: "Everyone in this workspace" }]} hint="Your own objects are the ones you saved yourself. The workspace ones are shared by everyone." />
      <div class="nbv-actions" style="margin:8px 0 16px">
        <Button data-testid="objects-export" disabled={!!busy} onClick={doExport}>{busy === "export" ? "Exporting…" : "Export to a file"}</Button>
      </div>
      <FormField label="File to import" htmlFor="objects-file" hint="An export file saved from this page.">
        {/* X25.p36-3: the browser's own control is hidden (still the real input, still named by the label); the kit button opens it */}
        <input ref={fileRef} id="objects-file" type="file" accept=".json,application/json" data-testid="objects-file" tabIndex={-1} style="position:absolute;width:1px;height:1px;opacity:0;overflow:hidden;pointer-events:none" disabled={!!busy} onChange={(e) => void pick((e.target as HTMLInputElement).files?.[0])} />
        <div class="nbx-actions" style="margin:0">
          <Button variant="secondary" data-testid="objects-choose" disabled={!!busy} onClick={() => fileRef.current?.click()}>Choose a file</Button>
          <span class="nbv-muted" data-testid="objects-file-name">{file ? file.name : "No file chosen"}</span>
        </div>
      </FormField>
      {fileErr && <UiAlert tone="danger"><span data-testid="objects-file-error">{fileErr}</span></UiAlert>}
      {file && (
        <div data-testid="objects-file-info">
          <p style="margin:8px 0">The file holds {plural(file.items.length, "item", "items")}{file.pages.length > 1 ? `, sent in ${file.pages.length} pages` : ""}. Each page is imported as a whole or not at all. If a later page fails, the pages before it stay imported.</p>
          <Switch label="Replace objects that already exist" checked={replace} data-testid="objects-replace" onChange={(e) => { setReplace((e.target as HTMLInputElement).checked); reset(); }} />
                    <div class="nbv-actions" style="margin:8px 0">
            <Button variant="secondary" data-testid="objects-check" disabled={!!busy || !file.items.length} onClick={doCheck}>{busy === "check" ? "Checking…" : "Check the file"}</Button>
            <Button data-testid="objects-import" disabled={!!busy || !checked || checked.invalid > 0} onClick={doImport}>{busy === "import" ? "Importing…" : "Import"}</Button>
          </div>
          {!checked && !busy && <p class="nbv-muted">Check the file first. Checking changes nothing.</p>}
        </div>
      )}
      <div role="status" aria-live="polite" data-testid="objects-progress" class="nbv-muted">{progress}</div>
      {checked && (
        <div data-testid="objects-report">
          <p style="margin:8px 0"><strong>{checked.invalid ? "The file has problems." : "The file is fine."}</strong> If imported now: {plural(checked.created, "object", "objects")} added, {checked.updated.toLocaleString("en-US")} replaced, {checked.skipped.toLocaleString("en-US")} left as they are, {checked.invalid.toLocaleString("en-US")} with problems.</p>
          {checked.invalid > 0 && (
            <>
              <p style="margin:4px 0">One object with a problem stops its whole page. Fix the file and check again.</p>
              <ul data-testid="objects-problems">
                {checked.lines.slice(0, SHOWN).map((l) => <li key={l.pos ?? l.id}>{lineName(l)}: {(l.problems ?? ["not valid"]).join("; ")}</li>)}
                {checked.invalid > SHOWN && <li>and {(checked.invalid - SHOWN).toLocaleString("en-US")} more</li>}
              </ul>
            </>
          )}
        </div>
      )}
      {note && <UiAlert tone={note.tone}><span data-testid="objects-note">{note.text}</span></UiAlert>}
    </div>
  );
}
