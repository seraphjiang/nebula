// Accessibility check with axe-core. The library comes from node_modules (a normal devDependency) and is injected
// from disk, so the run needs no CDN and no network.
import { createRequire } from "node:module";
import { expect } from "@playwright/test";

export const axePath = createRequire(import.meta.url).resolve("axe-core/axe.min.js");

/** Impact levels that fail a test. Lower levels are attached to the report but do not fail. */
export const FAIL_ON = (process.env.NEBULA_UI_A11Y_FAIL_ON || "serious,critical").split(",");

/**
 * opts.include   CSS selector to limit the scan (default: the whole page)
 * opts.disable   rule ids to switch off, each with a reason in the test (documented exceptions only)
 * opts.failOn    impact levels that fail (default serious and critical)
 */
export async function checkA11y(page, testInfo, { include, disable = [], failOn = FAIL_ON } = {}) {
  // axe is preloaded by an init script (before the shell freezes the built-ins, which axe's setup cannot run under);
  // pages without that preload get it injected here.
  if (!(await page.evaluate(() => typeof window.axe === "object"))) await page.addScriptTag({ path: axePath });
  const result = await page.evaluate(async ({ include, disable }) => {
    // eslint-disable-next-line no-undef
    return await axe.run(include ? { include: [include] } : document, {
      runOnly: { type: "tag", values: ["wcag2a", "wcag2aa", "wcag21a", "wcag21aa", "best-practice"] },
      rules: Object.fromEntries(disable.map((id) => [id, { enabled: false }])),
    });
  }, { include, disable });
  const summary = result.violations.map((v) => ({ id: v.id, impact: v.impact, help: v.help, url: v.helpUrl, nodes: v.nodes.map((n) => n.target.join(" ")) }));
  await testInfo.attach("axe-violations.json", { body: JSON.stringify(summary, null, 2), contentType: "application/json" });
  const failing = summary.filter((v) => failOn.includes(v.impact));
  expect(failing, "accessibility violations (impact " + failOn.join("/") + ")").toEqual([]);
  return summary;
}
