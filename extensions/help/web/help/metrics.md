Metrics draws charts from a Prometheus data source. You can write a PromQL query yourself or build one by choosing a metric and filters.

## Write or build a query {#query}

1. Choose the **Prometheus** data source.
2. Type a PromQL query, for example `sum(rate(http_requests_total[5m]))`, or use the builder to pick a metric, add filters and group by a label.
3. Press **Run** (or Ctrl+Enter).

You can add more than one query to compare series on the same chart. The builder and the text always agree: edit either one.

## Read the chart {#chart}

Hover the chart to see the value of each series at that moment. The legend names each line, and a table view lists the same numbers.

## Step, unit and chart type {#options}

Open **Options** to change the step (the distance between points), the unit shown on the axis, and the chart type: lines, area or bars. **Auto** picks a step that suits the time range. Switch to **Instant** to see a single value per series at the end of the range.

## Jump to logs and traces {#related}

The **Related** strip opens Explorer or Traces for the same service and time range. A metric that spikes is usually the quickest way to find the logs and traces that explain it.
