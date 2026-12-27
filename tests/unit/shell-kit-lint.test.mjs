// Lint-style guard (docs/UX-CRITIQUE.md B1): a bare <button> or <a> in a shell view renders with browser defaults (grey system button,
// blue or purple underlined link) and reads as a proof of concept. Every JSX <button>/<a> in shell/views and shell/agent must carry a class
// (kit classes nb-*, or a view class that styles it), or be the kit's own <Button>. Spreads ({...props}) are allowed: the class comes from the caller.
import { test } from "node:test";
import assert from "node:assert/strict";
import { readdirSync, readFileSync } from "node:fs";
import { join } from "node:path";

const DIRS = ["shell/views", "shell/agent"];
/** The attribute text of each lowercase <button>/<a> opening tag in a TSX source (braces and quotes balanced, so `=>` inside handlers is safe). */
export function bareTags(src) {
  const out = [];
  const re = /<(button|a)(?=[\s>\/])/g;
  let m;
  while ((m = re.exec(src))) {
    let i = re.lastIndex, depth = 0, q = "";
    for (; i < src.length; i++) {
      const c = src[i];
      if (q) { if (c === q && src[i - 1] !== "\\") q = ""; continue; }
      if (c === '"' || c === "'" || c === "`") q = c;
      else if (c === "{") depth++;
      else if (c === "}") depth--;
      else if (c === ">" && depth === 0) break;
    }
    const attrs = src.slice(re.lastIndex, i);
    if (!/(^|\s)class(Name)?\s*=/.test(attrs) && !/\{\s*\.\.\./.test(attrs)) out.push({ tag: m[1], line: src.slice(0, m.index).split("\n").length, attrs: attrs.trim().slice(0, 60) });
  }
  return out;
}

test("the detector finds bare tags and accepts classed ones", () => {
  assert.equal(bareTags('<div><button type="button" onClick={() => go()}>x</button></div>').length, 1);
  assert.equal(bareTags('<a href="/x">x</a>').length, 1);
  assert.equal(bareTags('<a class="nb-link-quiet" href="/x">x</a><button class={cx("a")} onClick={(e) => e}>y</button><button {...rest}>z</button>').length, 0);
  assert.equal(bareTags("<Button>ok</Button><abbr>t</abbr>").length, 0);
});

test("no bare <button> or <a> ships in the shell views or the agent panel", () => {
  const bad = [];
  for (const d of DIRS) for (const f of readdirSync(d).filter((x) => x.endsWith(".tsx"))) {
    for (const t of bareTags(readFileSync(join(d, f), "utf8"))) bad.push(`${d}/${f}:${t.line} <${t.tag} ${t.attrs}>`);
  }
  assert.deepEqual(bad, [], "give each one a kit class (nb-btn via <Button>, nb-link-quiet, nb-iconbtn) or a view class");
});
