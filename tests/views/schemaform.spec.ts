import { test } from "node:test";
import assert from "node:assert/strict";
import { buildSecrets, buildValue, conditionalRequired, fieldsOf, initialValues } from "../../extensions/datasources/web/src/schemaform";

const schema = {
  type: "object", required: ["baseUrl"],
  properties: {
    baseUrl: { type: "string", pattern: "^https?://", minLength: 8 },
    authType: { type: "string", enum: ["none", "basic"], default: "none" },
    username: { type: "string" },
    timeoutSeconds: { type: "integer", minimum: 1, maximum: 300, default: 30 },
    insecure: { type: "boolean", default: false },
    ranges: { type: "array", items: { type: "string" } },
    tlsCaPem: { type: "string", maxLength: 65536 },
  },
  allOf: [{ if: { properties: { authType: { const: "basic" } }, required: ["authType"] }, then: { required: ["username"] } }],
};

test("fields get kinds, labels and the required flag from the schema", () => {
  const f = fieldsOf(schema);
  assert.deepEqual(f.map((x) => [x.key, x.kind, x.required]), [["baseUrl", "text", true], ["authType", "enum", false], ["username", "text", false], ["timeoutSeconds", "integer", false], ["insecure", "boolean", false], ["ranges", "list", false], ["tlsCaPem", "textarea", false]]);
  assert.equal(f[0].label, "Base Url");
  assert.equal(fieldsOf(schema, { basic: 2 }).filter((x) => x.advanced).length, 5, "beyond the first two and the required ones is advanced");
  assert.deepEqual(fieldsOf(undefined), []);
});

test("endpoint fields: everything is part of the target except limits, unless the schema says otherwise", () => {
  const f = fieldsOf({ type: "object", properties: { baseUrl: { type: "string" }, timeoutSeconds: { type: "integer" }, region: { type: "string" }, note: { type: "string", "x-nebula-endpoint": false }, hook: { type: "string", "x-nebula-endpoint": true }, allowedAddressRanges: { type: "array", items: { type: "string" } } } });
  assert.deepEqual(f.filter((x) => x.endpoint).map((x) => x.key), ["baseUrl", "region", "hook"]);
});

test("buildValue types values, leaves empty optionals out and reports field errors", () => {
  const f = fieldsOf(schema);
  const v = initialValues(f);
  assert.equal(v.authType, "none"); assert.equal(v.timeoutSeconds, "30");
  assert.deepEqual(buildValue(f, v, schema).errors, { baseUrl: "Required." });
  const ok = buildValue(f, { ...v, baseUrl: "http://127.0.0.1:19200", ranges: "10.0.0.0/8\n\n127.0.0.1" }, schema);
  assert.deepEqual(ok.errors, {});
  assert.deepEqual(ok.value, { baseUrl: "http://127.0.0.1:19200", authType: "none", timeoutSeconds: 30, ranges: ["10.0.0.0/8", "127.0.0.1"] });
  const bad = buildValue(f, { ...v, baseUrl: "ftp://x.example", timeoutSeconds: "999" }, schema).errors;
  assert.match(bad.baseUrl, /format/); assert.match(bad.timeoutSeconds, /At most 300/);
  assert.match(buildValue(f, { ...v, baseUrl: "http://a.example", timeoutSeconds: "1.5" }, schema).errors.timeoutSeconds, /whole number/);
});

test("conditional requirements follow the current values", () => {
  const f = fieldsOf(schema);
  const v = { ...initialValues(f), baseUrl: "http://a.example", authType: "basic" };
  assert.deepEqual([...conditionalRequired(schema, v)], ["username"]);
  assert.deepEqual(buildValue(f, v, schema).errors, { username: "Required." });
  assert.deepEqual(buildValue(f, { ...v, username: "ann" }, schema).errors, {});
});

test("secrets: create needs required ones, edit keeps untouched, sets strings and removes with null", () => {
  const cred = { type: "object", required: ["password"], properties: { password: { type: "string", maxLength: 10 }, apiKey: { type: "string" } } };
  const f = fieldsOf(cred, { basic: 99 });
  assert.deepEqual(buildSecrets(f, {}, {}, cred, false).errors, { password: "Required." });
  assert.deepEqual(buildSecrets(f, {}, {}, cred, true), { secrets: {}, errors: {} });
  assert.deepEqual(buildSecrets(f, { password: "s3", apiKey: "" }, { apiKey: true }, cred, true).secrets, { password: "s3", apiKey: null });
  assert.match(buildSecrets(f, { password: "x".repeat(11) }, {}, cred, true).errors.password, /At most 10/);
});
