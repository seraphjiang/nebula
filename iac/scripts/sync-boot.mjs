#!/usr/bin/env node
// One host bootstrap script (iac/common/boot.sh) is used by the CloudFormation, Terraform and CDK projects. This copies it into the
// Terraform module and the CDK assets and into the user data block of the CloudFormation template; --check only reports differences.
//   node iac/scripts/sync-boot.mjs [--check]
import { readFileSync, writeFileSync } from "node:fs";
import { dirname, join } from "node:path";
import { fileURLToPath } from "node:url";

const iac = join(dirname(fileURLToPath(import.meta.url)), "..");
const P = (f) => join(iac, f);
export const BEGIN = "# ---- begin iac/common/boot.sh (a test keeps this block equal to the file) ----";
export const END = "# ---- end iac/common/boot.sh ----";
const INDENT = "                ";

export const source = () => readFileSync(P("common/boot.sh"), "utf8");
export const copies = ["terraform/modules/nebula/boot.sh", "cdk/assets/boot.sh"];

/** The boot script as it sits inside the CloudFormation template (a block scalar), or null when the markers are missing. */
export function templateBlock(text) {
  const a = text.indexOf(BEGIN), b = text.indexOf(END);
  if (a < 0 || b < 0) return null;
  const lines = text.slice(text.indexOf("\n", a) + 1, text.lastIndexOf("\n", b)).split("\n");
  return lines.slice(1).map((l) => (l.startsWith(INDENT) ? l.slice(INDENT.length) : l.trim() === "" ? "" : l)).join("\n") + "\n";
}

export function render(text, script) {
  const a = text.indexOf(BEGIN), b = text.indexOf(END);
  const head = text.slice(0, text.indexOf("\n", a) + 1);
  const dashIndent = text.slice(text.lastIndexOf("\n", a) + 1, a);
  const body = script.split("\n").slice(0, -1).map((l) => (l === "" ? "" : INDENT + l)).join("\n") + "\n";
  return head + dashIndent + "- |\n" + body + text.slice(text.lastIndexOf("\n", b) + 1);
}

export function problems() {
  const out = [], src = source();
  for (const c of copies) if (readFileSync(P(c), "utf8") !== src) out.push(`${c} differs from common/boot.sh`);
  const cfn = readFileSync(P("cloudformation/nebula.yaml"), "utf8");
  if (templateBlock(cfn) !== src) out.push("cloudformation/nebula.yaml user data block differs from common/boot.sh");
  return out;
}

if (process.argv[1] === fileURLToPath(import.meta.url)) {
  if (process.argv.includes("--check")) {
    const p = problems();
    if (p.length) { console.error(p.join("\n") + "\nrun: node iac/scripts/sync-boot.mjs"); process.exit(1); }
    console.log("boot script copies are in sync");
  } else {
    for (const c of copies) writeFileSync(P(c), source());
    const f = P("cloudformation/nebula.yaml");
    writeFileSync(f, render(readFileSync(f, "utf8"), source()));
    console.log("synced");
  }
}
