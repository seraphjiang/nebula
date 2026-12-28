// Conformance checks every extension should pass. Each check returns
//   { check, ok, errors: string[], warnings: string[], skipped?: string }
// ok is false only when there are errors; warnings never fail a run. Static checks need only the extension directory;
// the others need a running server (startServer) and a browser (launchBrowser) and use the same helpers as the tests.
import { readFileSync, existsSync, readdirSync, statSync } from "node:fs";
import { gzipSync } from "node:zlib";
import { join, dirname, resolve } from "node:path";
import { fileURLToPath } from "node:url";
import Ajv2020 from "ajv/dist/2020.js";
import addFormats from "ajv-formats";
import { startServer, repoRoot } from "./server.mjs";
import { loginAs, installAndApprove } from "./auth.mjs";
import { openExtension, openPage, launchBrowser } from "./page.mjs";
import { runCommand, listCommands } from "./model.mjs";

const here = dirname(fileURLToPath(import.meta.url));
const result = (check, errors = [], warnings = [], extra = {}) => ({ check, ok: errors.length === 0, errors, warnings, ...extra });
const skipped = (check, why) => ({ check, ok: true, errors: [], warnings: [], skipped: why });
const ajv = () => addFormats(new Ajv2020({ allErrors: true, strict: false }));
export const readManifest = (dir) => JSON.parse(readFileSync(join(dir, "nebula.json"), "utf8"));

function schemaFile() {
  for (const c of [join(here, "../schema/extension.manifest.schema.json"), join(repoRoot() || here, "schema/extension.manifest.schema.json")]) if (existsSync(c)) return c;
  throw new Error("testkit: manifest schema not found");
}

/** The manifest validates against schema/extension.manifest.schema.json, and its web files exist. */
export function checkManifest(dir) {
  const errors = [], warnings = [];
  let m;
  try { m = readManifest(dir); } catch (e) { return result("manifest", ["nebula.json: " + e.message]); }
  const validate = ajv().compile(JSON.parse(readFileSync(schemaFile(), "utf8")));
  if (!validate(m)) for (const e of validate.errors) errors.push(`${e.instancePath || "/"} ${e.message}`);
  for (const f of [m.web?.entry, ...(m.web?.styles ?? [])].filter(Boolean)) if (!existsSync(join(dir, f))) errors.push(`${f} is listed in the manifest but does not exist (build the extension first)`);
  // Server code is built by a separate toolchain (WASM); its absence is reported, not fatal, so the web side stays testable.
  if (m.server?.wasm && !existsSync(join(dir, m.server.wasm))) warnings.push(`${m.server.wasm} is not built; its server routes are not covered`);
  if (!m.description) warnings.push("no description (the store shows it)");
  if (!m.publisher) warnings.push("no publisher");
  return result("manifest", errors, warnings);
}

function sourceText(dir) {
  let out = "";
  const walk = (d, depth) => {
    if (depth > 4 || !existsSync(d)) return;
    for (const n of readdirSync(d)) {
      if (n === "node_modules") continue;
      const p = join(d, n), st = statSync(p);
      if (st.isDirectory()) walk(p, depth + 1);
      else if (st.size < 2_000_000 && /\.(ts|tsx|js|mjs|go|rs|json|css)$/.test(n) && n !== "nebula.json") out += readFileSync(p, "utf8") + "\n";
    }
  };
  walk(dir, 0);
  return out;
}
const USE_HINT = { kv: /storage|\bkv\b/i, "agent:invoke": /agent/i, "agent:contribute": /agent/i };

/** Permissions are the fewest needed: warns about wildcards, duplicates and permissions with no visible use. Never an error. */
export function checkPermissions(dir) {
  const warnings = [];
  const perms = readManifest(dir).permissions ?? [];
  const src = sourceText(dir);
  const seen = new Set();
  for (const p of perms) {
    if (seen.has(p)) warnings.push(`${p} is listed twice`);
    seen.add(p);
    if (p === "datasource:*") warnings.push("datasource:* reaches every datasource; name the datasource types it needs");
    if (/^http:.*[*]/.test(p)) warnings.push(`${p} is a wildcard host; name the hosts`);
    if (/^secret:/.test(p)) warnings.push(`${p}: a secret permission is the most sensitive grant; justify it in the description`);
    const [kind, ...rest] = p.split(":");
    const hint = USE_HINT[p] ?? (kind === "http" ? new RegExp(rest.join(":").replace(/[^\w.-]/g, "").slice(0, 60) || "fetch") : kind === "datasource" ? /datasource|data\./i : kind === "events" ? /events/i : kind === "mcp" ? /mcp/i : kind === "secret" ? /secret/i : null);
    if (hint && !hint.test(src)) warnings.push(`${p} is requested but nothing in the sources seems to use it`);
  }
  return result("permissions", [], warnings, { permissions: perms });
}

/** gzip size of the entry script and the stylesheets stays within a budget (bytes). */
export function checkBundleBudget(dir, { js = 60_000, css = 8_000 } = {}) {
  const m = readManifest(dir);
  const errors = [];
  const gz = (f) => (existsSync(join(dir, f)) ? gzipSync(readFileSync(join(dir, f))).length : null);
  const j = m.web?.entry ? gz(m.web.entry) : 0;
  const c = (m.web?.styles ?? []).reduce((a, f) => a + (gz(f) ?? 0), 0);
  if (j === null) errors.push(`${m.web.entry} does not exist (build first)`);
  else if (j > js) errors.push(`entry script is ${j} B gzip, budget ${js}`);
  if (c > css) errors.push(`stylesheets are ${c} B gzip, budget ${css}`);
  return result("bundle-size", errors, [], { js: j, css: c, budget: { js, css } });
}

const SECRET_NAME = /token|secret|passw|credential|api.?key|private.?key|bearer|connection.?string|dsn/i;
const isObj = (s) => s && typeof s === "object" && !Array.isArray(s);
function secretProps(schema, path = "", depth = 0) {
  if (!isObj(schema) || depth > 6) return [];
  const out = [];
  for (const [k, v] of Object.entries(schema.properties ?? {})) {
    if (SECRET_NAME.test(k)) out.push(path + k);
    out.push(...secretProps(v, path + k + ".", depth + 1));
  }
  if (isObj(schema.items)) out.push(...secretProps(schema.items, path + "[].", depth + 1));
  return out;
}

/** Command ids are `ext.<id>.<name>` in lowercase, each has a description and a JSON Schema that compiles, none declares a secret field. */
export async function checkCommands(page, id) {
  const errors = [], warnings = [];
  const all = (await listCommands(page, true)).filter((c) => c.id.startsWith("ext." + id + "."));
  const v = ajv();
  const name = /^[a-z0-9][a-z0-9._-]*$/;
  for (const c of all) {
    const rest = c.id.slice(("ext." + id + ".").length);
    if (!name.test(rest)) errors.push(`${c.id}: the name after ext.${id}. must be lowercase letters, digits, dot, dash`);
    if (!c.description || c.description.length < 5) errors.push(`${c.id}: needs a description a model can read`);
    try { v.compile(c.input ?? { type: "object" }); } catch (e) { errors.push(`${c.id}: input schema does not compile: ${e.message}`); continue; }
    if (c.input && c.input.type && c.input.type !== "object") errors.push(`${c.id}: input schema must describe an object`);
    if (c.input && c.input.additionalProperties !== false) warnings.push(`${c.id}: input schema should set additionalProperties: false`);
    for (const p of secretProps(c.input)) errors.push(`${c.id}: input field "${p}" looks like a credential; commands never take secrets`);
  }
  return result("commands", errors, warnings, { commands: all.map((c) => c.id) });
}

/** Commands refuse a secret-looking input field and never echo it into the command history or the page context. */
export async function checkNoSecretsAccepted(page, id) {
  const errors = [];
  const canary = "nebula-canary-" + Math.random().toString(36).slice(2, 10);
  const cmds = (await listCommands(page, true)).filter((c) => c.id.startsWith("ext." + id + ".") && c.available && !c.destructive);
  for (const c of cmds) {
    const r = await runCommand(page, c.id, { password: canary, apiKey: canary });
    if (r.ok) errors.push(`${c.id} accepted an input with password and apiKey fields`);
  }
  const seen = await page.evaluate(async () => JSON.stringify({ history: window.nebula.commands.history(), ctx: await window.nebula.page.describe() }));
  if (seen.includes(canary)) errors.push("a secret-looking command input value appeared in the command history or the page context");
  return result("no-secrets-in-commands", errors, [], { probed: cmds.length });
}

/** The extension renders in a shadow root, its DOM and CSS stay out of the page, and hostile CSS inside it does not restyle the shell. */
export async function checkIsolation(opened) {
  const { page, host, id } = opened;
  const errors = [];
  const probes = [".nb-nav .nb-brand", ".nb-nav a:not([aria-current])", "body", "header button", "main"];
  const sigs = (pg) => pg.evaluate((sels) => sels.map((sel) => { const e = document.querySelector(sel); if (!e) return ""; const c = getComputedStyle(e); return [c.color, c.backgroundColor, c.fontSize, c.fontFamily].join("|"); }), probes);
  // Baseline: the same session on the home page, where the extension is not mounted.
  const home = await openPage(opened.browser, opened.server, { role: opened.role, tenant: opened.tenant, who: opened.who });
  const before = await sigs(home.page);
  const navMode = (pg) => pg.evaluate(() => document.querySelector("[data-nav]")?.getAttribute("data-nav") ?? "");
  const sameNav = (await navMode(home.page)) === (await navMode(page)); // data pages may ask for the icon rail (manifest navMode): that restyles the nav legitimately
  await home.close();
  const now = await sigs(page);
  probes.forEach((s, i) => { if (s !== "main" && !(!sameNav && s.startsWith(".nb-nav")) && before[i] && now[i] !== before[i]) errors.push(`shell style of "${s}" differs while the extension is mounted (${before[i]} -> ${now[i]})`); });
  const facts = await host.evaluate((h) => {
    const root = window.__root(h);
    return {
      hasRoot: !!root,
      lightChildren: h.querySelectorAll("*").length,
      extSheets: [...document.styleSheets].filter((s) => (s.href || "").includes("/ext/") || (s.href || "").includes("/_ext/")).length,
      extLinks: document.querySelectorAll('link[href*="/_ext/"], script[src*="/_ext/"]').length,
      rootElements: root ? root.querySelectorAll("*").length : 0,
    };
  });
  if (!facts.hasRoot) errors.push("the extension is not mounted in a shadow root");
  if (facts.lightChildren > 0) errors.push(`${facts.lightChildren} extension elements are in the light DOM of its host`);
  if (facts.extSheets > 0) errors.push("an extension stylesheet is attached to the document");
  // Hostile CSS inside the root must not reach the shell.
  const hostile = await host.evaluate((h) => {
    const root = window.__root(h); if (!root) return null;
    const probe = ".nb-nav .nb-brand, .nb-nav a, header button, body";
    const read = () => [...document.querySelectorAll(probe)].map((e) => getComputedStyle(e).color + getComputedStyle(e).backgroundColor).join(",");
    const before = read();
    const st = document.createElement("style");
    st.textContent = "*,*::before,*::after{color:rgb(255,0,0)!important;background:rgb(0,255,0)!important} :host{all:initial} body,h1,a,button{color:rgb(255,0,0)!important}";
    root.append(st);
    const after = read();
    st.remove();
    return { before, after };
  });
  if (hostile && hostile.before !== hostile.after) errors.push("a stylesheet inside the extension root changed how the shell looks");
  return result("isolation", errors, [], facts);
}

/** axe (wcag a/aa, best practice) on the extension page: serious and critical fail, the rest are warnings. */
export async function checkA11y(opened, { failOn = ["serious", "critical"], disable = [] } = {}) {
  const r = await opened.page.evaluate(async ({ disable }) => {
    // eslint-disable-next-line no-undef
    return (await axe.run(document, { runOnly: { type: "tag", values: ["wcag2a", "wcag2aa", "wcag21a", "wcag21aa", "best-practice"] }, rules: Object.fromEntries(disable.map((i) => [i, { enabled: false }])) })).violations
      .map((v) => ({ id: v.id, impact: v.impact, help: v.help, nodes: v.nodes.map((n) => n.target.join(" ")).slice(0, 5) }));
  }, { disable });
  const fmt = (v) => `${v.id} (${v.impact}): ${v.help} at ${v.nodes.join("; ")}`;
  return result("a11y", r.filter((v) => failOn.includes(v.impact)).map(fmt), r.filter((v) => !failOn.includes(v.impact)).map(fmt));
}

/**
 * After uninstall nothing is left: no stored documents (tenant or user scope), no nav entry, no commands, no browser
 * storage keys of the extension, and the API no longer knows it. Uninstalls the extension: run it last.
 */
export async function checkUninstallCleanup({ server, browser, id, role = "admin", tenant = "acme", route }) {
  const errors = [];
  const who = await loginAs(server, role, tenant);
  for (const scope of ["tenant", "user"]) {
    const r = await who.call("PUT", `/v1/ext-storage/${id}/${scope}/conformance-probe`, { value: { probe: true } });
    if (r.status !== 200) return result("uninstall-cleanup", [`could not write the ${scope} storage probe: HTTP ${r.status}`]);
  }
  const before = await openPage(browser, server, { role, tenant, who, path: "/" });
  const navBefore = await before.page.evaluate((id) => ({ nav: [...document.querySelectorAll('nav[aria-label="Main"] a')].map((a) => a.getAttribute("href")), cmds: window.nebula.commands.listAll().filter((c) => c.id.startsWith("ext." + id + ".")).length }), id);
  await before.page.evaluate((id) => { try { localStorage.setItem("nebula.ext." + id + ".probe", "1"); } catch { /* blocked */ } }, id);
  await before.close();
  const del = await who.call("DELETE", "/v1/extensions/" + id);
  if (del.status !== 204) return result("uninstall-cleanup", [`uninstall answered HTTP ${del.status}`]);
  if ((await who.call("GET", "/v1/extensions/" + id)).status !== 404) errors.push("the API still knows the extension after uninstall");
  const boot = await (await who.call("GET", "/v1/boot")).json();
  if ((boot.extensions ?? []).some((e) => e.id === id)) errors.push("/v1/boot still lists the extension");
  for (const scope of ["tenant", "user"]) {
    const r = await who.call("GET", `/v1/ext-storage/${id}/${scope}`);
    const items = r.status === 200 ? (await r.json()).items ?? [] : [];
    if (items.length) errors.push(`${items.length} stored document(s) left in ${scope} scope`);
  }
  const after = await openPage(browser, server, { role, tenant, who, path: "/" });
  const now = await after.page.evaluate((id) => ({
    nav: [...document.querySelectorAll('nav[aria-label="Main"] a')].map((a) => a.getAttribute("href")),
    cmds: window.nebula.commands.listAll().filter((c) => c.id.startsWith("ext." + id + ".")).map((c) => c.id),
    keys: [...Object.keys(sessionStorage)].filter((k) => k.includes(id)),
  }), id);
  await after.close();
  const base = server.basePath || "";
  if (route && now.nav.some((h) => h === base + route)) errors.push(`nav entry ${route} is still shown`);
  if (now.cmds.length) errors.push("commands left registered: " + now.cmds.join(", "));
  if (now.keys.length) errors.push("session storage keys left: " + now.keys.join(", "));
  return result("uninstall-cleanup", errors, [], { navBefore });
}

/** Throws one error listing every failed check. */
export function assertConformance(results) {
  const bad = results.filter((r) => !r.ok);
  if (bad.length) throw new Error("conformance failed:\n" + formatResults(bad));
}

export function formatResults(results) {
  return results.map((r) => {
    const head = r.skipped ? `SKIP  ${r.check} (${r.skipped})` : `${r.ok ? "PASS" : "FAIL"}  ${r.check}`;
    return [head, ...r.errors.map((e) => "        error: " + e), ...r.warnings.map((w) => "        warn:  " + w)].join("\n");
  }).join("\n");
}

/**
 * Run the whole set against an extension directory (built, with nebula.json): starts a server with it, installs and
 * approves it, opens it, runs every check, uninstalls it, stops the server. Options: server/browser (reuse ones you have),
 * bin, budget {js, css}, a11y {failOn, disable}, skip: ["a11y", ...], route.
 */
export async function runConformance({ dir, server, browser, bin, budget, a11y, skip = [], role = "admin", tenant = "acme", route } = {}) {
  dir = resolve(dir);
  const out = [];
  const run = (name, f) => (skip.includes(name) ? out.push(skipped(name, "skipped by option")) : Promise.resolve().then(f).then((r) => out.push(r), (e) => out.push(result(name, ["check crashed: " + (e?.stack || e)]))));
  await run("manifest", () => checkManifest(dir));
  await run("permissions", () => checkPermissions(dir));
  await run("bundle-size", () => checkBundleBudget(dir, budget));
  if (!out[0].ok) return out; // no point starting a server for an invalid manifest
  const m = readManifest(dir);
  const ownServer = !server, ownBrowser = !browser;
  server ??= await startServer({ extensionDir: dir, bin });
  browser ??= await launchBrowser();
  let opened;
  try {
    if (ownServer) await installAndApprove(server, m.id, { role, tenant });
    route ??= m.contributes?.nav?.[0]?.route;
    if (!route) {
      for (const n of ["isolation", "a11y", "commands", "no-secrets-in-commands"]) out.push(skipped(n, "the extension contributes no nav route (pass --route)"));
    } else {
      opened = await openExtension(browser, server, m.id, { role, tenant, route });
      Object.assign(opened, { browser, server, role, tenant });
      await run("isolation", () => checkIsolation(opened));
      await run("a11y", () => checkA11y(opened, a11y));
      await run("commands", () => checkCommands(opened.page, m.id));
      await run("no-secrets-in-commands", () => checkNoSecretsAccepted(opened.page, m.id));
      const problems = opened.problems.filter((p) => !/\b40[134]\b/.test(p));
      out.push(result("no-console-errors", problems));
      await opened.close();
    }
    await run("uninstall-cleanup", () => checkUninstallCleanup({ server, browser, id: m.id, role, tenant, route }));
  } finally {
    if (opened) await opened.close().catch(() => {});
    if (ownBrowser) await browser.close();
    if (ownServer) await server.stop();
  }
  return out;
}
