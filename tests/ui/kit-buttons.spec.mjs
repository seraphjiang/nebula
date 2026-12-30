// X25.p37: every button variant and state of the kit meets WCAG AA contrast in light and dark, including the instant after the colour scheme changes
// (the Center spec failed intermittently because the buttons faded their background while axe ran). The catalog is built from the kit's own classes inside the real shell page.
import { writeFileSync } from "node:fs";
import { test, expect } from "../harness/fixtures.mjs";

const VARIANTS = ["", "secondary", "outline", "ghost", "danger", "quiet-danger"];
const SIZES = ["sm", "", "lg"];
const CATALOG = `<div id="p37-cat" style="position:fixed;inset:0 auto auto 0;z-index:99999;padding:16px;background:var(--nb-bg);color:var(--nb-fg);display:grid;gap:10px;max-width:760px">
${["default", "disabled", "loading"].map((state) => `<div class="row" data-state="${state}" style="display:flex;gap:8px;flex-wrap:wrap;align-items:center"><span style="width:70px;font-size:12px">${state}</span>${VARIANTS.map((v) => SIZES.map((z) => `<button type="button" class="nb-btn${v ? " nb-btn-" + v : ""}${z ? " nb-btn-" + z : ""}" data-v="${v || "primary"}" data-z="${z || "md"}"${state === "disabled" ? " disabled" : ""}>${state === "loading" ? '<span class="nb-spinner"></span>' : ""}${v || "Primary"} ${z || "md"}</button>`).join("")).join("")}</div>`).join("")}
</div>`;
const contrast = (page) => page.evaluate(async () => {
  const r = await axe.run(document.getElementById("p37-cat"), { runOnly: { type: "rule", values: ["color-contrast"] } }); // eslint-disable-line no-undef
  return r.violations.flatMap((v) => v.nodes.map((n) => ({ node: n.target.join(" "), html: n.html.slice(0, 90), data: n.any.map((x) => ({ fg: x.data?.fgColor, bg: x.data?.bgColor, ratio: x.data?.contrastRatio })) })));
});

test.describe("kit buttons", () => {
  for (const first of ["light", "dark"]) {
    test(`X25.p37: every variant, size and state passes colour contrast, also right after the scheme changes (start ${first})`, async ({ asRole }, testInfo) => {
      const page = await asRole("admin");
      await page.emulateMedia({ colorScheme: first });
      await page.goto("/"); await page.waitForSelector("html[data-ready]");
      await page.evaluate((html) => document.body.insertAdjacentHTML("beforeend", html), CATALOG);
      // a button must not fade its colours by itself: when the scheme changes the fade passes through colours that fail contrast (the Center failure), and axe sees them
      const fades = await page.evaluate(() => [...document.querySelectorAll("#p37-cat button")].map((b) => ({ k: b.dataset.v + " " + b.dataset.z, p: getComputedStyle(b).transitionProperty, d: getComputedStyle(b).transitionDuration }))
        .filter((x) => x.p.split(",").some((n) => /^(all|color|background|background-color|border-color|border|filter)$/.test(n.trim())) && x.d.split(",").some((d) => parseFloat(d) > 0)).map((x) => `${x.k}: ${x.p}`));
      expect(fades, "buttons that fade colours at rest").toEqual([]);
      const order = first === "light" ? ["light", "dark", "light", "dark"] : ["dark", "light", "dark", "light"];
      for (const [i, scheme] of order.entries()) {
        await page.emulateMedia({ colorScheme: scheme });
        const bad = await contrast(page); // immediately: no wait for any fade
        if (i === 1 || process.env.P37_SHOTS) { const shot = await page.locator("#p37-cat").screenshot(); await testInfo.attach(`buttons-${scheme}-${i}.png`, { body: shot, contentType: "image/png" }); if (process.env.P37_SHOTS) writeFileSync(`${process.env.P37_SHOTS}/p37-buttons-${scheme}-${i}.png`, shot); }
        expect(bad, `${scheme} (switch ${i}): ${JSON.stringify(bad).slice(0, 600)}`).toEqual([]);
      }
      // hover and keyboard focus of each variant, in the scheme the page ends in
      for (const v of VARIANTS) {
        const b = page.locator(`#p37-cat .row[data-state=default] button[data-v="${v || "primary"}"][data-z=md]`);
        await b.hover(); expect(await contrast(page), `hover ${v}`).toEqual([]);
        await b.focus(); await page.keyboard.press("Shift+Tab"); await page.keyboard.press("Tab"); expect(await contrast(page), `focus ${v}`).toEqual([]);
      }
    });
  }
});
