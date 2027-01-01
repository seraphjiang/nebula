// X25.p38-3: what the page area shows while a deferred extension (G5.1 activationEvents) loads, and when that load fails. Plain DOM built by the shell:
// the normal skeleton of a loading route with a line that names the page, or a plain error with Try again. Nothing here names an extension.

/** The skeleton of a loading route (the same shape the shell draws while a page mounts) with "Loading <name>" said aloud and shown. */
export function loadingBlock(name: string): HTMLElement {
  const box = document.createElement("div");
  box.className = "nb-route-loading";
  box.dataset.testid = "deferred-loading";
  box.setAttribute("role", "status");
  box.setAttribute("aria-label", `Loading ${name}`);
  for (const w of ["40%", "100%", "100%", "70%"]) { const s = document.createElement("span"); s.className = "nb-skeleton"; s.style.width = w; box.append(s); }
  const t = document.createElement("p");
  t.className = "nb-hint";
  t.textContent = `Loading ${name}...`;
  box.append(t);
  return box;
}

/** X25.p39-3: whether a failed load was the network (the file could not be fetched) and not the extension's own code. */
export function isNetworkFailure(err: unknown): boolean {
  const m = String((err as { message?: unknown } | null)?.message ?? err ?? "");
  return /failed to fetch|dynamically imported module|importing a module script failed|networkerror|load failed|network request failed/i.test(m);
}

/** The sentences of the failed block: what happened, and a connection hint only when the network was the cause. */
export function failedText(name: string, err: unknown): string {
  return isNetworkFailure(err)
    ? `${name} could not be loaded. Its files did not arrive: check your connection, then try again.`
    : `${name} could not be loaded because it failed to start. Try again; if it keeps failing, tell an administrator.`;
}

/** A plain sentence and Try again; the button runs `retry` once and the block is replaced by the next thing the shell draws. */
export function failedBlock(name: string, retry: () => void, err?: unknown): HTMLElement {
  const box = document.createElement("div");
  box.className = "nb-route-failed";
  box.dataset.testid = "deferred-failed";
  box.setAttribute("role", "alert");
  const h = document.createElement("h1");
  h.className = "nb-page-title";
  h.textContent = name;
  const p = document.createElement("p");
  p.textContent = failedText(name, err);
  const b = document.createElement("button");
  b.type = "button"; b.className = "nb-btn nb-btn-primary"; b.textContent = "Try again"; b.dataset.testid = "deferred-retry";
  b.addEventListener("click", () => { b.disabled = true; retry(); });
  box.append(h, p, b);
  return box;
}
