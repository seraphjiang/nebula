A data source is a connection to a system Nebula reads from, such as OpenSearch, Prometheus or ClickHouse. Explorer, Metrics, Traces and dashboards all query through data sources.

## Add a data source {#add}

Press **Add data source** (or **Connect your first data source** on a new workspace). Choose the **Type**, give it a **Name** and fill in the connection fields. Tick the box that confirms you checked the address, then **Save**. The network address must be allowed by the operator of your Nebula; a refusal says so.

## Check its health {#health}

Each source shows a **Health** line after it is saved. If it is not healthy, open it and check the address, the credential and that the server is reachable from Nebula. Fix it and save again.

## Defaults and access {#defaults}

Mark one source per type as the default, so pages open on the right data without asking. A dashboard that is shared with you still needs your own access to the data source it uses; see [Share a dashboard](help:dashboards#share).
