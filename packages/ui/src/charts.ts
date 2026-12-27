// @nebula/ui/charts: charts driven by result frames. A separate entry so the kit's main bundle (and the shell's critical path) does not carry it.
// Load it where it is used; from a lazily loaded chunk or `await import("@nebula/ui/charts")`.
export { TimeSeries, MAX_SERIES, type TimeSeriesProps } from "./charts/TimeSeries.js";
export { BarChart, StatPanel, FrameTable, Heatmap, type BarItem, type Threshold, type HeatData } from "./charts/Others.js";
export { FrameViz, type FrameVizProps } from "./charts/FrameViz.js";
export { frameSeries, frameItems, frameStat, frameHeat, shapeOf, pickViz, compatibleViz, frameRows, toEpoch, type FrameLike, type FieldLike, type SeriesLike, type Shape, type VizKind } from "./charts/frame.js";
export { formatValue, formatNumber, formatTime, formatFull, niceTicks, timeTicks, downsample, nearestIndex, linePath, medianStep } from "./charts/math.js";
export { chartsCssText, adoptChartStyles } from "./charts/styles.js";
export { adoptCss, mountPreact, type PreactMount } from "./viz-kit.js";
