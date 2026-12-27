// Draws the parsed help markdown (markdown.ts) with Preact nodes. Every string goes in as a text node; there is no innerHTML here.
import type { ComponentChildren } from "preact";
import { Icon } from "@nebula/ui";
import type { Block, Inline, Link } from "./markdown";

export interface LinkEnv {
  /** Prefix of the site's address (the base path). */
  base: string;
  go(path: string): void;
  helpHref(topic: string, section?: string): string;
}

const plainClick = (e: MouseEvent) => !(e.metaKey || e.ctrlKey || e.shiftKey || e.button !== 0);

function A({ link, env, children }: { link: Link; env: LinkEnv; children: ComponentChildren }) {
  if (link.kind === "external")
    return <a class="hp-a hp-ext" href={link.href} target="_blank" rel="noopener noreferrer nofollow">{children}<Icon name="external" size={12} /><span class="hp-sr"> (opens in a new tab)</span></a>;
  const path = link.kind === "help" ? env.helpHref(link.topic, link.section) : link.href;
  return <a class="hp-a" href={env.base + path} onClick={(e) => { if (plainClick(e)) { e.preventDefault(); env.go(path); } }}>{children}</a>;
}

export function Inlines({ c, env }: { c: Inline[]; env: LinkEnv }) {
  return <>{c.map((n, i) => n.t === "text" ? n.v : n.t === "code" ? <code key={i}>{n.v}</code> : n.t === "strong" ? <strong key={i}><Inlines c={n.c} env={env} /></strong>
    : n.t === "em" ? <em key={i}><Inlines c={n.c} env={env} /></em> : <A key={i} link={n.link} env={env}><Inlines c={n.c} env={env} /></A>)}</>;
}

export function Blocks({ blocks, env, anchor }: { blocks: Block[]; env: LinkEnv; anchor?: (id: string) => string }) {
  return <>{blocks.map((b, i) => {
    switch (b.t) {
      case "h": {
        const H = (`h${b.level}`) as "h2" | "h3" | "h4";
        return <H key={i} id={"s-" + b.id} data-sec={b.id} tabIndex={-1} class="hp-h"><Inlines c={b.c} env={env} />
          {anchor && b.level === 2 && <a class="hp-perma" href={env.base + anchor(b.id)} aria-label={`Link to this section: ${b.text}`} onClick={(e) => { if (plainClick(e)) { e.preventDefault(); env.go(anchor(b.id)); } }}>#</a>}</H>;
      }
      case "p": return <p key={i}><Inlines c={b.c} env={env} /></p>;
      case "ul": return <ul key={i}>{b.items.map((x, j) => <li key={j}><Inlines c={x} env={env} /></li>)}</ul>;
      case "ol": return <ol key={i}>{b.items.map((x, j) => <li key={j}><Inlines c={x} env={env} /></li>)}</ol>;
      case "quote": return <blockquote key={i}><Inlines c={b.c} env={env} /></blockquote>;
      case "code": return <pre key={i} tabIndex={0} aria-label="Code example"><code>{b.v}</code></pre>;
      case "hr": return <hr key={i} />;
    }
  })}</>;
}
