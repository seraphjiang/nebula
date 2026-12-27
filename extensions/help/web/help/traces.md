Traces follows one request through all the services it touched. Search for slow or failing requests, then open one to see where the time went.

## Search traces {#search}

1. Choose a **Data source** that holds traces.
2. Choose a **Service** (the services panel lists the busiest ones with their error rate and latency).
3. Press **Search**. Each row shows the root operation, how long the request took, how many spans it has and whether it had errors.

## Filter by operation, time and tags {#filters}

Open **Filters** to narrow by operation name, a maximum duration such as `2s`, a result limit and tags written as `key=value`, one per line. Use the **Time range** control to look further back or closer in.

## Read a waterfall {#waterfall}

Click a trace to open it. The waterfall shows every span as a bar: the left edge is when it started, the length is how long it took, and rows are indented by who called whom. Spans with errors are marked. Click a span to see its attributes.

If one bar takes most of the width, that is where the time went. Look at its children to see whether it was waiting on something else.

## Jump to logs and metrics {#related}

From a trace, the **Related** strip opens the logs written during the request in Explorer, or the metrics of the same service in Metrics, with the matching time range.
