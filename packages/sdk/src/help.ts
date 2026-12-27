// Help topics (X30): the core only offers the contribution point and the service; it names no page and draws no help content.
//   - An extension lists topics in its manifest (contributes.help): id, title, route prefixes, a markdown file, sections, videos.
//   - The shell turns the manifests of enabled extensions into a HelpRegistry (helpTopicsFromManifests). Every file path is checked here
//     and resolved to a same-origin /ext/<id>/<version>/web/... URL; anything that does not look like a plain file under web/ is dropped.
//   - ctx.help.open(topic, section) hands the choice to the one extension that registered a viewer (permission help:viewer, normally
//     nebula.help). With no viewer open() returns false and pages hide their Help links (canOpen()).
import type { Disposable } from "./index";

export interface HelpSection { id: string; title: string }
export interface HelpVideo {
  id: string; title: string; seconds?: number;
  /** Same-origin URLs (the contributing extension's web/ files). */
  src: string; captions: string; transcript: string; poster?: string;
  /** The steps of the video as data (story mode): same-origin JSON, format 1. */
  story?: string;
}
export interface HelpTopic {
  id: string; title: string; summary: string; order: number;
  /** Path prefixes of the pages this topic explains (a page at /traces/abc matches "/traces"). */
  routes: readonly string[]; keywords: readonly string[];
  /** Same-origin URL of the markdown file. */
  contentUrl: string; sections: readonly HelpSection[]; videos: readonly HelpVideo[];
  /** The extension that contributed it. */
  extensionId: string;
  /** True when that extension is first-party (the server's provenance verdict, R45-01). A viewer shows the contributing extension when it is false. */
  firstParty: boolean;
}
export interface HelpTarget {
  topic?: string; section?: string;
  /** The page the person was on when help opened (a same-site path), so the viewer can offer "Back". */
  from?: string;
}
export interface HelpApi {
  /** Topics of all enabled extensions, in display order. Data only. */
  topics(): readonly HelpTopic[];
  topic(id: string): HelpTopic | undefined;
  /** The topic that explains the page at `path` (default: the current page): the longest matching route prefix. */
  forRoute(path?: string): HelpTopic | undefined;
  /** True when a help viewer is installed and (when given) the topic exists: pages show their Help link only then. */
  canOpen(topic?: string): boolean;
  /** Open help (the index when `topic` is empty). Returns false when there is no viewer, or the topic is unknown. An unknown section opens the topic. */
  open(topic?: string, section?: string): boolean;
  /** Needs permission help:viewer. Only one viewer can be registered at a time. */
  registerViewer(open: (target: HelpTarget) => void): Disposable;
  /** Called when topics or the viewer change. */
  onChange(fn: () => void): Disposable;
}

const ID = /^[a-z][a-z0-9-]{0,40}$/;
const ROUTE = /^\/[a-z0-9/_-]{0,80}$/;
const FILE = /^web\/[A-Za-z0-9_-][A-Za-z0-9_./-]{0,160}$/;
const EXT = { md: /\.md$/, video: /\.webm$/, captions: /\.vtt$/, text: /\.txt$/, poster: /\.(png|jpe?g|webp)$/, story: /\.story\.json$/ };

/** Resolve a manifest file path to a same-origin URL, or undefined when it is not a plain web/ file of the wanted kind. */
export function helpAssetUrl(base: string, extId: string, version: string, path: unknown, kind: keyof typeof EXT): string | undefined {
  if (typeof path !== "string" || !FILE.test(path) || path.includes("..") || path.includes("//") || !EXT[kind].test(path)) return undefined;
  if (!/^[a-z0-9][a-z0-9._-]{0,80}$/i.test(extId) || !/^[0-9A-Za-z._+-]{1,40}$/.test(version)) return undefined;
  return `${base}/ext/${extId}/${version}/${path}`;
}

const str = (v: unknown, max: number): string => (typeof v === "string" ? v.slice(0, max) : "");

/**
 * The topics the manifests of `extensions` contribute. A topic with a bad id, title or content path is dropped. On an id clash a
 * first-party extension (`firstParty`, the server's verdict from the boot payload) wins over any other; otherwise the first wins
 * (R45-01). Each topic records its extension and whether it is first-party.
 */
export function helpTopicsFromManifests(extensions: readonly { id: string; version: string; manifest?: unknown; firstParty?: boolean }[], base: string): HelpTopic[] {
  const out = new Map<string, HelpTopic>();
  const ordered = [...extensions.filter((e) => e.firstParty === true), ...extensions.filter((e) => e.firstParty !== true)]; // stable: first-party extensions claim ids first
  for (const e of ordered) {
    const list = (e.manifest as { contributes?: { help?: unknown } } | undefined)?.contributes?.help;
    if (!Array.isArray(list)) continue;
    for (const raw of list.slice(0, 40)) {
      const t = raw as Record<string, unknown> | null;
      if (!t || typeof t !== "object" || typeof t.id !== "string" || !ID.test(t.id) || out.has(t.id)) continue;
      const title = str(t.title, 60);
      const contentUrl = helpAssetUrl(base, e.id, e.version, t.content, "md");
      if (!title || !contentUrl) continue;
      const sections: HelpSection[] = [];
      for (const s of Array.isArray(t.sections) ? t.sections.slice(0, 24) : []) {
        const sec = s as Record<string, unknown>;
        if (typeof sec?.id === "string" && ID.test(sec.id) && str(sec.title, 80) && !sections.some((x) => x.id === sec.id)) sections.push({ id: sec.id, title: str(sec.title, 80) });
      }
      const videos: HelpVideo[] = [];
      for (const v of Array.isArray(t.videos) ? t.videos.slice(0, 3) : []) {
        const vid = v as Record<string, unknown>;
        const src = helpAssetUrl(base, e.id, e.version, vid?.src, "video"), captions = helpAssetUrl(base, e.id, e.version, vid?.captions, "captions"), transcript = helpAssetUrl(base, e.id, e.version, vid?.transcript, "text");
        if (typeof vid?.id !== "string" || !ID.test(vid.id) || !str(vid.title, 80) || !src || !captions || !transcript) continue; // a video without captions and a transcript is not shown
        const poster = vid.poster === undefined ? undefined : helpAssetUrl(base, e.id, e.version, vid.poster, "poster");
        const storyUrl = vid.story === undefined ? undefined : helpAssetUrl(base, e.id, e.version, vid.story, "story");
        videos.push({ id: vid.id, title: str(vid.title, 80), ...(Number.isInteger(vid.seconds) ? { seconds: vid.seconds as number } : {}), src, captions, transcript, ...(poster ? { poster } : {}), ...(storyUrl ? { story: storyUrl } : {}) });
      }
      out.set(t.id, {
        id: t.id, title, summary: str(t.summary, 240), order: Number.isInteger(t.order) ? (t.order as number) : 100,
        routes: (Array.isArray(t.routes) ? t.routes : []).filter((r): r is string => typeof r === "string" && ROUTE.test(r) && !r.includes("//")).slice(0, 8),
        keywords: (Array.isArray(t.keywords) ? t.keywords : []).filter((k): k is string => typeof k === "string" && !!k).map((k) => k.slice(0, 40)).slice(0, 20),
        contentUrl, sections, videos, extensionId: e.id, firstParty: e.firstParty === true,
      });
    }
  }
  return [...out.values()].sort((a, b) => a.order - b.order || a.title.localeCompare(b.title));
}

/** Only a same-site path: one slash, no scheme, no backslash, no dot segments. */
export const safeSitePath = (p: unknown): string | undefined =>
  typeof p === "string" && p.length <= 300 && /^\/(?!\/)[^\\\s]*$/.test(p) && !/(^|\/)\.\.?(\/|\?|#|$)/.test(p.split(/[?#]/)[0]!) ? p : undefined;

export class HelpRegistry {
  #topics: HelpTopic[];
  #viewer?: { ext: string; open: (t: HelpTarget) => void };
  #subs = new Set<() => void>();
  /** The shell sets it: the current page path (without the base path). */
  currentPath: () => string = () => "/";
  constructor(topics: readonly HelpTopic[] = []) { this.#topics = [...topics]; }
  setTopics(t: readonly HelpTopic[]) { this.#topics = [...t]; this.#emit(); }
  #emit() { for (const f of [...this.#subs]) { try { f(); } catch (e) { console.error("[nebula] help listener failed", e); } } }

  api(extId: string, granted: readonly string[]): HelpApi {
    const reg = this;
    const forRoute = (path?: string) => {
      const p = (path ?? reg.currentPath()).split(/[?#]/)[0]!.replace(/\/+$/, "") || "/";
      // A first-party topic that matches the page always beats a third-party one, however specific its route (R45-01).
      const match = (only: (t: HelpTopic) => boolean) => {
        let best: HelpTopic | undefined, len = -1;
        for (const t of reg.#topics) if (only(t)) for (const r of t.routes) if ((p === r || p.startsWith(r + "/")) && r.length > len) { best = t; len = r.length; }
        return best;
      };
      return match((t) => t.firstParty) ?? match(() => true);
    };
    return {
      topics: () => reg.#topics,
      topic: (id) => reg.#topics.find((t) => t.id === id),
      forRoute,
      canOpen: (topic) => !!reg.#viewer && (!topic || reg.#topics.some((t) => t.id === topic)),
      open(topic, section) {
        const v = reg.#viewer;
        if (!v) return false;
        if (topic !== undefined && !reg.#topics.some((t) => t.id === topic)) return false;
        const from = safeSitePath(reg.currentPath());
        try { v.open({ ...(topic ? { topic } : {}), ...(topic && typeof section === "string" && ID.test(section) ? { section } : {}), ...(from ? { from } : {}) }); } catch (e) { console.error("[nebula] help viewer failed", e); return false; }
        return true;
      },
      registerViewer(open) {
        if (!granted.includes("help:viewer")) throw new Error(`ctx.help.registerViewer: ${extId} needs the "help:viewer" permission`);
        if (typeof open !== "function") throw new Error("ctx.help.registerViewer: open must be a function");
        if (reg.#viewer && reg.#viewer.ext !== extId) throw new Error(`ctx.help.registerViewer: ${reg.#viewer.ext} already shows help`);
        const mine = { ext: extId, open };
        reg.#viewer = mine; reg.#emit();
        return { dispose() { if (reg.#viewer === mine) { reg.#viewer = undefined; reg.#emit(); } } };
      },
      onChange(fn) { reg.#subs.add(fn); return { dispose: () => void reg.#subs.delete(fn) }; },
    };
  }
}
