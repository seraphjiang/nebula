// X25.flake-7/11: under load the shell may not have attached its key handler when the first Ctrl+K is pressed, so the press is lost.
// Press again until the palette shows.
import { expect } from "@playwright/test";

export async function openPalette(page) {
  const palette = page.getByTestId("palette");
  await expect(async () => {
    if (!(await palette.isVisible())) await page.keyboard.press("Control+k");
    await expect(palette).toBeVisible({ timeout: 1500 });
  }).toPass({ timeout: 20_000 });
}
