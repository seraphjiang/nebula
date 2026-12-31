import test from "node:test";
import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import { existsSync, mkdtempSync, readFileSync, readdirSync, rmSync, statSync } from "node:fs";
import { tmpdir } from "node:os";
import { join, relative } from "node:path";
import { fileURLToPath } from "node:url";
import YAML from "yaml";
import { problems as bootProblems } from "../../iac/scripts/sync-boot.mjs";

// IAC-1: the infrastructure as code projects (iac/). Static checks that need no cloud, cluster or network: every data file parses, each
// tool has a version parameter and a retained data volume, nothing secret-looking is committed, the shared boot script copies agree and the
// pack script produces the right bundle. The tools themselves (helm, terraform, cfn-lint, cdk) are run by `make -C iac check`.
const root = join(fileURLToPath(import.meta.url), "../../..");
const iac = join(root, "iac");
const VERSION = readFileSync(join(root, "VERSION"), "utf8").trim();
const read = (f) => readFileSync(join(iac, f), "utf8");
const SKIP = new Set(["node_modules", "cdk.out", "dist", ".terraform"]);

function* walk(dir) {
  for (const n of readdirSync(dir)) {
    if (SKIP.has(n)) continue;
    const p = join(dir, n);
    if (statSync(p).isDirectory()) yield* walk(p); else yield p;
  }
}
const files = [...walk(iac)];
const isHelmTemplate = (p) => relative(iac, p).startsWith("k8s/helm/nebula/templates/");
const textFiles = files.filter((p) => !/package-lock\.json$/.test(p));

test("every JSON and YAML file in iac parses (Helm templates are checked by helm)", () => {
  let n = 0;
  for (const p of files) {
    if (isHelmTemplate(p)) continue;
    if (/\.json$/.test(p)) { JSON.parse(readFileSync(p, "utf8")); n++; }
    else if (/\.ya?ml$/.test(p) || /params\.example$/.test(p) === false && /\.example$/.test(p) === false && false) {
      const docs = YAML.parseAllDocuments(readFileSync(p, "utf8"));
      for (const d of docs) assert.deepEqual(d.errors.map(String), [], p);
      n++;
    }
  }
  assert.ok(n >= 8, `parsed only ${n} files`);
});

test("each tool takes the version as one plain value, and the chart follows VERSION", () => {
  const cfn = YAML.parse(read("cloudformation/nebula.yaml"), { customTags: [] , logLevel: "silent" });
  assert.ok(cfn.Parameters.NebulaVersion && cfn.Parameters.NebulaVersion.Default === undefined, "CloudFormation NebulaVersion has no default");
  assert.match(read("terraform/modules/nebula/variables.tf"), /variable "nebula_version" \{[^}]*type\s*=\s*string/s);
  assert.match(read("cdk/lib/nebula-stack.ts"), /nebulaVersion: string;/);
  assert.match(read("cdk/bin/nebula.ts"), /need\("nebulaVersion"\)/);
  const chart = YAML.parse(read("k8s/helm/nebula/Chart.yaml"));
  assert.equal(chart.version, VERSION);
  assert.equal(chart.appVersion, VERSION);
  const values = YAML.parse(read("k8s/helm/nebula/values.yaml"));
  assert.equal(values.image.tag, "", "the tag defaults to the chart appVersion");
  assert.ok("digest" in values.image, "an image can be pinned by digest");
  for (const f of ["k8s/helm/nebula/templates/_helpers.tpl", "cloudformation/nebula.yaml", "terraform/modules/nebula/main.tf", "cdk/lib/nebula-stack.ts"]) assert.match(read(f), /digest/i, f);
});

test("every tool keeps the data on a persistent volume that survives an update and a delete, with exactly one writer", () => {
  const sts = read("k8s/helm/nebula/templates/statefulset.yaml");
  assert.match(sts, /kind: StatefulSet/);
  assert.match(sts, /replicas: 1\b/);
  assert.match(sts, /volumeClaimTemplates:/);
  assert.match(sts, /whenDeleted: Retain/);
  assert.match(sts, /whenScaled: Retain/);

  const cfn = YAML.parse(read("cloudformation/nebula.yaml"), { logLevel: "silent" });
  const vol = Object.values(cfn.Resources).find((r) => r.Type === "AWS::EC2::Volume");
  assert.ok(vol, "CloudFormation has a data volume");
  assert.ok(["Snapshot", "Retain"].includes(vol.DeletionPolicy) && ["Snapshot", "Retain"].includes(vol.UpdateReplacePolicy), "volume retention");
  assert.equal(vol.Properties.Encrypted, true);
  const asg = Object.values(cfn.Resources).find((r) => r.Type === "AWS::AutoScaling::AutoScalingGroup");
  assert.equal(asg.Properties.MaxSize, "1");
  assert.equal(asg.UpdatePolicy.AutoScalingRollingUpdate.MinInstancesInService, 0);

  const tf = read("terraform/modules/nebula/main.tf");
  assert.match(tf, /resource "aws_ebs_volume" "data"[\s\S]*?encrypted\s*=\s*true[\s\S]*?prevent_destroy\s*=\s*true/);
  assert.match(tf, /max_size\s*=\s*1\b/);
  assert.match(tf, /min_healthy_percentage\s*=\s*0\b/);

  const cdk = read("cdk/lib/nebula-stack.ts");
  assert.match(cdk, /encrypted: true/);
  assert.match(cdk, /RemovalPolicy\.(SNAPSHOT|RETAIN)/);
  assert.match(cdk, /maxCapacity: 1\b/);
  assert.match(cdk, /minInstancesInService: 0\b/);
});

test("security defaults are in every project", () => {
  const values = YAML.parse(read("k8s/helm/nebula/values.yaml"));
  assert.equal(values.networkPolicy.enabled, true);
  assert.equal(values.ingress.enabled, false, "no public entry unless asked for");
  const sts = read("k8s/helm/nebula/templates/statefulset.yaml");
  for (const need of ["- --auth", "runAsNonRoot: true", "readOnlyRootFilesystem: true", "drop: [ALL]", "RuntimeDefault", "automountServiceAccountToken: false"]) assert.ok(sts.includes(need), `statefulset lacks ${need}`);
  assert.match(read("k8s/helm/nebula/templates/networkpolicy.yaml"), /policyTypes: \[Ingress, Egress\]/);
  for (const f of ["cloudformation/nebula.yaml", "terraform/modules/nebula/main.tf", "cdk/lib/nebula-stack.ts"]) {
    const t = read(f);
    assert.match(t, /HttpTokens: required|http_tokens\s*=\s*"required"|requireImdsv2: true/, `${f}: IMDSv2`);
    assert.match(t, /TLS13/, `${f}: TLS policy`);
    assert.doesNotMatch(t, /FromPort: 22\b|from_port\s*=\s*22\b|Port\.tcp\(22\)/, `${f}: no SSH`);
  }
  assert.ok(read("common/boot.sh").includes("--auth"), "the host starts Nebula with --auth");
  // the admin CIDR has no default in any AWS project
  const cfn = YAML.parse(read("cloudformation/nebula.yaml"), { logLevel: "silent" });
  assert.equal(cfn.Parameters.AllowedCidr.Default, undefined);
  assert.match(read("terraform/modules/nebula/variables.tf"), /variable "allowed_cidr" \{(?:(?!\n\}).)*?\n\}/s);
  assert.doesNotMatch(read("terraform/modules/nebula/variables.tf").match(/variable "allowed_cidr" \{[\s\S]*?\n\}/)[0], /^\s*default\s*=/m);
  assert.match(read("cdk/lib/nebula-stack.ts"), /allowedCidr: string;/);
  // no wildcard IAM action anywhere
  for (const r of Object.values(cfn.Resources)) {
    const docs = [r.Properties?.PolicyDocument, ...(r.Properties?.Policies ?? []).map((p) => p.PolicyDocument)].filter(Boolean);
    for (const d of docs) for (const s of d.Statement ?? (d["Fn::If"] ? [] : [])) for (const a of [].concat(s.Action ?? [])) assert.doesNotMatch(String(a), /\*/, "wildcard action");
  }
  for (const f of ["terraform/modules/nebula/main.tf", "cdk/lib/nebula-stack.ts"]) assert.doesNotMatch(read(f), /actions\s*=\s*\[[^\]]*"\*"|actions: \[[^\]]*"\*"|[a-z0-9]+:\*"/, `${f}: wildcard IAM action`);
});

test("nothing secret-looking is committed in iac, and no cloud host name literal", () => {
  const patterns = [
    [/AKIA[0-9A-Z]{16}/, "access key id"],
    [/-----BEGIN [A-Z ]*PRIVATE KEY-----/, "private key"],
    [/(secret|password|passwd|token|api[_-]?key)["']?\s*[:=]\s*["'][^"'$<{]{8,}["']/i, "a secret-looking assignment"],
    [/\b[A-Za-z0-9+/]{40,}={0,2}\b/, "a long base64 string"],
    [new RegExp("amazon" + "aws\\.com"), "a cloud provider host name"],
    [/\/home\/[a-z]/, "a home path"],
  ];
  for (const p of textFiles) {
    if (/\.(sha256|tgz)$/.test(p)) continue;
    const t = readFileSync(p, "utf8");
    for (const [re, what] of patterns) {
      const m = re.exec(t);
      if (m && what === "a long base64 string" && /^[a-f0-9]+$/.test(m[0])) continue; // a hex digest
      if (m && what === "a long base64 string" && /\.(ts|json)$/.test(p) && /^[A-Za-z]+$/.test(m[0])) continue; // an identifier run
      assert.equal(m, null, `${relative(root, p)}: ${what}: ${m && m[0].slice(0, 20)}`);
    }
  }
});

test("account ids and addresses in examples are the documentation ones", () => {
  for (const p of textFiles) {
    const t = readFileSync(p, "utf8");
    for (const m of t.matchAll(/(?<![0-9A-Za-z])[0-9]{12}(?![0-9A-Za-z])/g)) assert.ok(["123456789012", "000000000000"].includes(m[0]), relative(root, p));
  }
});

test("the boot script is the same in all three AWS projects", () => {
  assert.deepEqual(bootProblems(), []);
});

test("the cdk app has its own dependencies and the root package gets none of them", () => {
  const rootPkg = JSON.parse(readFileSync(join(root, "package.json"), "utf8"));
  const all = { ...rootPkg.dependencies, ...rootPkg.devDependencies };
  for (const dep of ["aws-cdk", "aws-cdk-lib", "constructs", "ts-jest"]) assert.equal(all[dep], undefined, `${dep} must not be in the root package.json`);
  const cdk = JSON.parse(read("cdk/package.json"));
  assert.ok(cdk.dependencies["aws-cdk-lib"] && cdk.devDependencies["aws-cdk"]);
  assert.ok(existsSync(join(iac, "cdk/package-lock.json")), "a lockfile for npm ci");
});

test("the Makefile has the install and update target of every tool, pack and check", () => {
  const mk = read("Makefile");
  for (const t of ["install-k8s", "update-k8s", "install-cfn", "update-cfn", "install-tf", "update-tf", "install-cdk", "update-cdk", "pack", "check", "sync"]) assert.match(mk, new RegExp(`^${t}:`, "m"), t);
});

test("pack builds a versioned, reproducible bundle with a checksum file and the right contents", () => {
  const dir = mkdtempSync(join(tmpdir(), "nebula-pack-"));
  try {
    const run = (sub) => execFileSync("bash", [join(iac, "scripts/pack.sh")], { env: { ...process.env, VERSION, DIST: join(dir, sub), PACK_NO_HELM: "1" }, encoding: "utf8" });
    const out = run("a");
    run("b");
    const name = `nebula-iac-${VERSION}`;
    const tgz = join(dir, "a", `${name}.tgz`);
    assert.ok(existsSync(tgz));
    assert.deepEqual(readFileSync(tgz), readFileSync(join(dir, "b", `${name}.tgz`)), "reproducible");
    const sums = readFileSync(join(dir, "a", "SHA256SUMS"), "utf8");
    assert.match(sums, new RegExp(`^[0-9a-f]{64}  ${name}\\.tgz$`, "m"));
    execFileSync("sha256sum", ["-c", "SHA256SUMS"], { cwd: join(dir, "a") });
    const list = execFileSync("tar", ["-tzf", tgz], { encoding: "utf8" }).split("\n").filter(Boolean);
    for (const f of [
      "VERSION", "README.md", "Makefile", "IAC.md", "common/boot.sh", "scripts/pack.sh", "scripts/snapshot-volume.sh",
      "k8s/helm/nebula/Chart.yaml", "k8s/helm/nebula/values.yaml", "k8s/helm/nebula/templates/statefulset.yaml", "k8s/rendered/nebula.yaml",
      "cloudformation/nebula.yaml", "cloudformation/launch.sh", "cloudformation/params.example",
      "terraform/modules/nebula/main.tf", "terraform/modules/nebula/boot.sh", "terraform/examples/basic/main.tf",
      "cdk/package.json", "cdk/package-lock.json", "cdk/bin/nebula.ts", "cdk/lib/nebula-stack.ts", "cdk/assets/boot.sh",
    ]) assert.ok(list.includes(`${name}/${f}`), `bundle lacks ${f}`);
    for (const bad of list) assert.doesNotMatch(bad, /node_modules|cdk\.out|\.terraform|\.tfstate|\.tfvars$|params\.txt|cdk\.context\.json/, bad);
    assert.equal(readFileSync(join(iac, "..", "VERSION"), "utf8").trim(), VERSION);
    assert.ok(out.includes(`wrote ${join(dir, "a", `${name}.tgz`)}`));
  } finally { rmSync(dir, { recursive: true, force: true }); }
});
