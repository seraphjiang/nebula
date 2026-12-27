import { useEffect, useRef, useState } from "preact/hooks";
import { Alert, Button, Checkbox, Icon } from "@nebula/ui";
import { Segmented } from "@nebula/ui/data";
import type { PageContextEntry } from "@nebula/sdk";
import { CATEGORIES, MAX_TEXT, type Category, type DraftStore, type Draft } from "./draft";
import { ALLOWED, applyBoxes, boxFrom, nudge, type Box } from "./image";

function useDraft(x: DraftStore): Draft {
  const [, bump] = useState(0);
  useEffect(() => { const off = x.subscribe(() => bump((n) => n + 1)); bump((n) => n + 1); return off; }, [x]);
  return x.get();
}

/** The picture with the hidden areas drawn in. Drag on it to add an area; every area is a focusable box (arrows move, Shift+arrows resize, Delete removes). */
function Preview({ x, st }: { x: DraftStore; st: Draft }) {
  const cv = useRef<HTMLCanvasElement>(null);
  const wrap = useRef<HTMLDivElement>(null);
  const [drag, setDrag] = useState<{ x0: number; y0: number; x1: number; y1: number } | null>(null);
  const shot = st.shot!;
  useEffect(() => {
    const c = cv.current; if (!c) return;
    const out = applyBoxes(shot.canvas, st.boxes);
    c.width = out.width; c.height = out.height;
    c.getContext("2d")!.drawImage(out, 0, 0);
  }, [st.rev, shot]);
  const frac = (e: PointerEvent) => { const r = wrap.current!.getBoundingClientRect(); return { x: Math.min(1, Math.max(0, (e.clientX - r.left) / r.width)), y: Math.min(1, Math.max(0, (e.clientY - r.top) / r.height)) }; };
  const down = (e: PointerEvent) => { if ((e.target as HTMLElement).closest("[data-box]")) return; const p = frac(e); wrap.current!.setPointerCapture(e.pointerId); setDrag({ x0: p.x, y0: p.y, x1: p.x, y1: p.y }); };
  const move = (e: PointerEvent) => { if (!drag) return; const p = frac(e); setDrag({ ...drag, x1: p.x, y1: p.y }); };
  const up = () => { if (!drag) return; const b = boxFrom(drag.x0, drag.y0, drag.x1, drag.y1); if (Math.abs(drag.x1 - drag.x0) > 0.01 && Math.abs(drag.y1 - drag.y0) > 0.01) x.addBox(b); setDrag(null); };
  const key = (i: number, b: Box) => (e: KeyboardEvent) => {
    if (e.key === "Delete" || e.key === "Backspace") { e.preventDefault(); x.removeBox(i); return; }
    if (e.key.startsWith("Arrow")) { e.preventDefault(); x.updateBox(i, nudge(b, e.key, e.shiftKey, e.altKey)); }
  };
  const pct = (b: Box) => ({ left: `${b.x * 100}%`, top: `${b.y * 100}%`, width: `${b.w * 100}%`, height: `${b.h * 100}%` });
  return (
    <div class="fb-shot">
      <div class="fb-shot-frame" ref={wrap} onPointerDown={down} onPointerMove={move} onPointerUp={up} data-testid="shot-frame">
        <canvas ref={cv} class="fb-shot-img" role="img" aria-label={`Screenshot, ${shot.width} by ${shot.height} pixels, ${st.boxes.length} hidden area${st.boxes.length === 1 ? "" : "s"}`} data-testid="shot-preview" />
        {st.boxes.map((b, i) => (
          <div key={i} data-box="" class="fb-box" style={pct(b)} tabIndex={0} role="group" aria-label={`Hidden area ${i + 1}. Arrow keys move it, Shift and arrows resize it, Delete removes it.`} onKeyDown={key(i, b)} data-testid={`box-${i}`}>
            <button type="button" class="fb-box-x" aria-label={`Remove hidden area ${i + 1}`} onClick={() => x.removeBox(i)}><Icon name="x" size={12} /></button>
          </div>
        ))}
        {drag && <div class="fb-box fb-box-live" style={pct(boxFrom(drag.x0, drag.y0, drag.x1, drag.y1))} aria-hidden="true" />}
      </div>
      <p class="fb-hint" data-testid="shot-note">
        {shot.source === "capture" ? `Captured from this page${shot.blanked ? `; ${shot.blanked} sensitive field${shot.blanked === 1 ? " was" : "s were"} hidden for you` : ""}.` : "Pasted image; its hidden details (location, camera, comments) were removed."}
        {" "}Drag on the picture to blur anything else you do not want to share.
      </p>
    </div>
  );
}

function Entry({ e }: { e: PageContextEntry }) {
  return (
    <details class="fb-entry" data-included={e.included ? "true" : "false"} data-testid={`ctx-${e.id}`}>
      <summary>
        <span class="fb-entry-name">{e.label}</span>
        {e.sensitive && <span class="fb-tag">Page data</span>}
        <span class="fb-entry-size">{e.included ? `${e.bytes} B` : "Not sent"}</span>
      </summary>
      {e.included ? <pre class="fb-pre" tabIndex={0}>{e.json}</pre> : <p class="fb-hint">Turn on "Include page data" to send this.</p>}
    </details>
  );
}

export function Compose({ x, onDone, onClose }: { x: DraftStore; onDone: () => void; onClose: () => void }) {
  const st = useDraft(x);
  const cat = CATEGORIES.find((c) => c.value === st.category)!;
  const busy = st.busy !== "";
  const taRef = useRef<HTMLTextAreaElement>(null);
  const onPaste = (e: ClipboardEvent) => {
    const cd = e.clipboardData; if (!cd) return;
    const file = [...cd.files].find((f) => (ALLOWED as readonly string[]).includes(f.type)) ?? [...cd.items].map((i) => (i.kind === "file" ? i.getAsFile() : null)).find((f) => f && (ALLOWED as readonly string[]).includes(f.type));
    if (file) { e.preventDefault(); void x.attach(file).catch(() => undefined); return; }
    if (cd.files.length) { e.preventDefault(); void x.attach(cd.files[0]!).catch(() => undefined); return; } // refused with a clear message
    const t = cd.getData("text/plain");
    const onField = (e.target as HTMLElement | null)?.closest?.("textarea,input");
    if (t && !onField) { e.preventDefault(); x.appendText(t); }
  };
  const hadShot = useRef(false);
  useEffect(() => { // after a capture or a paste the message field stays in view (the picture is added below it)
    if (st.shot && !hadShot.current) taRef.current?.scrollIntoView({ block: "nearest" });
    hadShot.current = !!st.shot;
  }, [st.shot]);
  const sensitiveCount = st.report?.entries.filter((e) => e.sensitive).length ?? 0;

  if (st.sent) {
    return (
      <div class="fb-done" data-testid="sent">
        <span class="fb-done-icon"><Icon name="check-circle" size={28} /></span>
        <h3>Thank you, it is sent</h3>
        <p>The admins of this workspace will see it in their feedback inbox. You can follow its status under Feedback.</p>
        <div class="fb-actions"><Button variant="outline" onClick={onDone} data-testid="see-mine">See what I sent</Button><Button onClick={onClose} data-testid="done">Close</Button></div>
      </div>
    );
  }
  return (
    <form class="fb-form" onSubmit={(e) => { e.preventDefault(); void x.submit().catch(() => undefined); }} onPaste={onPaste} data-testid="feedback-form" aria-busy={busy}>
      <div class="fb-row">
        <Segmented label="Kind of feedback" size="sm" value={st.category} onChange={(v) => x.setCategory(v as Category)} options={CATEGORIES.map((c) => ({ value: c.value, label: c.label }))} />
      </div>
      <div class="nb-field">
        <label class="nb-label" for="fb-text">Your message</label>
        <textarea id="fb-text" ref={taRef} class="nb-input fb-text" rows={5} maxLength={MAX_TEXT} value={st.text} placeholder={cat.hint} data-testid="feedback-text" autofocus
          onInput={(e) => x.setText((e.target as HTMLTextAreaElement).value)} aria-describedby="fb-text-d" />
        <span id="fb-text-d" class="nb-hint">{st.text.length} of {MAX_TEXT} characters. Plain text only.</span>
      </div>

      <fieldset class="fb-set">
        <legend>Picture <span class="fb-opt">optional</span></legend>
        {st.shot ? <Preview x={x} st={st} /> : (
          <p class="fb-hint">Show what you see. We take a picture of this page for you (sensitive fields are hidden), or you can paste one.</p>
        )}
        <div class="fb-row fb-tools">
          <Button variant="outline" size="sm" loading={st.busy === "capture"} disabled={busy} onClick={() => void x.capture().catch(() => undefined)} data-testid="capture"><Icon name="layout-grid" size={14} />{st.shot?.source === "capture" ? "Capture again" : "Capture this page"}</Button>
          <Button variant="outline" size="sm" loading={st.busy === "paste"} disabled={busy} onClick={() => void x.pasteFromClipboard().catch(() => undefined)} data-testid="paste"><Icon name="copy" size={14} />Paste from clipboard</Button>
          {st.shot && <Button variant="ghost" size="sm" disabled={busy} onClick={() => x.addBox({ x: 0.35, y: 0.4, w: 0.3, h: 0.12 })} data-testid="add-box"><Icon name="lock" size={14} />Hide an area</Button>}
          {st.shot && <Button variant="ghost" size="sm" disabled={busy} onClick={() => x.removeImage()} data-testid="remove-shot"><Icon name="trash" size={14} />Remove picture</Button>}
        </div>
        <p class="fb-hint">You can also press Ctrl+V (Cmd+V on a Mac) anywhere in this window to paste an image or text.</p>
      </fieldset>

      <div class="fb-details" data-testid="page-details">
        <Checkbox label="Attach page details (optional)" description="Page, versions, window size, theme, browser and recent errors. Nothing is attached unless you tick this." checked={st.includeContext} onChange={(e) => x.setIncludeContext((e.target as HTMLInputElement).checked)} data-testid="include-context" />
        {st.includeContext && st.report && (
          <details class="fb-ctx" data-testid="context-list" open>
            <summary class="fb-hint">This is exactly what will be sent ({st.report.entries.length} item{st.report.entries.length === 1 ? "" : "s"}). Open an item to read it.</summary>
            {st.report.entries.filter((e) => !e.sensitive).map((e) => <Entry key={e.id} e={e} />)}
            <Checkbox label="Include page data" description={`What the page shows the assistant: names, counts and settings of what is open (${sensitiveCount} item${sensitiveCount === 1 ? "" : "s"}). May contain query text or names. Secrets are always removed.`} checked={st.includeSensitive} onChange={(e) => x.setIncludeSensitive((e.target as HTMLInputElement).checked)} data-testid="include-sensitive" />
            {st.report.entries.filter((e) => e.sensitive).map((e) => <Entry key={e.id} e={e} />)}
          </details>
        )}
      </div>

      <div class="fb-live" aria-live="polite">
        {st.error && <Alert tone="danger" title={st.error}>{st.hint}</Alert>}
      </div>
      <div class="fb-foot">
        <p class="fb-hint fb-who">Goes to the admins of this workspace, with your name.</p>
        <div class="fb-actions">
          <Button variant="outline" onClick={onClose} data-testid="cancel">Cancel</Button>
          <Button type="submit" loading={st.busy === "submit"} disabled={busy && st.busy !== "submit"} data-testid="send">Send feedback</Button>
        </div>
      </div>
    </form>
  );
}
