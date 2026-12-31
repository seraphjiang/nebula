// G9.2: the generated settings form (shell/views/extsettings.tsx). The schema is data from a third party: nothing in it is drawn as HTML, a credential
// shaped value is never shown, the server's `writable` decides what can be changed, a refusal is shown in plain words next to its setting.
import { test } from "node:test";
import assert from "node:assert/strict";
import { ApiError } from "../../shell/views/api";
import { ExtSettings, fromDraft, looksSecret, whoText } from "../../shell/views/extsettings";
import { click, fakeApi, fire, mountShadow, settle, submit, type } from "./harness";

const EXT = { id: "acme.reports", name: "Reports", version: "1.0.0", state: "enabled", policy: "default-on", manifest: { contributes: { settings: { type: "object" } } } };
const schema = (over: Record<string, unknown> = {}) => [
  { key: "refreshSeconds", type: "integer", scope: "user", writable: true, title: "Refresh every (s)", description: "How often panels reload.", minimum: 5, maximum: 3600, default: 30 },
  { key: "mode", type: "string", scope: "tenant", writable: true, enum: ["fast", "exact"], default: "fast" },
  { key: "title", type: "string", scope: "tenant", writable: true, title: "Report title", description: "<img src=x onerror=alert(1)>Shown on top" },
  { key: "dark", type: "boolean", scope: "user", writable: true, default: false },
  { key: "tags", type: "array", scope: "tenant", writable: true, itemType: "string" },
  { key: "region", type: "string", scope: "datasource", writable: false },
  ...(over.extra as unknown[] ?? []),
];
const state = (o: Record<string, unknown> = {}) => ({ extId: "acme.reports", schema: schema(o), values: { refreshSeconds: 30, mode: "fast", dark: false, ...(o.values as object ?? {}) }, set: (o.set as string[]) ?? [], stale: (o.stale as string[]) ?? [] });
const routes = (get: unknown, put?: unknown) => ({
  "GET /v1/extensions": { items: [EXT], nextCursor: null }, "GET /v1/datasources": { items: [{ id: "d1", name: "Prod", type: "prometheus" }] },
  "GET /v1/ext-settings/acme.reports": get, ...(put ? { "PUT /v1/ext-settings/acme.reports": put } : {}),
});

test("fields by type, the default and who can change each, text only", async () => {
  const m = await mountShadow(<ExtSettings api={fakeApi(routes(state()))} isAdmin />);
  assert.equal((m.q("#xs-refreshSeconds") as HTMLInputElement).type, "number");
  assert.equal(m.q("#xs-mode").tagName, "SELECT");
  assert.equal((m.q("#xs-dark") as HTMLInputElement).getAttribute("role"), "switch");
  assert.equal(m.q("#xs-tags").tagName, "TEXTAREA");
  assert.match(m.q('[data-testid="xs-prop-refreshSeconds"]').textContent!, /Default: 30\./);
  assert.match(m.q('[data-testid="xs-prop-refreshSeconds"]').textContent!, /Each person has their own value/);
  assert.match(m.q('[data-testid="xs-prop-mode"]').textContent!, /Administrators change it/);
  // the description is plain text: no element was made out of it
  assert.equal(m.qa('[data-testid="xs-prop-title"] img').length, 0);
  assert.match(m.q('[data-testid="xs-prop-title"]').textContent!, /<img src=x onerror=alert\(1\)>Shown on top/);
  m.unmount();
});

test("the server's writable flag gates the control: a read only setting is disabled and cannot be saved", async () => {
  const s = state(); (s.schema[1] as { writable: boolean }).writable = false;
  const api = fakeApi(routes(s, s));
  const m = await mountShadow(<ExtSettings api={api} isAdmin />);
  assert.equal((m.q("#xs-mode") as HTMLSelectElement).disabled, true);
  assert.match(m.q('[data-testid="xs-prop-mode"]').textContent!, /read only/);
  assert.match(m.q('[data-testid="xs-prop-mode"]').textContent!, /cannot change it|but not change it/);
  assert.equal(m.qa('[data-testid="xs-reset-mode"]').length, 0, "no reset for what you may not change");
  // forcing a value into the disabled control still sends nothing: only writable settings are collected
  (m.q("#xs-mode") as HTMLSelectElement).value = "exact"; await fire(m.q("#xs-mode"), "change"); await settle();
  assert.equal((m.q('[data-testid="xs-save"]') as HTMLButtonElement).disabled, true);
  assert.equal(api.calls.filter((c) => c.method === "PUT").length, 0);
  m.unmount();
});

test("saving checks first (dry run) and then stores only what changed", async () => {
  const api = fakeApi(routes(state(), (o: { body?: unknown; query?: Record<string, unknown> }) => ({ ...state(), values: { refreshSeconds: 60, mode: "fast", dark: false }, set: ["refreshSeconds"] })));
  const m = await mountShadow(<ExtSettings api={api} isAdmin />);
  assert.equal((m.q('[data-testid="xs-save"]') as HTMLButtonElement).disabled, true, "nothing to save yet");
  await type(m.q("#xs-refreshSeconds"), "60");
  await submit(m.q('[data-testid="xs-form"]'));
  const puts = api.calls.filter((c) => c.method === "PUT");
  assert.equal(puts.length, 2);
  assert.equal(puts[0]!.query?.dryRun, "true");
  assert.equal(puts[1]!.query?.dryRun, undefined);
  assert.deepEqual(puts[1]!.body, { values: { refreshSeconds: 60 } });
  assert.ok(m.q('[data-testid="xs-saved"]'));
  m.unmount();
});

test("a refusal is shown in plain words next to its setting; nothing is stored", async () => {
  const api = fakeApi(routes(state(), () => { throw new ApiError(422, "validation_failed", "the settings are invalid", "Fix the listed problems; nothing was changed.", 0, 0, [{ path: "values.refreshSeconds", issue: "must be at least 5" }]); }));
  const m = await mountShadow(<ExtSettings api={api} isAdmin />);
  await type(m.q("#xs-refreshSeconds"), "1");
  await submit(m.q('[data-testid="xs-form"]'));
  assert.match(m.q('[data-testid="xs-error-refreshSeconds"]').textContent!, /must be at least 5/);
  assert.match(m.q('[data-testid="xs-top-error"]').textContent!, /settings are invalid/);
  assert.equal(api.calls.filter((c) => c.method === "PUT").length, 1, "the dry run was refused, so the real save was never sent");
  m.unmount();
});

test("a number that is not a number is caught before sending, in plain words", async () => {
  const api = fakeApi(routes(state(), state()));
  const m = await mountShadow(<ExtSettings api={api} isAdmin />);
  await type(m.q("#xs-tags"), "a\nb"); await type(m.q("#xs-refreshSeconds"), "abc");
  await submit(m.q('[data-testid="xs-form"]'));
  assert.match(m.q('[data-testid="xs-error-refreshSeconds"]').textContent!, /whole number/);
  assert.equal(api.calls.filter((c) => c.method === "PUT").length, 0);
  assert.deepEqual(fromDraft({ key: "n", type: "array", scope: "user", writable: true, itemType: "integer" }, "1\n2\n"), { ok: true, v: [1, 2] });
  assert.equal(fromDraft({ key: "n", type: "array", scope: "user", writable: true, itemType: "integer" }, "1\nx").ok, false);
  m.unmount();
});

test("a stored value can be reset to the default (null); a stale one is flagged and says what to do", async () => {
  const api = fakeApi(routes(state({ set: ["refreshSeconds"], stale: ["mode"], values: { refreshSeconds: 90 } }), () => state()));
  const m = await mountShadow(<ExtSettings api={api} isAdmin />);
  assert.ok(m.q('[data-testid="xs-stale-mode"]'));
  assert.match(m.q('[data-testid="xs-prop-mode"]').textContent!, /default is in use/);
  assert.ok(m.q('[data-testid="xs-reset-refreshSeconds"]'));
  assert.equal(m.qa('[data-testid="xs-reset-dark"]').length, 0, "nothing stored, nothing to reset");
  await click(m.q('[data-testid="xs-reset-refreshSeconds"]'));
  const put = api.calls.filter((c) => c.method === "PUT").pop()!;
  assert.deepEqual(put.body, { values: { refreshSeconds: null } });
  m.unmount();
});

test("a data source setting needs a data source; choosing one reads its values and sends the data source with the save", async () => {
  const withDs = (ds: string) => ({ ...state(), datasource: ds, schema: schema().map((x) => (x.key === "region" ? { ...x, writable: true } : x)), values: { refreshSeconds: 30, mode: "fast", dark: false, region: "eu-1" }, set: ["region"] });
  const api = fakeApi({ ...routes(state()), "GET /v1/ext-settings/acme.reports": (o: { query?: Record<string, string> }) => (o.query?.datasource ? withDs(o.query.datasource) : state()), "PUT /v1/ext-settings/acme.reports": () => withDs("d1") });
  const m = await mountShadow(<ExtSettings api={api} isAdmin />);
  assert.match(m.q('[data-testid="xs-prop-region"]').textContent!, /Choose a data source first/);
  assert.equal((m.q("#xs-region") as HTMLInputElement).disabled, true);
  (m.q('[data-testid="xs-datasource"]') as HTMLSelectElement).value = "d1"; await fire(m.q('[data-testid="xs-datasource"]'), "change"); await settle();
  assert.equal((m.q("#xs-region") as HTMLInputElement).value, "eu-1");
  await type(m.q("#xs-region"), "us-2"); await submit(m.q('[data-testid="xs-form"]'));
  const put = api.calls.filter((c) => c.method === "PUT").pop()!;
  assert.deepEqual(put.body, { values: { region: "us-2" }, datasource: "d1" });
  m.unmount();
});

test("a value that looks like a credential is never drawn", async () => {
  const s = state({ values: { title: "postgres://user:hunter2@db/prod" }, set: ["title"] });
  const m = await mountShadow(<ExtSettings api={fakeApi(routes(s))} isAdmin />);
  assert.ok(!m.text().includes("hunter2"), "the secret is not in the page");
  assert.equal((m.q("#xs-title") as HTMLInputElement).value, "");
  assert.match(m.q('[data-testid="xs-prop-title"]').textContent!, /looks like a credential/);
  for (const v of ["AKIAIOSFODNN7EXAMPLE", "eyJhbGciOiJIUzI1NiJ9.x.y", "password=hunter2", "-----BEGIN PRIVATE KEY-----", "Bearer abcdefghijklmnop"]) assert.ok(looksSecret(v), v);
  for (const v of ["checkout-api", "30", "fast", "https://example.test/path", "a:b"]) assert.ok(!looksSecret(v), v);
  m.unmount();
});

test("the form speaks plain words about who can change", () => {
  assert.match(whoText("tenant", true), /Administrators change it/);
  assert.match(whoText("user", true), /You change yours/);
  assert.match(whoText("datasource", false, true), /Choose a data source first/);
  assert.match(whoText("tenant", false), /not change it/);
});

test("with no extension that declares settings the tab says so", async () => {
  const api = fakeApi({ "GET /v1/extensions": { items: [{ ...EXT, manifest: { contributes: {} } }], nextCursor: null } });
  const m = await mountShadow(<ExtSettings api={api} isAdmin />);
  assert.match(m.q('[data-testid="xs-none"]').textContent!, /declares settings/);
  m.unmount();
});

// R177-07: "Saved." is for the data source that was saved; a whole number the form cannot keep exactly is refused, not sent as another figure.
test("R177-07: the Saved notice goes when the data source changes", async () => {
  const withDs = (ds: string) => ({ ...state(), datasource: ds, schema: schema().map((x) => (x.key === "region" ? { ...x, writable: true } : x)), values: { refreshSeconds: 30, mode: "fast", dark: false, region: "eu-1" }, set: ["region"] });
  const api = fakeApi({ ...routes(state()), "GET /v1/ext-settings/acme.reports": (o: { query?: Record<string, string> }) => (o.query?.datasource ? withDs(o.query.datasource) : state()), "PUT /v1/ext-settings/acme.reports": () => state() });
  const m = await mountShadow(<ExtSettings api={api} isAdmin />);
  await type(m.q("#xs-refreshSeconds"), "60"); await submit(m.q('[data-testid="xs-form"]'));
  assert.ok(m.q('[data-testid="xs-saved"]'), "saved");
  (m.q('[data-testid="xs-datasource"]') as HTMLSelectElement).value = "d1"; await fire(m.q('[data-testid="xs-datasource"]'), "change"); await settle();
  assert.equal(m.qa('[data-testid="xs-saved"]').length, 0, "the notice is for the other source");
  m.unmount();
});
test("R177-07: an integer beyond 2^53 is refused in plain words and never sent", async () => {
  const api = fakeApi(routes(state(), state()));
  const m = await mountShadow(<ExtSettings api={api} isAdmin />);
  await type(m.q("#xs-refreshSeconds"), "9007199254740993"); await submit(m.q('[data-testid="xs-form"]'));
  assert.match(m.q('[data-testid="xs-error-refreshSeconds"]').textContent!, /9007199254740991/);
  assert.equal(api.calls.filter((c) => c.method === "PUT").length, 0);
  await type(m.q("#xs-refreshSeconds"), "9007199254740991"); await submit(m.q('[data-testid="xs-form"]'));
  assert.ok(api.calls.some((c) => c.method === "PUT"), "the largest exact one goes");
  m.unmount();
});
