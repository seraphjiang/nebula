// Shared helpers for the browser tests.

/**
 * Extension roots are closed shadow roots (the page cannot reach them through host.shadowRoot). Tests are the one place
 * that may look inside: this init script runs before any page script, records every root by host element and exposes
 * window.__root(host). The shell captures the recording wrapper and boot.js then locks it, exactly as in production.
 */
export async function captureRoots(page, { forceOpen = false } = {}) {
  // forceOpen is for functional tests that drive extension UIs with Playwright locators (which cannot pierce closed roots).
  // Never use it in tests that assert the isolation guarantees.
  await page.addInitScript((forceOpen) => {
    const attach = Element.prototype.attachShadow;
    const roots = new WeakMap();
    Element.prototype.attachShadow = function (init) {
      const r = attach.call(this, forceOpen ? { ...init, mode: "open" } : init);
      roots.set(this, r);
      return r;
    };
    window.__root = (host) => roots.get(host) ?? null;
  }, forceOpen);
}
