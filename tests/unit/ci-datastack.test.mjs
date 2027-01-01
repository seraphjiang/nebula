// M8.12: the CI job that runs the integration tests against OpenSearch, Prometheus and ClickHouse containers. It must name every container with a pinned
// version, make its credentials in the job (never the box's devdata.env, never a literal), fail when an integration test fails or is skipped, and keep the
// results. The workflow is text here (the job cannot run on this machine); the shape is what a change could break without anyone noticing.
import { test } from "node:test";
import assert from "node:assert/strict";
import { readFileSync, readdirSync } from "node:fs";
import { join, dirname } from "node:path";
import { fileURLToPath } from "node:url";

const root = join(dirname(fileURLToPath(import.meta.url)), "..", "..");
const wf = readFileSync(join(root, ".github/workflows/ci.yml"), "utf8");
const start = wf.indexOf("\n  datastack:");
const job = wf.slice(start + 1, wf.slice(start + 1).search(/\n  [a-z][a-z0-9-]*:\n/) + start + 1);

test("the datastack job exists and names OpenSearch, ClickHouse and Prometheus with pinned versions", () => {
  assert.ok(start > 0, "no datastack job in ci.yml");
  const images = [...job.matchAll(/^\s*image:\s*(\S+)/gm)].map((m) => m[1]);
  images.push(...[...job.matchAll(/docker run[^\n]*\\\n(?:[^\n]*\\\n)*[^\n]*?\b((?:[\w.-]+\/)+[\w.-]+:[\w.-]+)/g)].map((m) => m[1]));
  for (const want of ["opensearchproject/opensearch", "clickhouse/clickhouse-server", "prom/prometheus"]) {
    const hit = images.filter((i) => i.startsWith(want + ":"));
    assert.ok(hit.length >= 1, `${want} is not started by the job (found ${images.join(", ")})`);
    for (const i of hit) assert.match(i.split(":")[1], /^v?\d+\.\d+(\.\d+)?$/, `${i} is not pinned to a version`);
  }
  for (const i of images) assert.ok(!/:latest$|^[^:]+$/.test(i), `${i} has no pinned tag`);
});

test("the credentials are made in the job: no literal secret, no secrets context, never the box's devdata.env", () => {
  for (const m of job.matchAll(/^\s*([A-Za-z_.]*(?:PASSWORD|SECRET|TOKEN|ACCESS_KEY)[A-Za-z_.]*):\s*(.*)$/gm)) {
    assert.match(m[2], /\$\{\{[^}]+\}\}/, `${m[1]} carries a literal: ${m[2]}`);
  }
  assert.ok(!/secrets\./.test(job), "the job reads a repository secret; the stack is throwaway and needs none");
  assert.ok(!/\.config\/nebula|devdata\.env/.test(job.replace(/NEBULA_DEVDATA_ENV: \/nonexistent/, "")), "the job reaches for the box's devdata.env");
  assert.match(job, /NEBULA_DEVDATA_ENV: \/nonexistent/);
  assert.match(job, /NEBULA_DEVDATA: "1"/, "the live tests are opt in by this variable and the job turns it on");
  assert.match(job, /NEBULA_DEV_CH_PASSWORD: ci-\$\{\{ github\.run_id \}\}/);
});

test("a failing or skipped integration test fails the job, and the results are kept either way", () => {
  assert.match(job, /\| tee reports\/devdata\.json\n\s*status=\$\{PIPESTATUS\[0\]\}/, "the exit code of go test is read from the pipeline");
  assert.match(job, /require-ran\.mjs reports\/devdata\.json/);
  assert.match(job, /\|\| status=1\n\s*exit \$status/);
  const up = job.slice(job.indexOf("actions/upload-artifact"));
  assert.match(up, /if: \$\{\{ !cancelled\(\) \}\}/);
  assert.match(up, /path: reports\//);
  assert.match(job, /docker logs/, "container logs are part of the results");
});

test("every test the job requires exists in the package it names", () => {
  const block = job.slice(job.indexOf("require-ran.mjs"), job.indexOf("|| status=1")).replace(/\\\n/g, " ");
  const names = block.split(/\s+/).filter((w) => /^core\/[^:]+:Test\w+$/.test(w));
  assert.ok(names.length >= 8, `only ${names.length} required tests`);
  for (const n of names) {
    const [pkg, name] = n.split(":");
    const src = readdirSync(join(root, pkg)).filter((f) => f.endsWith("_test.go")).map((f) => readFileSync(join(root, pkg, f), "utf8")).join("\n");
    assert.match(src, new RegExp(`^func ${name}\\(`, "m"), `${n} does not exist`);
  }
});

test("G12.1: the live alerting test runs in the job and a skip of it fails the job", () => {
  assert.match(job, /\.\/core\/server\/alerting\/\.\.\./, "the alerting package is in the go test list");
  const req = job.slice(job.indexOf("require-ran.mjs"), job.indexOf("|| status=1"));
  assert.match(req, /core\/server\/alerting:TestLiveAlertPromQLRuleFiresToWebhookSink/);
  assert.match(req, /core\/server\/alerting:TestLiveAlertPromQLRuleDeliversThroughRealNotifyWebhook/, "G12.1b: the real notify service path");
});
