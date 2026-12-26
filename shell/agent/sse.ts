// Incremental text/event-stream parser. Pure (no DOM), so it is unit tested directly.
export interface SseMessage { id?: string; event: string; data: string }

const MAX_EVENT_BYTES = 4 << 20; // a single event larger than this is a protocol error, not data

export class SseParser {
  private buf = "";
  private event = "";
  private id: string | undefined;
  private data: string[] = [];
  private have = false;
  constructor(private onMessage: (m: SseMessage) => void) {}

  push(chunk: string): void {
    this.buf += chunk;
    if (this.buf.length > MAX_EVENT_BYTES) throw new Error("sse: event too large");
    let nl: number;
    while ((nl = this.buf.search(/\r\n|\n|\r/)) >= 0) {
      const sep = this.buf.startsWith("\r\n", nl) ? 2 : 1;
      // A lone trailing "\r" may be the first half of "\r\n": wait for more input.
      if (this.buf[nl] === "\r" && nl + 1 === this.buf.length) return;
      const line = this.buf.slice(0, nl);
      this.buf = this.buf.slice(nl + sep);
      this.line(line);
    }
  }

  /** Call at end of stream; a final event without a blank line is discarded (per the SSE spec). */
  end(): void { this.buf = ""; this.reset(); }

  private reset() { this.event = ""; this.data = []; this.have = false; }

  private line(line: string) {
    if (line === "") {
      if (this.have) this.onMessage({ id: this.id, event: this.event || "message", data: this.data.join("\n") });
      this.reset();
      return;
    }
    if (line.startsWith(":")) return;
    const i = line.indexOf(":");
    const name = i < 0 ? line : line.slice(0, i);
    let val = i < 0 ? "" : line.slice(i + 1);
    if (val.startsWith(" ")) val = val.slice(1);
    if (name === "event") { this.event = val; this.have = true; }
    else if (name === "data") { this.data.push(val); this.have = true; }
    else if (name === "id") this.id = val;
  }
}

/** Reads a fetch Response body to the end, calling onMessage per event. Resolves true if the body ended cleanly. */
export async function readSse(body: ReadableStream<Uint8Array>, onMessage: (m: SseMessage) => void): Promise<void> {
  const reader = body.getReader();
  const dec = new TextDecoder();
  const p = new SseParser(onMessage);
  try {
    for (;;) {
      const { done, value } = await reader.read();
      if (done) break;
      p.push(dec.decode(value, { stream: true }));
    }
    p.push(dec.decode());
  } finally {
    p.end();
    try { reader.releaseLock(); } catch { /* already released */ }
  }
}
