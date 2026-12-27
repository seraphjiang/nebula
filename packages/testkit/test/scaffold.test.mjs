// End to end for `nebula ext new --kind viz`: scaffold into a temp dir, check nebula.json against the manifest schema,
// build with the pack's own script (size budget enforced), then run the pack's own conformance tests and a broken
// copy that must fail. Needs `go` on PATH (skipped otherwise).
import { test } from "node:test";
import assert from "node:assert/strict";
import { execFileSync, spawnSync } from "node:child_process";
import { mkdtempSync, mkdirSync, symlinkSync, readFileSync, writeFileSync, readdirSync } from "node:fs";
import { tmpdir } from "node:os";
import { dirname, join, resolve } from "node:path";
import { fileURLToPath } from "node:url";
import Ajv2020 from "ajv/dist/2020.js";

const repo = resolve(dirname(fileURLToPath(import.meta.url)), "../../..");
const haveGo = spawnSync("go", ["version"]).status === 0;
const skip = haveGo ? false : "go is not installed";
const tmp = mkdtempSync(join(tmpdir(), "viz-scaffold-"));
const bin = join(tmp, "nebula");
const dir = join(tmp, "pack");
// a nested `node --test` prints nothing while NODE_TEST_CONTEXT is set
const env = { ...process.env }; delete env.NODE_TEST_CONTEXT;
const run = (cmd, args, cwd) => spawnSync(cmd, args, { cwd, encoding: "utf8", env });

test("scaffold writes a valid pack", { skip, timeout: 240000 }, () => {
  execFileSync("go", ["build", "-o", bin, "./cmd/nebula"], { cwd: repo });
  const r = run(bin, ["ext", "new", dir, "--kind", "viz", "--id", "acme.viz-demo", "--types", "bars,top-n"]);
  assert.equal(r.status, 0, r.stderr);
  const schema = JSON.parse(readFileSync(join(repo, "schema/extension.manifest.schema.json"), "utf8"));
  const validate = new Ajv2020({ strict: false, allErrors: true }).compile(schema);
  const m = JSON.parse(readFileSync(join(dir, "nebula.json"), "utf8"));
  assert.equal(validate(m), true, JSON.stringify(validate.errors));
  assert.deepEqual(m.permissions, ["viz:render"]);
  // the pack depends on the kit and SDK only; link the repository's copies instead of installing from a registry
  mkdirSync(join(dir, "node_modules/@nebula"), { recursive: true });
  for (const n of readdirSync(join(repo, "node_modules"))) if (n !== "@nebula") symlinkSync(join(repo, "node_modules", n), join(dir, "node_modules", n));
  symlinkSync(join(repo, "packages/sdk"), join(dir, "node_modules/@nebula/sdk"));
  symlinkSync(join(repo, "packages/testkit"), join(dir, "node_modules/@nebula/testkit"));
});

test("pack builds within budget and its own tests pass", { skip, timeout: 240000 }, () => {
  const b = run("node", ["scripts/build.mjs"], dir);
  assert.equal(b.status, 0, b.stdout + b.stderr);
  assert.match(b.stdout, /ok\s+acme\.viz\.bars\s+\d+ B gzip of 25600 B/);
  const t = run("node", ["--test"], dir);
  assert.equal(t.status, 0, t.stdout.slice(-2000) + t.stderr);
  assert.match(t.stdout, /# pass 2/);
});

test("the size budget fails the build, and a broken type fails the pack tests", { skip, timeout: 240000 }, () => {
  const pj = JSON.parse(readFileSync(join(dir, "package.json"), "utf8"));
  writeFileSync(join(dir, "package.json"), JSON.stringify({ ...pj, nebula: { budgetGz: 100 } }));
  const over = run("node", ["scripts/build.mjs"], dir);
  assert.equal(over.status, 1);
  assert.match(over.stdout + over.stderr, /OVER acme\.viz\.bars/);
  writeFileSync(join(dir, "package.json"), JSON.stringify(pj));
  const f = join(dir, "src/bars/index.ts");
  writeFileSync(f, readFileSync(f, "utf8").replace("var(--nb-accent); }\n.bar:focus", "#ff0000; }\n.bar:focus"));
  const t = run("node", ["--test", "--test-name-pattern=acme.viz.bars"], dir);
  assert.notEqual(t.status, 0);
  assert.match(t.stdout, /no-literal-colours/);
});
