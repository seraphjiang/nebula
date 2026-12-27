// X30.3: the quick tour script still completes against the real UI with fake data. scripts/lib/tours.mjs holds the steps (the same ones
// scripts/record-tours.mjs records); this runs every one without pauses and fails, naming the step and its sentence, when a page has drifted
// away from the tour (a renamed control, a moved link). It also checks that the recorded files match the tours: one video, captions and transcript per tour.
import { test, expect } from "@playwright/test";
import { existsSync, readFileSync } from "node:fs";
import { join } from "node:path";
import { bootEnv } from "../../scripts/lib/ux-env.mjs";
import { loadShippedTours, runTour, vtt, transcript } from "../../scripts/lib/tours.mjs";
import { root } from "../harness/env.mjs";

test.describe.configure({ mode: "serial" });
const TOURS = loadShippedTours(); // throws with rule codes when a tour source is invalid
let env;
test.beforeAll(async () => {
  process.env.NEBULA_UI_BIN ||= process.env.NEBULA_BIN || join(root, "bin/nebula");
  env = await bootEnv({ exts: ["explorer", "trace", "metrics", "migrate", "sample-data"], withBare: false, seedFeedback: false });
});
test.afterAll(async () => { await env?.stop(); });

for (const name of Object.keys(TOURS)) {
  test(`tour ${name} completes and ends on a page that has its Help link`, async () => {
    test.setTimeout(180_000);
    const r = await runTour(env, TOURS[name], { slow: false });
    try {
      expect(r.cues.length).toBeGreaterThanOrEqual(7);
      await expect(r.page.getByTestId("help-link").first()).toBeVisible();
      await expect(r.page.getByTestId("help-link").first()).toHaveAttribute("data-help-topic", TOURS[name].topic);
    } finally { await r.close(); }
  });
}

test("the tour files match the tours: sentences, topics and manifest entries", () => {
  const man = JSON.parse(readFileSync(join(root, "extensions/help/nebula.json"), "utf8"));
  for (const [name, tour] of Object.entries(TOURS)) {
    const topic = man.contributes.help.find((t) => t.id === tour.topic);
    expect(topic, `${name}: a topic`).toBeTruthy();
    const v = topic.videos.find((x) => x.src === `web/media/${name}-tour.webm`);
    expect(v, `${name}: the video is in the manifest`).toBeTruthy();
    for (const f of [v.src, v.captions, v.transcript, v.story]) expect(existsSync(join(root, "extensions/help", f)), f).toBe(true);
    // every sentence of the tour is a caption and in the transcript (a tour edited without re-recording fails here)
    const cap = readFileSync(join(root, "extensions/help", v.captions), "utf8"), tx = readFileSync(join(root, "extensions/help", v.transcript), "utf8");
    for (const s of tour.steps) { expect(cap, `${name} caption: ${s.caption}`).toContain(s.caption); expect(tx).toContain(s.caption); }
    // the story the help page shows is the same steps (a tour edited without re-recording fails here)
    const st = JSON.parse(readFileSync(join(root, "extensions/help", v.story), "utf8"));
    expect(st.steps.map((x) => [x.id, x.caption])).toEqual(tour.steps.map((x) => [x.id, x.caption]));
    expect(tx.startsWith(tour.title)).toBe(true);
  }
  // the helpers that write the files are pure and exact
  expect(vtt([{ start: 0, end: 2, text: "A" }, { start: 2.05, end: 4, text: "B" }])).toBe("WEBVTT\n\n1\n00:00:00.000 --> 00:00:02.000\nA\n\n2\n00:00:02.050 --> 00:00:03.950\nB\n");
  expect(transcript("T", [{ text: "A" }, { text: "B" }])).toBe("T\n\nA\n\nB\n");
});
