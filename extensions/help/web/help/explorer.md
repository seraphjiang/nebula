Explorer is where you read and search your logs. Pick a data source, choose how far back to look, and type what you are looking for.

## Search your logs {#search}

1. Choose a **Data source** (for example your OpenTelemetry logs).
2. Type a word, a phrase or a field filter in the search box. Plain words match the message; `service:checkout` narrows to one service.
3. Press **Run** (or Ctrl+Enter). Results appear as a list of events with a histogram above them.

Open an event to see all of its fields. The search box also accepts a full query language; use the tabs above the box to switch.

## Choose a time range {#range}

The **Time range** control sets how far back to look. Pick a quick range such as the last hour, or enter exact times. If nothing arrived in the range you chose, Explorer widens it once and tells you, with a way back.

The same range is shared with Traces and Metrics when the link next to it is on, so moving between pages keeps what you were looking at.

## Narrow down with fields {#fields}

The field list on the left shows which fields your results have and how many rows carry each. Type `field:value`, for example `severity_text:ERROR`, to keep only the matching events. Your filter appears as a pill under the search box.

## Jump to traces and metrics {#related}

When an event mentions a service or a trace, the **Related** strip and the links on the row open Traces or Metrics for the same thing. Use **Back to** to return to your search exactly as you left it.
