// Long tasks (main thread blocked for over 50 ms) seen since this extension was activated, via the standard PerformanceObserver.
const seen: { at: number; duration: number }[] = [];
let obs: PerformanceObserver | undefined;
export function watchLongTasks(): { dispose(): void } {
  try {
    obs = new PerformanceObserver((l) => { for (const e of l.getEntries()) { seen.push({ at: Math.round(e.startTime), duration: e.duration }); if (seen.length > 200) seen.shift(); } });
    obs.observe({ type: "longtask", buffered: true });
  } catch { /* not supported by this browser */ }
  return { dispose() { obs?.disconnect(); } };
}
export const longTasks = () => seen.slice();
