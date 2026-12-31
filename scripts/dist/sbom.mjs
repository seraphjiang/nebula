// SPDX 2.3 JSON for one distribution (DIST-1): the Go modules compiled into its binaries (read with `go version -m`, so exactly what was built)
// and, for a distribution that carries extensions, every extension package of its tree with its sha256.
//   node scripts/dist/sbom.mjs --name nebula-core --version V --out file.spdx.json [--bin file]... [--tree DIR]
import { execFileSync } from "node:child_process";
import { createHash } from "node:crypto";
import { readFileSync, writeFileSync } from "node:fs";
import { join } from "node:path";

const args = process.argv.slice(2);
const opt = { bin: [] };
for (let i = 0; i < args.length; i += 2) {
  const k = args[i].replace(/^--/, "");
  if (k === "bin") opt.bin.push(args[i + 1]);
  else opt[k] = args[i + 1];
}
if (!opt.name || !opt.version || !opt.out) {
  console.error("usage: sbom.mjs --name N --version V --out FILE [--bin FILE]... [--tree DIR]");
  process.exit(2);
}
const sid = (s) => "SPDXRef-" + s.replace(/[^A-Za-z0-9.-]/g, "-");
const pkgs = [];
const rels = [];
const root = { SPDXID: "SPDXRef-DOCUMENT" };
const seen = new Set();
const add = (p) => { if (!seen.has(p.SPDXID)) { seen.add(p.SPDXID); pkgs.push(p); } };
const dist = { SPDXID: sid("dist-" + opt.name), name: opt.name, versionInfo: opt.version, downloadLocation: "NOASSERTION", filesAnalyzed: false, licenseConcluded: "NOASSERTION", licenseDeclared: "NOASSERTION", copyrightText: "NOASSERTION" };
add(dist);
rels.push({ spdxElementId: root.SPDXID, relationshipType: "DESCRIBES", relatedSpdxElement: dist.SPDXID });
const sha = (b) => createHash("sha256").update(b).digest("hex");
for (const f of opt.bin) {
  const bin = readFileSync(f);
  const base = f.split("/").pop();
  const bp = { SPDXID: sid("bin-" + base), name: base, downloadLocation: "NOASSERTION", filesAnalyzed: false, checksums: [{ algorithm: "SHA256", checksumValue: sha(bin) }], licenseConcluded: "NOASSERTION", licenseDeclared: "NOASSERTION", copyrightText: "NOASSERTION" };
  add(bp);
  rels.push({ spdxElementId: dist.SPDXID, relationshipType: "CONTAINS", relatedSpdxElement: bp.SPDXID });
  const out = execFileSync("go", ["version", "-m", f], { encoding: "utf8" });
  for (const ln of out.split("\n")) {
    const m = /^\s+(dep|mod)\t(\S+)\t(\S+)/.exec(ln);
    if (!m) continue;
    const p = { SPDXID: sid("go-" + m[2] + "-" + m[3]), name: m[2], versionInfo: m[3], downloadLocation: "NOASSERTION", filesAnalyzed: false, licenseConcluded: "NOASSERTION", licenseDeclared: "NOASSERTION", copyrightText: "NOASSERTION",
      externalRefs: [{ referenceCategory: "PACKAGE-MANAGER", referenceType: "purl", referenceLocator: `pkg:golang/${m[2]}@${m[3]}` }] };
    add(p);
    rels.push({ spdxElementId: bp.SPDXID, relationshipType: "DEPENDS_ON", relatedSpdxElement: p.SPDXID });
  }
}
if (opt.tree) {
  const idx = JSON.parse(readFileSync(join(opt.tree, "index.json"), "utf8"));
  for (const e of idx.extensions) for (const v of e.versions) {
    const p = { SPDXID: sid(`ext-${e.id}-${v.version}`), name: e.id, versionInfo: v.version, downloadLocation: "NOASSERTION", filesAnalyzed: false, checksums: [{ algorithm: "SHA256", checksumValue: v.sha256 }], licenseConcluded: "NOASSERTION", licenseDeclared: "NOASSERTION", copyrightText: "NOASSERTION", supplier: "Organization: Nebula" };
    add(p);
    rels.push({ spdxElementId: dist.SPDXID, relationshipType: "CONTAINS", relatedSpdxElement: p.SPDXID });
  }
}
const doc = {
  spdxVersion: "SPDX-2.3", dataLicense: "CC0-1.0", SPDXID: root.SPDXID, name: `${opt.name}-${opt.version}`,
  documentNamespace: `https://spdx.invalid/${opt.name}/${opt.version}/${sha(JSON.stringify([...seen].sort())).slice(0, 16)}`,
  creationInfo: { created: new Date((Number(process.env.SOURCE_DATE_EPOCH) || Math.floor(Date.now() / 1000)) * 1000).toISOString().replace(/\.\d+Z$/, "Z"), creators: ["Tool: nebula-dist-sbom"] },
  packages: pkgs, relationships: rels,
};
writeFileSync(opt.out, JSON.stringify(doc, null, 1) + "\n");
console.log(`${opt.out}  ${pkgs.length} packages`);
