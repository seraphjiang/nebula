// Additive primitives: icons, feedback, page and app chrome. Everything is plain Preact + the classes in styles.css.
import type { ComponentChildren, JSX } from "preact";
import { useId } from "preact/hooks";
import { ICONS, type IconName } from "./icons.js";

const cx = (...c: (string | false | null | undefined)[]) => c.filter(Boolean).join(" ");

/** Inline SVG icon from the built-in set (see icons.ts). Decorative unless `label` is given. */
export function Icon(p: { name: IconName | string; size?: number; label?: string; class?: string }) {
  const paths = (ICONS[p.name as IconName] ?? ICONS.grid).split("|");
  const s = p.size ?? 16;
  return (
    <svg class={cx("nb-icon", p.class)} viewBox="0 0 24 24" width={s} height={s} fill="none" stroke="currentColor" stroke-width="1.75" stroke-linecap="round" stroke-linejoin="round"
      aria-hidden={p.label ? undefined : "true"} role={p.label ? "img" : undefined} aria-label={p.label} focusable="false">
      {paths.map((d) => <path key={d} d={d} />)}
    </svg>
  );
}

export function Spinner(p: { label?: string; size?: number }) {
  return <span class="nb-spinner" role="status" aria-label={p.label ?? "Loading"} style={p.size ? { width: `${p.size}px`, height: `${p.size}px` } : undefined} />;
}

/** Placeholder block while content loads. `lines` stacks several; widths vary so it reads as text. */
export function Skeleton(p: { width?: string; height?: string; lines?: number; class?: string }) {
  const n = p.lines ?? 1;
  return (
    <div aria-hidden="true" class={p.class} style={n > 1 ? "display:grid;gap:10px" : undefined}>
      {Array.from({ length: n }, (_, i) => <span key={i} class="nb-skeleton" style={{ width: p.width ?? (n > 1 && i === n - 1 ? "60%" : "100%"), height: p.height }} />)}
    </div>
  );
}

const ALERT_ICON = { info: "info", success: "check-circle", warning: "alert-triangle", danger: "alert-circle" } as const;
export function Alert(p: { tone?: "info" | "success" | "warning" | "danger"; title?: ComponentChildren; children?: ComponentChildren; actions?: ComponentChildren; class?: string }) {
  const tone = p.tone ?? "info";
  return (
    <div class={cx("nb-alert", `nb-alert-${tone}`, p.class)} role={tone === "danger" || tone === "warning" ? "alert" : "status"}>
      <Icon name={ALERT_ICON[tone]} size={18} />
      <div class="nb-alert-body">{p.title && <strong class="nb-alert-title">{p.title}</strong>}{p.children}</div>
      {p.actions}
    </div>
  );
}

export function Kbd(p: { children?: ComponentChildren }) { return <kbd class="nb-kbd">{p.children}</kbd>; }

export function Avatar(p: { name: string; size?: "sm" | "md" | "lg" }) {
  const parts = p.name.trim().split(/[\s._@-]+/).filter(Boolean);
  const initials = ((parts[0]?.[0] ?? "?") + (parts.length > 1 ? parts[parts.length - 1][0] : "")).toUpperCase();
  return <span class={cx("nb-avatar", p.size && p.size !== "md" && `nb-avatar-${p.size}`)} role="img" aria-label={p.name} title={p.name}>{initials}</span>;
}

export function Switch(p: Omit<JSX.HTMLAttributes<HTMLInputElement>, "label"> & { label: string }) {
  const { label, class: c, id, ...rest } = p;
  const uid = useId();
  return (
    <label class={cx("nb-switch-row", c as string)} for={id ?? uid}>
      <input id={id ?? uid} type="checkbox" role="switch" class="nb-switch" {...rest} />
      <span>{label}</span>
    </label>
  );
}

type ChoiceProps = Omit<JSX.HTMLAttributes<HTMLInputElement>, "label" | "type"> & { label: ComponentChildren; /** one quiet line under the label */ description?: ComponentChildren };
function Choice(p: ChoiceProps & { kind: "checkbox" | "radio" }) {
  const { label, description, kind, class: c, id, ...rest } = p;
  const uid = useId(), iid = id ?? uid;
  return (
    <label class={cx("nb-choice", rest.disabled && "nb-choice-off", c as string)} for={iid}>
      <input id={iid} type={kind} class={kind === "radio" ? "nb-radio" : "nb-checkbox"} aria-describedby={description ? `${iid}-d` : undefined} {...rest} />
      <span class="nb-choice-text"><span class="nb-choice-label">{label}</span>{description && <span id={`${iid}-d`} class="nb-choice-desc">{description}</span>}</span>
    </label>
  );
}
/** A checkbox drawn by the kit (never the browser's), with a label and an optional one-line description. Same props as a native input. */
export function Checkbox(p: ChoiceProps) { return <Choice {...p} kind="checkbox" />; }
/** A radio button drawn by the kit. Give the options of one group the same `name`. */
export function Radio(p: ChoiceProps) { return <Choice {...p} kind="radio" />; }

export interface Crumb { label: string; href?: string; onClick?: () => void }
export function Breadcrumbs(p: { items: Crumb[] }) {
  return (
    <nav class="nb-crumbs" aria-label="Breadcrumb">
      <ol>
        {p.items.map((c, i) => {
          // the last crumb is the current page, unless it has somewhere to go: then it is the way back (a detail page whose title is the H1 lists only its parent)
          const last = i === p.items.length - 1 && !c.href && !c.onClick;
          return (
            <li key={i}>
              {last ? <span aria-current="page">{c.label}</span> : <a href={c.href ?? "#"} onClick={c.onClick && ((e) => { e.preventDefault(); c.onClick!(); })}>{c.label}</a>}
              {i < p.items.length - 1 && <Icon name="chevron-right" size={14} />}
            </li>
          );
        })}
      </ol>
    </nav>
  );
}

export function PageHeader(p: { title: string; description?: ComponentChildren; actions?: ComponentChildren; breadcrumbs?: Crumb[] }) {
  return (
    <header class="nb-page-head">
      <div>
        {p.breadcrumbs && <Breadcrumbs items={p.breadcrumbs} />}
        <h1 class="nb-page-title">{p.title}</h1>
        {p.description && <p class="nb-page-desc">{p.description}</p>}
      </div>
      {p.actions && <div class="nb-page-actions">{p.actions}</div>}
    </header>
  );
}

export function EmptyState(p: { title: string; description?: ComponentChildren; icon?: IconName | string; tone?: "neutral" | "danger"; actions?: ComponentChildren; class?: string }) {
  return (
    <div class={cx("nb-empty", p.tone === "danger" && "nb-empty-danger", p.class)}>
      <span class="nb-empty-icon"><Icon name={p.icon ?? "inbox"} size={22} /></span>
      <h2 class="nb-empty-title">{p.title}</h2>
      {p.description && <p class="nb-empty-desc">{p.description}</p>}
      {p.actions && <div class="nb-empty-actions">{p.actions}</div>}
    </div>
  );
}

/** X39: a row of `StatCard`s that share one tile size (width and height from the density tokens), wrapping on a grid. */
export function StatTiles(p: { children?: ComponentChildren; label?: string }) {
  return <div class="nb-tiles" role="group" aria-label={p.label ?? "Key numbers"}>{p.children}</div>;
}

/** Headline number with a label and an optional change line. Numbers use tabular figures. */
export function StatCard(p: { label: string; value: ComponentChildren; delta?: string; deltaTone?: "success" | "danger" | "neutral"; hint?: string }) {
  return (
    <div class="nb-stat">
      <div class="nb-stat-label">{p.label}</div>
      <div class="nb-stat-value">{p.value}</div>
      {p.delta && <div class="nb-stat-delta" data-tone={p.deltaTone ?? "neutral"}>{p.delta}</div>}
      {p.hint && <div class="nb-hint">{p.hint}</div>}
    </div>
  );
}

export function Toolbar(p: { label?: string; children?: ComponentChildren; class?: string }) {
  return <div class={cx("nb-toolbar", p.class)} role="toolbar" aria-label={p.label}>{p.children}</div>;
}
export const ToolbarSeparator = () => <span class="nb-toolbar-sep" role="separator" aria-orientation="vertical" />;

export function BrandMark(p: { size?: number }) {
  const s = p.size ?? 26;
  return <span class="nb-brand-mark" style={{ width: `${s}px`, height: `${s}px` }} aria-hidden="true"><svg viewBox="0 0 24 24" width={s * 0.62} height={s * 0.62} fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round"><circle cx="12" cy="12" r="3.2" fill="currentColor" stroke="none" /><ellipse cx="12" cy="12" rx="9" ry="4" transform="rotate(-30 12 12)" /></svg></span>;
}

export interface NavEntry { id: string; label: string; href?: string; icon?: IconName | string; current?: boolean; onClick?: () => void }
/** Left navigation. Items are links; mark one `current`. */
export function Sidebar(p: { brand?: ComponentChildren; sections: { label?: string; items: NavEntry[] }[]; footer?: ComponentChildren; label?: string }) {
  return (
    <nav class="nb-sidebar nb-nav" aria-label={p.label ?? "Main"}>
      <h1 class="nb-brand"><BrandMark />{p.brand ?? "Nebula"}</h1>
      {p.sections.map((s, i) => (
        <div key={i}>
          {s.label && <div class="nb-nav-label">{s.label}</div>}
          <div class="nb-nav-list">
            {s.items.map((n) => (
              <a key={n.id} class="nb-nav-item" href={n.href ?? "#"} aria-current={n.current ? "page" : undefined} onClick={n.onClick && ((e) => { e.preventDefault(); n.onClick!(); })}>
                <Icon name={n.icon ?? "grid"} size={17} /><span>{n.label}</span>
              </a>
            ))}
          </div>
        </div>
      ))}
      {p.footer && <div class="nb-sidebar-foot">{p.footer}</div>}
    </nav>
  );
}

export function TopBar(p: { children?: ComponentChildren }) { return <header class="nb-topbar">{p.children}</header>; }

/** Page frame: sidebar, top bar, scrolling main. On narrow screens the sidebar becomes a drawer (`navOpen`). */
export function AppShell(p: { sidebar: ComponentChildren; topbar?: ComponentChildren; navOpen?: boolean; onCloseNav?: () => void; children?: ComponentChildren }) {
  return (
    <div class="nb-app" data-nav-open={p.navOpen ? "true" : undefined}>
      {p.sidebar}
      <div class="nb-scrim" onClick={p.onCloseNav} />
      <div class="nb-app-main">
        {p.topbar}
        <main class="nb-main">{p.children}</main>
      </div>
    </div>
  );
}
