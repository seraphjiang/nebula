// Tiny inline icon set: 24x24 outline glyphs drawn with currentColor strokes. No icon font, no network.
// Paths are plain SVG path data (several paths separated by "|"). Add an icon by adding a line here.
export const ICONS = {
  home: "M3 10.5 12 3l9 7.5|M5 9.5V20a1 1 0 0 0 1 1h4v-6h4v6h4a1 1 0 0 0 1-1V9.5",
  puzzle: "M10 4a2 2 0 1 1 4 0v1h3a1 1 0 0 1 1 1v3h-1a2 2 0 1 0 0 4h1v3a1 1 0 0 1-1 1h-3v-1a2 2 0 1 0-4 0v1H7a1 1 0 0 1-1-1v-3H5a2 2 0 1 1 0-4h1V6a1 1 0 0 1 1-1h3z",
  shield: "M12 3 5 6v5.5c0 4.4 2.9 8.2 7 9.5 4.1-1.3 7-5.1 7-9.5V6z|m9 12 2 2 4-4",
  user: "M12 12a4 4 0 1 0 0-8 4 4 0 0 0 0 8z|M4.5 20.5c.8-3.3 3.8-5 7.5-5s6.7 1.7 7.5 5",
  sun: "M12 16a4 4 0 1 0 0-8 4 4 0 0 0 0 8z|M12 2.5v2|M12 19.5v2|M4.9 4.9l1.4 1.4|M17.7 17.7l1.4 1.4|M2.5 12h2|M19.5 12h2|M4.9 19.1l1.4-1.4|M17.7 6.3l1.4-1.4",
  moon: "M20 14.5A8 8 0 0 1 9.5 4a8 8 0 1 0 10.5 10.5z",
  monitor: "M3 5h18v11H3z|M8 20h8|M12 16v4",
  search: "M11 18a7 7 0 1 0 0-14 7 7 0 0 0 0 14z|m20 20-4-4",
  command: "M9 9V6a3 3 0 1 0-3 3h3zm0 0h6m-6 0v6m6-6V6a3 3 0 1 1 3 3h-3zm0 0v6m0 0h3a3 3 0 1 1-3 3v-3zm0 0H9m0 0v3a3 3 0 1 1-3-3h3z",
  sparkles: "M12 3l1.8 5.2L19 10l-5.2 1.8L12 17l-1.8-5.2L5 10l5.2-1.8z|M19 16l.7 2 2 .7-2 .7-.7 2-.7-2-2-.7 2-.7z",
  panel: "M4 5h16v14H4z|M15 5v14",
  menu: "M4 7h16|M4 12h16|M4 17h16",
  "panel-left": "M4 5h16v14H4z|M9 5v14",
  maximize: "M4 9V4h5|M20 9V4h-5|M4 15v5h5|M20 15v5h-5",
  minimize: "M9 4v5H4|M15 4v5h5|M9 20v-5H4|M15 20v-5h5",
  x: "M6 6l12 12|M18 6 6 18",
  "chevron-right": "m9 6 6 6-6 6",
  "chevron-down": "m6 9 6 6 6-6",
  "chevron-left": "m15 6-6 6 6 6",
  check: "m5 12.5 4.5 4.5L19 7.5",
  "check-circle": "M12 21a9 9 0 1 0 0-18 9 9 0 0 0 0 18z|m8.5 12.3 2.5 2.5 4.5-5",
  "alert-triangle": "M12 4 2.8 19.5a1 1 0 0 0 .9 1.5h16.6a1 1 0 0 0 .9-1.5z|M12 10v4.5|M12 17.5v.01",
  "alert-circle": "M12 21a9 9 0 1 0 0-18 9 9 0 0 0 0 18z|M12 7.5v5.5|M12 16.5v.01",
  info: "M12 21a9 9 0 1 0 0-18 9 9 0 0 0 0 18z|M12 11v5.5|M12 7.5v.01",
  help: "M12 21a9 9 0 1 0 0-18 9 9 0 0 0 0 18z|M9.6 9.4a2.5 2.5 0 1 1 3.6 2.2c-.8.4-1.2 1-1.2 1.9|M12 17v.01",
  "log-out": "M9 4H5a1 1 0 0 0-1 1v14a1 1 0 0 0 1 1h4|M16 8l4 4-4 4|M20 12H9",
  plus: "M12 5v14|M5 12h14",
  trash: "M4 7h16|M9 7V4h6v3|M6 7l1 13h10l1-13",
  refresh: "M20 11a8 8 0 0 0-14.5-3.5L4 9|M4 4v5h5|M4 13a8 8 0 0 0 14.5 3.5L20 15|M20 20v-5h-5",
  external: "M14 4h6v6|M20 4 10 14|M18 14v5a1 1 0 0 1-1 1H5a1 1 0 0 1-1-1V7a1 1 0 0 1 1-1h5",
  inbox: "M3 13l3-8h12l3 8v6a1 1 0 0 1-1 1H4a1 1 0 0 1-1-1z|M3 13h5l1 3h6l1-3h5",
  compass: "M12 21a9 9 0 1 0 0-18 9 9 0 0 0 0 18z|m15.5 8.5-2 5-5 2 2-5z",
  settings: "M12 15a3 3 0 1 0 0-6 3 3 0 0 0 0 6z|M19.4 13a7.6 7.6 0 0 0 0-2l2-1.6-2-3.4-2.4 1a7.5 7.5 0 0 0-1.7-1L15 3.5h-4L10.7 6a7.5 7.5 0 0 0-1.7 1l-2.4-1-2 3.4 2 1.6a7.6 7.6 0 0 0 0 2l-2 1.6 2 3.4 2.4-1a7.5 7.5 0 0 0 1.7 1l.3 2.5h4l.3-2.5a7.5 7.5 0 0 0 1.7-1l2.4 1 2-3.4z",
  key: "M8 15a4 4 0 1 1 3.9-4.9L21 11v3h-2v2h-3v-2h-2.2A4 4 0 0 1 8 15z|M7 11v.01",
  clock: "M12 21a9 9 0 1 0 0-18 9 9 0 0 0 0 18z|M12 7v5l3 2",
  list: "M9 6h11|M9 12h11|M9 18h11|M4.5 6v.01|M4.5 12v.01|M4.5 18v.01",
  grid: "M4 4h7v7H4z|M13 4h7v7h-7z|M4 13h7v7H4z|M13 13h7v7h-7z",
  store: "M4 9l1.5-5h13L20 9|M4 9a2.7 2.7 0 0 0 5.3 0 2.7 2.7 0 0 0 5.4 0A2.7 2.7 0 0 0 20 9|M5 11.5V20h14v-8.5|M10 20v-5h4v5",
  ban: "M12 21a9 9 0 1 0 0-18 9 9 0 0 0 0 18z|m5.6 5.6 12.8 12.8",
  lock: "M6 11h12v9H6z|M8.5 11V8a3.5 3.5 0 0 1 7 0v3",
  send: "M4 12 20 4l-5 16-3.5-6.5z|M11.5 13.5 20 4",
  stop: "M7 7h10v10H7z",
  copy: "M9 9h11v11H9z|M5 15V5a1 1 0 0 1 1-1h10",
  layers: "m12 3 9 5-9 5-9-5z|m3 13 9 5 9-5",
  bolt: "M13 3 5 13.5h6L10 21l8-10.5h-6z",
  activity: "M3 12h4l3-8 4 16 3-8h4",
  workflow: "M4 4h6v6H4z|M14 14h6v6h-6z|M10 7h4a3 3 0 0 1 3 3v4",
  flag: "M5 21V4|M5 4h12l-2.5 4L17 12H5",
  terminal: "M4 5h16v14H4z|m8 10 3 2.5L8 15|M13 15h4",
  more: "M5 12v.01|M12 12v.01|M19 12v.01",
  // one distinct glyph per kind of destination (nav, Home apps, palette): see docs/DESIGN.md "Iconography"
  database: "M12 10c4.4 0 8-1.3 8-3s-3.6-3-8-3-8 1.3-8 3 3.6 3 8 3z|M4 7v10c0 1.7 3.6 3 8 3s8-1.3 8-3V7|M4 12c0 1.7 3.6 3 8 3s8-1.3 8-3",
  "chart-line": "M4 4v16h16|m7 15 4-5 3 3 5-7",
  "layout-grid": "M4 4h7v9H4z|M13 4h7v5h-7z|M13 11h7v9h-7z|M4 15h7v5H4z",
  "arrow-right-left": "M16 3l4 4-4 4|M20 7H9|M8 21l-4-4 4-4|M4 17h11",
  download: "M12 3v12|m7 11 5 5 5-5|M5 21h14",
  message: "M4 5a1 1 0 0 1 1-1h14a1 1 0 0 1 1 1v10a1 1 0 0 1-1 1h-8l-5 4v-4H5a1 1 0 0 1-1-1z|M8 9h8|M8 12h5",
  flask: "M9 3h6|M10 3v6.5L4.6 18.2A1.5 1.5 0 0 0 5.9 20.5h12.2a1.5 1.5 0 0 0 1.3-2.3L14 9.5V3|M7.5 14.5h9",
} as const;
Object.freeze(ICONS); // shared by every extension (X23): not writable
export type IconName = keyof typeof ICONS;
/** R195-01: an icon name is data an extension supplies. `name in ICONS` and `ICONS[name]` also see the properties every object has ("constructor", "__proto__", ...), so the
 * lookup is by own property only, and a name that is not an icon draws the default one. */
export const hasIcon = (name: unknown): name is IconName => typeof name === "string" && Object.hasOwn(ICONS, name);
/** The path data of an icon: the named one, or the grid for any name that is not one of the kit's. */
export const iconPaths = (name: unknown): string[] => (hasIcon(name) ? ICONS[name] : ICONS.grid).split("|");

const NS = "http://www.w3.org/2000/svg";
/** Build an <svg> element for vanilla DOM code (the shell chrome). Decorative: aria-hidden. */
export function iconEl(name: IconName | string, size = 16): SVGSVGElement {
  const svg = document.createElementNS(NS, "svg");
  svg.setAttribute("viewBox", "0 0 24 24");
  svg.setAttribute("width", String(size)); svg.setAttribute("height", String(size));
  svg.setAttribute("fill", "none"); svg.setAttribute("stroke", "currentColor");
  svg.setAttribute("stroke-width", "1.75"); svg.setAttribute("stroke-linecap", "round"); svg.setAttribute("stroke-linejoin", "round");
  svg.setAttribute("aria-hidden", "true"); svg.setAttribute("focusable", "false");
  svg.setAttribute("class", "nb-icon");
  for (const d of iconPaths(name)) {
    const p = document.createElementNS(NS, "path");
    p.setAttribute("d", d);
    svg.append(p);
  }
  return svg;
}
