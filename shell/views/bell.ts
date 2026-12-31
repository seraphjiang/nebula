// The notices button in the top bar (administrators): shows how many notices are unread and opens the notices page. Loaded only for administrators.
import type { Api } from "./api";
import { NOTICES_CHANGED } from "./notices-event";

/** Starts the unread count. The answer is a function that stops everything it started (the poll, the listeners, the badge): called when the person signs out (R159-05). */
export function watchNotices(api: Api, btn: HTMLButtonElement, go: (to: string) => void): () => void {
  const badge = document.createElement("span");
  badge.className = "nb-nav-badge";
  badge.dataset.testid = "notices-unread";
  badge.setAttribute("aria-hidden", "true");
  btn.append(badge);
  btn.hidden = false;
  const ac = new AbortController(); // one switch for the click, the notice event and the answers still on the way
  btn.addEventListener("click", () => go("/notices"), { signal: ac.signal });
  const ask = () => {
    if (ac.signal.aborted || document.hidden) return;
    api.get<{ unread: number }>("/v1/notices", { limit: 1 }).then((r) => {
      if (ac.signal.aborted) return;
      const n = Number.isInteger(r.unread) ? r.unread : 0;
      badge.textContent = n > 99 ? "99+" : n > 0 ? String(n) : "";
      badge.hidden = n === 0;
      btn.setAttribute("aria-label", n > 0 ? `Notices, ${n} unread` : "Notices");
      btn.dataset.unread = String(n);
    }, () => { /* the bell stays as it was; the page says what went wrong */ });
  };
  ask();
  const timer = setInterval(ask, 60_000);
  window.addEventListener(NOTICES_CHANGED, ask, { signal: ac.signal });
  return () => { ac.abort(); clearInterval(timer); badge.remove(); btn.hidden = true; };
}
