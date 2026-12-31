// R159-05: the notices bell stops its poll, its listeners and its badge when it is stopped (sign-out).
import { test, mock } from "node:test";
import assert from "node:assert/strict";
import { watchNotices } from "../../shell/views/bell";
import { NOTICES_CHANGED } from "../../shell/views/notices-event";
import { doc, fakeApi, settle, win } from "./harness";

test("the bell polls every minute until it is stopped, then asks no more and leaves nothing behind", async () => {
  mock.timers.enable({ apis: ["setInterval"] });
  try {
    let unread = 2;
    const api = fakeApi({ "GET /v1/notices": () => ({ items: [], unread }) });
    const btn = doc.createElement("button") as HTMLButtonElement; btn.hidden = true; doc.body.appendChild(btn);
    const go: string[] = [];
    const stop = watchNotices(api, btn, (t) => go.push(t));
    await settle();
    const asked = () => api.calls.filter((c) => c.path === "/v1/notices").length;
    assert.equal(asked(), 1, "asks once on start");
    assert.equal(btn.hidden, false);
    assert.equal(btn.getAttribute("aria-label"), "Notices, 2 unread");
    mock.timers.tick(60_000); await settle();
    assert.equal(asked(), 2, "and again after a minute");
    stop();
    assert.equal(btn.hidden, true);
    assert.equal(btn.querySelector("span"), null, "the badge is gone");
    mock.timers.tick(180_000); await settle();
    win.dispatchEvent(new win.Event(NOTICES_CHANGED));
    await settle();
    assert.equal(asked(), 2, "no poll and no listener after stop");
    btn.click();
    assert.deepEqual(go, [], "the click is not handled either");
    stop(); // stopping twice is harmless
    btn.remove();
  } finally { mock.timers.reset(); }
});
