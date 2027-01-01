// Journey telemetry in the shell (X33.2d, docs/REPLAY.md section 4.1, docs/TRACE.md). Loaded on demand, only when config
// telemetry.journey.mode (boot.ui.journey.mode) is local or server, so a deployment with it off downloads and runs none of it.
//
// What this records on its own: route changes, commands (palette, buttons and scripted), shell dialogs and confirmations, client errors,
// sign out. Each is a step with an expectation and an observation. What it never reads: query values, the URL fragment, typed text,
// request or response bodies, titles or names from the page. Everything is untrusted again on the server (S-022), which stamps source,
// tenant and person from the credential and re-applies the redaction.
import { newJourneyService, type JourneyService, type JourneyMode, type JourneyStepHandle, type WireBatch } from "../../packages/sdk/src/journey";

export interface JourneyDeps {
  base: string;
  mode: JourneyMode;
  headers(): Record<string, string>;
  /** The topbar badge (hidden); the shell shows it in server mode so a person can see and pause recording. */
  badge: HTMLButtonElement;
  /** Who is driving: "automation" while window.nebula.commands is in use, else "user". */
  actor(): "user" | "automation" | "agent";
  currentRoute(): string;
  appVersion: string;
  theme(): string;
  locale: string;
}

export interface RouteInfo { template: string; ext: { id: string; version: string } | undefined; params: Record<string, string>; queryKeys: string[]; first: boolean }

export interface ShellJourney {
  service: JourneyService;
  /** A navigation step: expects the route template to be shown. End it with ok when mounted, or error. */
  route(i: RouteInfo): JourneyStepHandle;
  /** A command ran (any source). */
  command(e: { id: string; source: "ui" | "automation"; destructive: boolean; ok: boolean; error?: string; ms: number }): void;
  /** A shell dialog opened or was answered. */
  dialog(id: string, outcome?: "confirmed" | "cancelled" | "opened"): void;
  error(code: string): void;
  signOut(): void;
  /** The traceparent parent for API calls made right now, or null. */
  parent(): { traceId: string; spanId: string } | null;
}

// What the shell knows about its own commands (a hint: replay recomputes the class from the API spec, X33.4a). Everything not listed is "unknown",
// which a replay treats as destructive. The Extensions admin screens run these commands for every button, so they are steps without extra code.
const HINTS: Record<string, "read" | "write" | "destructive"> = {
  "extension.list": "read", "extension.store": "read", "extension.install": "destructive", "extension.approve": "destructive", "extension.policy": "write",
  "extension.enable": "write", "extension.upload": "destructive", "extension.uninstall": "destructive",
};
const bucket = (n: number) => Math.max(100, Math.round(n / 100) * 100);

export async function installJourney(d: JourneyDeps): Promise<ShellJourney> {
  const send = async (b: WireBatch) => {
    const r = await fetch(d.base + "/v1/journeys", { method: "POST", headers: { ...d.headers(), "content-type": "application/json" }, body: JSON.stringify(b), keepalive: true });
    // The server says recording is not on (or the person paused it): stop collecting, do not retry.
    if (r.status === 404) svc.setMode("off");
    else if (r.ok) { try { if ((await r.clone().json()).paused) setPausedUi(true); } catch { /* ignore */ } }
  };
  const svc = newJourneyService({
    mode: d.mode, send,
    meta: () => ({ route: d.currentRoute(), app: d.appVersion, locale: d.locale, theme: d.theme(), viewport: `${bucket(innerWidth)}x${bucket(innerHeight)}`, actor: d.actor() }),
  });
  const shell = svc.handle();

  // Visible indicator and pause (server mode only: in local mode nothing leaves the tab).
  const b = d.badge;
  const setPausedUi = (p: boolean) => {
    svc.setPaused(p);
    b.textContent = p ? "Recording paused" : "Activity recording on";
    b.setAttribute("aria-pressed", String(p));
    b.title = p ? "Recording of your steps is paused. Click to resume." : "Your page visits and actions (not what you type or the data you see) are recorded for this workspace's admins. Click to pause.";
  };
  if (d.mode === "server") {
    b.hidden = false;
    b.dataset.testid = "journey-indicator";
    setPausedUi(false);
    fetch(d.base + "/v1/journeys/pause", { headers: d.headers() }).then((r) => r.ok ? r.json() : null).then((j) => { if (j?.paused) setPausedUi(true); }).catch(() => {});
    b.addEventListener("click", () => {
      const next = !svc.paused();
      setPausedUi(next);
      fetch(d.base + "/v1/journeys/pause", { method: "PUT", headers: { ...d.headers(), "content-type": "application/json" }, body: JSON.stringify({ paused: next }) }).catch(() => {});
    });
    addEventListener("pagehide", () => { void svc.flush(); });
    document.addEventListener("visibilitychange", () => { if (document.visibilityState === "hidden") void svc.flush(); });
  }

  return {
    service: svc,
    route(i) {
      const h = shell.step({
        route: i.template, queryKeys: i.queryKeys, params: i.params,
        action: { kind: i.first ? "load" : "navigate", target: i.ext ? "nav:" + i.ext.id : "nav:shell", classHint: "read" },
        expect: { kind: "route", target: i.template, value: i.template },
      });
      return Object.freeze({
        index: h.index, spanId: h.spanId, observe: h.observe,
        end: h.end,
      });
    },
    command(e) {
      const h = shell.step({ action: { kind: "command", target: e.id, classHint: e.destructive ? "destructive" : (Object.hasOwn(HINTS, e.id) ? HINTS[e.id] : undefined) ?? "unknown" }, expect: { kind: "state", value: "ok" } });
      h.observe({ kind: "state", value: e.ok ? "ok" : "error" });
      h.end(e.ok ? "ok" : "error", e.ok ? undefined : "command." + (e.error ?? "failed"));
      if (e.id === "session.signOut" && e.ok) svc.end(); // signing out ends the journey
    },
    dialog(id, outcome = "opened") {
      const h = shell.step({ action: { kind: "dialog", target: id, classHint: "read" }, expect: { kind: "state", value: outcome } });
      h.observe({ kind: "state", value: outcome });
      h.end(outcome === "cancelled" ? "cancelled" : "ok");
    },
    error(code) { svc.error(code); },
    signOut() { svc.end(); },
    // Only in server mode: in local mode nothing leaves the tab, not even a trace id.
    parent: () => (svc.mode() === "server" ? svc.current() : null),
  };
}
