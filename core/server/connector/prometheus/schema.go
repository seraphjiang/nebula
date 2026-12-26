package prometheus

const configSchema = `{
  "$schema": "https://json-schema.org/draft/2020-12/schema",
  "title": "Prometheus connection",
  "type": "object",
  "additionalProperties": false,
  "required": ["baseUrl"],
  "properties": {
    "baseUrl": {"type": "string", "minLength": 8, "maxLength": 2048, "pattern": "^https?://", "description": "Base URL, e.g. https://prom.internal:9090 or https://host/prometheus (path prefix allowed). No credentials, no query."},
    "authType": {"type": "string", "enum": ["none", "basic", "bearer"], "default": "none"},
    "username": {"type": "string", "maxLength": 256, "description": "Basic auth user; password goes in secrets."},
    "timeoutSeconds": {"type": "integer", "minimum": 1, "maximum": 300, "default": 30},
    "maxSeries": {"type": "integer", "minimum": 1, "maximum": 5000, "default": 500, "description": "Series beyond this are dropped and the result is flagged truncated."},
    "maxResponseBytes": {"type": "integer", "minimum": 1024, "maximum": 268435456, "default": 33554432},
    "tlsCaPem": {"type": "string", "maxLength": 65536, "description": "PEM CA bundle to trust (public certificate, not secret)."},
    "tlsServerName": {"type": "string", "maxLength": 253},
    "tlsInsecureSkipVerify": {"type": "boolean", "default": false, "description": "Skip TLS verification. Refused unless the operator enabled connectors.allow_insecure_tls; prefer tlsCaPem."},
    "allowedAddressRanges": {"type": "array", "maxItems": 64, "items": {"type": "string", "maxLength": 64}, "description": "Narrows this datasource to these CIDRs or IPs (it can never widen what the operator allows; the operator opens ranges with connectors.allowed_address_ranges). Cloud metadata addresses are never reachable."}
  },
  "allOf": [
    {"if": {"properties": {"authType": {"const": "basic"}}, "required": ["authType"]}, "then": {"required": ["username"]}}
  ]
}`

const secretsSchema = `{
  "$schema": "https://json-schema.org/draft/2020-12/schema",
  "title": "Prometheus secrets",
  "type": "object",
  "additionalProperties": false,
  "properties": {
    "password": {"type": "string", "maxLength": 1024, "description": "Basic auth password."},
    "bearerToken": {"type": "string", "maxLength": 8192},
    "tlsClientCert": {"type": "string", "maxLength": 65536, "description": "PEM client certificate for mTLS."},
    "tlsClientKey": {"type": "string", "maxLength": 65536, "description": "PEM client key for mTLS."}
  }
}`

const querySchema = `{
  "$schema": "https://json-schema.org/draft/2020-12/schema",
  "title": "Prometheus query",
  "type": "object",
  "additionalProperties": false,
  "required": ["type"],
  "properties": {
    "type": {"type": "string", "enum": ["instant", "range", "labels", "labelValues", "series"]},
    "expr": {"type": "string", "minLength": 1, "maxLength": 16384, "description": "PromQL (instant, range)."},
    "time": {"type": "string", "format": "date-time", "description": "Evaluation time for instant queries; defaults to the request 'to', else now."},
    "start": {"type": "string", "format": "date-time", "description": "Range start; the request time range wins when set."},
    "end": {"type": "string", "format": "date-time"},
    "step": {"type": ["string", "number"], "description": "Resolution: a duration like '15s' or '1m', or seconds. Omitted: derived from the range. Raised automatically when it would exceed 11000 points per series."},
    "label": {"type": "string", "pattern": "^[a-zA-Z_][a-zA-Z0-9_]*$|^__name__$", "description": "Label name (labelValues)."},
    "match": {"type": "array", "maxItems": 20, "items": {"type": "string", "minLength": 1, "maxLength": 4096}, "description": "Series selectors (required for series, optional narrowing for labels/labelValues)."}
  },
  "allOf": [
    {"if": {"properties": {"type": {"enum": ["instant", "range"]}}}, "then": {"required": ["expr"]}},
    {"if": {"properties": {"type": {"const": "labelValues"}}, "required": ["type"]}, "then": {"required": ["label"]}},
    {"if": {"properties": {"type": {"const": "series"}}, "required": ["type"]}, "then": {"required": ["match"], "properties": {"match": {"minItems": 1}}}}
  ]
}`
