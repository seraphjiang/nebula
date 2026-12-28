// One bridge channel to one sandbox frame (X32.2, ADR 0002 section 15.4/15.5). DOM free: it talks to a MessagePort-like object, so the fuzz
// test can drive it with garbage. It validates every message, counts strikes, watches the heartbeat and decides when the frame is killed.
// It never forwards anything unvalidated and never gives the frame anything but what the host sends through `send`.
import { LIMITS, RateLimiter, V, validateFromFrame, measure, type FromFrame } from "./protocol";

export interface PortLike { postMessage(m: unknown, transfer?: Transferable[]): void; close(): void; onmessage: ((e: { data: unknown }) => void) | null }
export interface ChannelDeps {
  port: PortLike;
  now(): number;
  setInterval(fn: () => void, ms: number): unknown;
  clearInterval(h: unknown): void;
  setTimeout(fn: () => void, ms: number): unknown;
  clearTimeout(h: unknown): void;
  /** A valid message from the frame. Never called after the channel is dead. */
  onMessage(m: FromFrame): void;
  /** The frame must be destroyed (malformed message, too many strikes, missed heartbeat, no ready). Called once. */
  onKill(reason: string): void;
}

export class FrameChannel {
  private seq = 0;           // last accepted frame sequence
  private out = 0;           // our sequence
  private strikes = 0;
  private dead = false;
  private lastBeat: number;
  private rate: RateLimiter;
  private beat: unknown;
  private readyTimer: unknown;
  private renderTimer: unknown;
  ready = false;
  constructor(private d: ChannelDeps) {
    this.rate = new RateLimiter(d.now);
    this.lastBeat = d.now();
    d.port.onmessage = (e) => this.receive(e.data);
    this.beat = d.setInterval(() => { if (d.now() - this.lastBeat > LIMITS.heartbeatMs * (LIMITS.missedBeats + 0.5)) this.kill("no heartbeat"); }, LIMITS.heartbeatMs);
    this.readyTimer = d.setTimeout(() => { if (!this.ready) this.kill("not ready in time"); }, LIMITS.readyMs + 5000);
  }
  get alive(): boolean { return !this.dead; }
  get strikeCount(): number { return this.strikes; }

  /** Expect `rendered` within the limit after the host sent mount or data. */
  expectRendered(ms = LIMITS.renderedMs * 2): void {
    this.d.clearTimeout(this.renderTimer);
    this.renderTimer = this.d.setTimeout(() => this.kill("did not draw in time"), ms);
  }
  private strike(why: string): void { if (++this.strikes >= LIMITS.strikes) this.kill("too many violations (" + why + ")"); }

  private receive(raw: unknown): void {
    if (this.dead) return;
    let size = 64;
    try { size = raw && typeof raw === "object" ? Math.max(64, measure(Object.fromEntries(Object.entries(raw as object).filter(([k]) => k !== "bytes"))) + ((raw as { bytes?: ArrayBuffer }).bytes?.byteLength ?? 0)) : 64; } catch { size = 64; }
    const v = validateFromFrame(raw, this.seq);
    if (!v.ok) { this.kill("malformed message: " + v.reason); return; }
    const isEvent = v.msg.t === "event";
    if (!this.rate.take(size, isEvent)) { this.seq++; this.strike("rate"); return; }
    this.seq++;
    const m = v.msg;
    if (m.t === "heartbeat") { this.lastBeat = this.d.now(); return; }
    this.lastBeat = this.d.now();
    if (m.t === "rendered") this.d.clearTimeout(this.renderTimer);
    if (m.t === "hello" || m.t === "ready") { this.ready = this.ready || m.t === "ready"; if (m.t === "ready") this.d.clearTimeout(this.readyTimer); }
    try { this.d.onMessage(m); } catch { /* the host's handler must not break the channel; the host reports its own errors */ }
  }

  /** Send a message to the frame. Values must be structured-cloneable plain data; `transfer` is only for buffers the host just copied. */
  send(t: string, body: Record<string, unknown> = {}, transfer: Transferable[] = []): void {
    if (this.dead) return;
    try { this.d.port.postMessage({ ...body, v: V, t, seq: ++this.out }, transfer); } catch { this.kill("could not send"); }
  }

  kill(reason: string): void {
    if (this.dead) return;
    this.dead = true;
    this.d.clearInterval(this.beat); this.d.clearTimeout(this.readyTimer); this.d.clearTimeout(this.renderTimer);
    this.d.port.onmessage = null;
    try { this.d.port.close(); } catch { /* already closed */ }
    this.d.onKill(reason);
  }
  /** Normal end (the panel went away): same cleanup, no kill report. */
  close(): void { if (this.dead) return; this.dead = true; this.d.clearInterval(this.beat); this.d.clearTimeout(this.readyTimer); this.d.clearTimeout(this.renderTimer); this.d.port.onmessage = null; try { this.d.port.close(); } catch { /* ignore */ } }
}
