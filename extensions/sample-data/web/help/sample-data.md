Sample data fills a data source with example logs, traces and metrics of a small online shop, so a new workspace has something to explore. Everything is marked as sample data and can be removed again.

## Choose where it goes {#target}

Pick a **Data source** of a type that holds the data: OpenSearch or ClickHouse for logs and traces, Prometheus for metrics. Without one, press **Add a data source** first (see [Data sources](help:datasources)). Templates for dashboards need Prometheus with the sample metrics; see [Start from a template](help:dashboards#templates).

## Install and preview {#install}

Choose the datasets and the size, use **Preview** to see what will be written, then **Install sample data**. A write credential may be needed. The page shows the job and any problem.

## Remove it {#remove}

**Delete sample data** removes everything the install wrote and nothing else. **Stop tracking** forgets the install and leaves the data in place.
