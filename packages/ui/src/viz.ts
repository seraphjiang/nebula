// @nebula/ui/viz: the host side of visualizations (ADR 0002). A separate entry, loaded where a panel is drawn, so the kit and the shell do not pay for it.
// It holds no visualization type. Types are extensions; this draws their fallback, owns their box and maps their events.
export { bindVizHost, type VizFacadeLike } from "./viz/bridge.js";
export { VizHost, type VizHostProps } from "./viz/VizHost.js";
export { Fallback, fallbackText, typeName, packName, type FallbackProps, type FallbackState } from "./viz/Fallback.js";
export { DataToggle, FramesTable, TABLE_ROW_CAP } from "./viz/DataToggle.js";
export { mapEvent, declared, primaryField, type VizAction } from "./viz/events.js";
export { csvCell, framesToCsv, csvBlob, jsonBlob, fileName, svgToPng, saveBlob } from "./viz/export.js";
export { readTheme, fillDefaults } from "./viz/theme.js";
export { vizCssText, adoptVizStyles } from "./viz/styles.js";
export type * from "./viz/types.js";
