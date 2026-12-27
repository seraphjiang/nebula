Migration moves your logs, traces and metrics from another system into OpenTelemetry storage, and converts the queries and dashboards you already have. Every step can be previewed first, and nothing is written until you confirm.

## Start a migration {#start}

1. Press **New migration**, or choose a source on the right to start with it already picked.
2. Name the migration and choose where the data comes from. Pick an existing data source, or enter the connection details of a new one.
3. Choose what to move: logs, traces, metrics, queries or dashboards, and the time range.

Passwords and tokens are kept in the vault and are never shown again.

## Preview before you run {#preview}

The **Plan** step shows what would move before anything is written. Review it, then **Run**. You can pause or cancel a running migration, and **Verify** compares counts at both ends and writes a report.

## Convert queries {#queries}

The query tool translates a query from Splunk SPL, OpenSearch DSL, PromQL or ClickHouse SQL into the query language of your target. Paste the query, choose the languages and read the result and the notes about anything that changed meaning.

## Import dashboards {#dashboards}

The dashboard import reads a Grafana, OpenSearch Dashboards or Splunk dashboard export and creates a Nebula dashboard from it. Panels that use a query the import cannot convert are kept with a note, so you can fix them by hand.
