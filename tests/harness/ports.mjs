// Free-port helpers for the harnesses that start the real binary (flake-b216).
// A port picked free and handed to the server later can be taken by another process in between (load); the server then
// exits with "address already in use". `startOnFreePort` picks a port, runs the launcher and, when the launcher fails
// with that message, picks a new port and tries again (bounded). Production server behaviour is unchanged.
import { createServer } from "node:net";

export const freePort = () => new Promise((res, rej) => {
  const s = createServer();
  s.listen(0, "127.0.0.1", () => { const p = s.address().port; s.close(() => res(p)); });
  s.on("error", rej);
});

export const isPortClash = (e) => /address already in use|EADDRINUSE/i.test(String(e?.message ?? e));

/** `launch(port)` starts a server on the port and resolves when it is healthy; it must throw an error that carries the server log when the process exits early. */
export async function startOnFreePort(launch, { tries = 3, pick = freePort } = {}) {
  for (let i = 1; ; i++) {
    const port = await pick();
    try { return await launch(port); } catch (e) { if (i >= tries || !isPortClash(e)) throw e; }
  }
}

/**
 * Wait until `url` answers /healthz AND the child we started is still the one alive. When the bind failed ("address already in use") the
 * port belongs to another process, possibly another worker's nebula, and ITS /healthz answers 200: without this check the test would talk to the
 * wrong server (flake-b217: `install nebula.dashboards: 404 not in any registry` on a server that never had it). A server that cannot bind
 * exits within milliseconds of logging `listening`, so after the first 200 we wait `graceMs` and require that the child is still running.
 * `child` is a ChildProcess, `log()` returns what it wrote (included in the error so startOnFreePort sees "address already in use").
 */
export async function waitHealthy(url, child, log, { tries = 600, stepMs = 100, graceMs = 250 } = {}) {
  for (let i = 0; ; i++) {
    let ok = false;
    try { ok = (await fetch(url + "/healthz")).ok; } catch { /* not up yet */ }
    if (ok) {
      await new Promise((r) => setTimeout(r, graceMs));
      if (child.exitCode === null && child.signalCode === null) return;
    }
    if (i > tries || child.exitCode !== null) { try { child.kill("SIGTERM"); } catch { /* gone */ } throw new Error("server did not start: " + String(log()).slice(-2000)); }
    await new Promise((r) => setTimeout(r, stepMs));
  }
}
