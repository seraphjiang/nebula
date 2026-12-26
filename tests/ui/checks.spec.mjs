// Self tests of the accessibility and visual checks: they must pass clean pages, tolerate noise, and fail real problems.
// Failing cases are marked test.fail(), so this file is green only when the checks really fire.
import { test, expect } from "../harness/fixtures.mjs";

const page1 = (extra = "") => `<!doctype html><html lang="en"><head><title>t</title><style>body{margin:0}main div{width:200px;height:100px;background:#2a6;}</style></head><body><main><h1>Title</h1><div></div>${extra}</main></body></html>`;

test.describe("accessibility", () => {
  test("a clean page passes", async ({ page, a11y }) => {
    await page.setContent(page1("<button>Go</button>"));
    expect(await a11y(page)).toEqual([]);
  });
  test("a page with an unlabeled image and button fails", async ({ page, a11y }) => {
    test.fail();
    await page.setContent(page1('<img src="data:image/gif;base64,R0lGODlhAQABAAAAACw="><button></button>'));
    await a11y(page);
  });
  test("an exception can be made for one rule, in the open", async ({ page, a11y }) => {
    await page.setContent(page1('<img src="data:image/gif;base64,R0lGODlhAQABAAAAACw=">'));
    await a11y(page, { disable: ["image-alt"] });
  });
});

test.describe("visual snapshots", () => {
  const box = (px = 0) => page1(px ? `<i style="position:absolute;left:0;top:0;width:${px}px;height:${px}px;background:#000"></i>` : "");
  test("baseline", async ({ page }) => {
    await page.setContent(box());
    await expect(page.locator("main")).toHaveScreenshot("box.png");
  });
  // Both compare against the baseline above, so they must never write it (an update run would let the last writer win).
  test.beforeEach(({}, info) => { if (info.title !== "baseline") test.skip(["all", "changed"].includes(info.config.updateSnapshots), "compares against the baseline; skipped while updating"); });
  test("a couple of pixels of noise stay within the threshold", async ({ page }) => {
    await page.setContent(box(3));
    await expect(page.locator("main")).toHaveScreenshot("box.png");
  });
  test("a real layout change fails", async ({ page }) => {
    test.fail();
    await page.setContent(box(120));
    await expect(page.locator("main")).toHaveScreenshot("box.png");
  });
});
