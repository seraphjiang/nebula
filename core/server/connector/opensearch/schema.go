package opensearch

const configSchema = `{
  "$schema": "https://json-schema.org/draft/2020-12/schema",
  "title": "OpenSearch / Elasticsearch connection",
  "type": "object",
  "additionalProperties": false,
  "required": ["baseUrl"],
  "properties": {
    "baseUrl": {"type": "string", "minLength": 8, "maxLength": 2048, "pattern": "^https?://", "description": "e.g. https://search.internal:9200. No credentials, no query."},
    "flavor": {"type": "string", "enum": ["opensearch", "elasticsearch"], "default": "opensearch", "description": "Selects the SQL/PPL endpoints: /_plugins/_sql and /_plugins/_ppl (opensearch) or /_sql (elasticsearch, no PPL)."},
    "authType": {"type": "string", "enum": ["none", "basic", "apiKey", "sigv4"], "default": "none", "description": "sigv4 signs for AWS: an OpenSearch Service domain (service es) or an OpenSearch Serverless collection (service aoss)."},
    "username": {"type": "string", "maxLength": 256},
    "region": {"type": "string", "pattern": "^[a-z]{2}(-[a-z]+)+-[0-9]+$|^$", "description": "AWS region (sigv4)."},
    "service": {"type": "string", "enum": ["es", "aoss"], "default": "es", "description": "SigV4 service name. es: an Amazon OpenSearch Service domain (https://search-name-id.region.es.amazonaws.com, the full API). aoss: an OpenSearch Serverless collection (https://id.region.aoss.amazonaws.com, a subset of the API: no root info call, no cluster APIs; access is granted by a data access policy that must list the signing identity)."},
    "awsCredentials": {"type": "string", "enum": ["stored", "environment"], "default": "stored", "description": "sigv4 only. stored: the awsAccessKeyId and awsSecretAccessKey secrets of this datasource. environment: the server's own AWS identity (environment variables, web identity token, container or instance role); only when the operator turned on connectors.allow_aws_environment_credentials, and then no keys are stored here."},
    "awsIdentityLabel": {"type": "string", "maxLength": 64, "description": "awsCredentials environment only: the operator's name for the role that is lent (connectors.aws_environment_identity). It must match; audit rows of this datasource carry it. Ask the person who runs the server for the name."},
    "timeoutSeconds": {"type": "integer", "minimum": 1, "maximum": 300, "default": 30},
    "pageSize": {"type": "integer", "minimum": 10, "maximum": 10000, "default": 1000, "description": "Rows per upstream request when paginating."},
    "maxResponseBytes": {"type": "integer", "minimum": 1024, "maximum": 268435456, "default": 33554432, "description": "Cap per upstream response."},
    "tlsCaPem": {"type": "string", "maxLength": 65536},
    "tlsServerName": {"type": "string", "maxLength": 253},
    "tlsInsecureSkipVerify": {"type": "boolean", "default": false, "description": "Skip TLS verification. Refused unless the operator enabled connectors.allow_insecure_tls; prefer tlsCaPem."},
    "allowedAddressRanges": {"type": "array", "maxItems": 64, "items": {"type": "string", "maxLength": 64}, "description": "Narrows this datasource to these CIDRs or IPs (it can never widen what the operator allows; the operator opens ranges with connectors.allowed_address_ranges). Cloud metadata addresses are never reachable."}
  },
  "allOf": [
    {"if": {"properties": {"authType": {"const": "basic"}}, "required": ["authType"]}, "then": {"required": ["username"]}},
    {"if": {"properties": {"authType": {"const": "sigv4"}}, "required": ["authType"]}, "then": {"required": ["region"], "properties": {"region": {"minLength": 1}}}}
  ]
}`

const secretsSchema = `{
  "$schema": "https://json-schema.org/draft/2020-12/schema",
  "title": "OpenSearch / Elasticsearch secrets",
  "type": "object",
  "additionalProperties": false,
  "properties": {
    "password": {"type": "string", "maxLength": 1024},
    "apiKey": {"type": "string", "maxLength": 4096, "description": "Base64 'id:key' value sent as 'Authorization: ApiKey'."},
    "awsAccessKeyId": {"type": "string", "maxLength": 128},
    "awsSecretAccessKey": {"type": "string", "maxLength": 256},
    "awsSessionToken": {"type": "string", "maxLength": 8192},
    "tlsClientCert": {"type": "string", "maxLength": 65536},
    "tlsClientKey": {"type": "string", "maxLength": 65536}
  }
}`

const querySchema = `{
  "$schema": "https://json-schema.org/draft/2020-12/schema",
  "title": "OpenSearch / Elasticsearch query",
  "type": "object",
  "additionalProperties": false,
  "required": ["type"],
  "properties": {
    "type": {"type": "string", "enum": ["dsl", "sql", "ppl", "indices", "mapping"]},
    "index": {"type": "string", "minLength": 1, "maxLength": 1024, "pattern": "^[A-Za-z0-9_.*,:+-]+$", "description": "Index, alias, data stream or wildcard pattern (dsl, mapping). Comma separates several."},
    "body": {"type": "object", "description": "Search request body (dsl). 'size' and 'from' are controlled by 'limit'; 'aggs' results come back as a flattened Frame."},
    "query": {"type": "string", "minLength": 1, "maxLength": 65536, "description": "SQL or PPL text (sql, ppl). Read-only statements only."},
    "pattern": {"type": "string", "minLength": 1, "maxLength": 1024, "pattern": "^[A-Za-z0-9_.*,:+-]+$", "default": "*", "description": "Index name pattern (indices)."},
    "limit": {"type": "integer", "minimum": 0, "maximum": 100000, "description": "Maximum rows to return; also bounded by the request MaxRows. Default 100. With aggs, hits are only returned when limit > 0."},
    "pagination": {"type": "string", "enum": ["auto", "none", "searchAfter", "scroll"], "default": "auto", "description": "dsl only. auto: one request if limit fits in pageSize, else search_after."}
  },
  "allOf": [
    {"if": {"properties": {"type": {"const": "dsl"}}, "required": ["type"]}, "then": {"required": ["index"]}},
    {"if": {"properties": {"type": {"const": "mapping"}}, "required": ["type"]}, "then": {"required": ["index"]}},
    {"if": {"properties": {"type": {"enum": ["sql", "ppl"]}}, "required": ["type"]}, "then": {"required": ["query"]}}
  ]
}`
