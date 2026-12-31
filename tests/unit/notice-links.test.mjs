// X25.p27-1: every link a notice can carry is a page the shell has. The links are read from the Go sources (the "link" variable of every Notice,
// Signal and SendCore call) and checked against the routes the shell and the extensions register, so a dead link cannot ship again.
import { test } from "node:test";
import assert from "node:assert/strict";
import { readFileSync, readdirSync, statSync } from "node:fs";
import { join } from "node:path";

const root = new URL("../../", import.meta.url).pathname;
const walk = (d, ok, out = []) => { for (const f of readdirSync(d)) { const p = join(d, f); if (f === "node_modules" || f === "dist" || f === "testdata") continue; if (statSync(p).isDirectory()) walk(p, ok, out); else if (ok(f)) out.push(p); } return out; };

const registered = new Set();
for (const f of walk(join(root, "shell/views"), (n) => /\.tsx?$/.test(n))) for (const m of readFileSync(f, "utf8").matchAll(/\broute\("(\/[^"]*)"/g)) registered.add(m[1]);
for (const f of walk(join(root, "extensions"), (n) => /\.tsx?$/.test(n))) for (const m of readFileSync(f, "utf8").matchAll(/registerRoute\(\{ path: "(\/[^"]*)"/g)) registered.add(m[1]);
const matches = (pattern, path) => { const a = pattern.split("/").filter(Boolean), b = path.split("/").filter(Boolean); return a.length === b.length && a.every((s, i) => s.startsWith(":") || s === b[i]); };
const resolves = (link) => { const path = link.split(/[?#]/)[0]; return [...registered].some((r) => matches(r, path)); };

// every "link" value: the literals of the expression kept, each variable (an id) replaced by "x"
const expr = String.raw`((?:"[^"]*"|[\w.]+)(?:\s*\+\s*(?:"[^"]*"|[\w.]+))*)`;
const build = (e) => e.split(/\s*\+\s*/).map((t) => (t.startsWith('"') ? t.slice(1, -1) : "x")).join("");
const links = [];
const goFiles = [...walk(join(root, "core"), (n) => n.endsWith(".go") && !n.endsWith("_test.go")), ...walk(join(root, "cmd"), (n) => n.endsWith(".go") && !n.endsWith("_test.go"))];
for (const f of goFiles) {
  const src = readFileSync(f, "utf8");
  for (const m of src.matchAll(new RegExp(String.raw`"link":\s*` + expr, "g"))) { const l = build(m[1]); if (l.startsWith("/")) links.push({ f: f.slice(root.length), link: l }); }
  for (const m of src.matchAll(new RegExp(String.raw`\blink\s*:?=\s*` + expr, "g"))) { const l = build(m[1]); if (l.startsWith("/")) links.push({ f: f.slice(root.length), link: l }); }
}

test("the route table is read (a guard against the scan finding nothing)", () => {
  for (const r of ["/", "/alerting", "/admin/extensions", "/access/:tab", "/center"]) assert.ok(registered.has(r), r + " is registered");
  assert.ok(links.length >= 12, "found " + links.length + " notice links in the Go sources");
});

test("every link a notice can carry resolves to a registered shell route", () => {
  const dead = links.filter((l) => !resolves(l.link));
  assert.deepEqual(dead, [], "dead notice links: " + JSON.stringify(dead));
});

test("the checker does catch a dead link (the old /store, /notifications and /settings/notifications)", () => {
  for (const l of ["/store", "/notifications", "/settings/notifications"]) assert.equal(resolves(l), false, l);
  for (const l of ["/admin/extensions", "/access/notifications", "/alerting?rule=r1", "/reports/r1/runs/u1"]) assert.equal(resolves(l), true, l);
});

test("X25.p29-2: a link into the extension administration names a tab that exists, and the blocked version goes to Revocations", () => {
  const tabs = new Set(readFileSync(join(root, "shell/views/install.ts"), "utf8").match(/\^\(([a-z|]+)\)\$/)?.[1].split("|"));
  const admin = readFileSync(join(root, "shell/views/admin.tsx"), "utf8");
  for (const t of tabs) assert.match(admin, new RegExp(`id: "${t}"`), "the tab " + t + " exists in the page");
  for (const l of links.filter((x) => x.link.startsWith("/admin/extensions?"))) assert.ok(tabs.has(new URLSearchParams(l.link.split("?")[1]).get("tab")), "tab of " + l.link);
  assert.ok(links.some((l) => l.f.endsWith("revoke_tenant.go") && l.link === "/admin/extensions?tab=revocations"), "store.version_blocked deep links to Revocations");
});
