// Built-in pages that are not extensions: Home and the branded "not found" screen.
import { Button, EmptyState, Icon, Kbd, PageHeader } from "@nebula/ui";

export interface HomeItem { title: string; route: string; icon?: string }

export function Home(p: { items: HomeItem[]; name: string; tenant?: string; navigate(to: string): void }) {
  const mac = /Mac|iPhone|iPad/.test(navigator.platform || "");
  return (
    <div class="nbv" data-view="home">
      <PageHeader title={`Welcome, ${p.name}`} description={p.tenant ? `You are working in the ${p.tenant} workspace.` : "Pick something to work on."} />
      {p.items.length > 0 && !p.items.some((i) => !["/admin", "/me", "/settings"].some((c) => i.route === c || i.route.startsWith(c + "/"))) && (
        <EmptyState icon="puzzle" title="No extension pages yet" description="Nothing is installed that adds pages. An administrator can install and approve extensions under Admin, Extensions." />
      )}
      {p.items.length === 0 ? (
        <EmptyState icon="puzzle" title="Nothing here yet" description="No pages are available. Ask an administrator to install and approve an extension." />
      ) : (
        <ul class="nbv-tiles" aria-label="Pages">
          {p.items.map((i) => (
            <li key={i.route}>
              <a class="nbv-tile" href={i.route} onClick={(e) => { if (e.metaKey || e.ctrlKey || e.shiftKey) return; e.preventDefault(); p.navigate(i.route); }}>
                <span class="nbv-tile-icon"><Icon name={i.icon ?? "layers"} size={18} /></span>
                <span class="nbv-tile-title">{i.title}</span>
                <span class="nbv-sub nbv-mono">{i.route}</span>
              </a>
            </li>
          ))}
        </ul>
      )}
      <p class="nbv-muted nbv-tip"><Icon name="command" size={14} /> Press <Kbd>{mac ? "⌘" : "Ctrl"}</Kbd> <Kbd>K</Kbd> to jump anywhere or run a command.</p>
    </div>
  );
}

// Pages that used to be built in and now come from a required core extension: when the extension is missing, say what to install.
const MOVED: Record<string, string> = { "/admin/datasources": "Install the Datasources extension to manage data sources.", "/settings/datasources": "Install the Datasources extension to manage data sources." };
export function NotFound(p: { path: string; navigate(to: string): void }) {
  if (MOVED[p.path]) {
    return (
      <div class="nbv" data-view="not-found">
        <EmptyState icon="puzzle" title="Datasources extension not installed" description={<span data-testid="extension-missing">{MOVED[p.path]} An administrator can install it from Settings, Extensions.</span>}
          actions={<Button onClick={() => p.navigate("/settings")}>Open Settings</Button>} />
      </div>
    );
  }
  return (
    <div class="nbv" data-view="not-found">
      <EmptyState icon="compass" title="Page not found" description={<>There is nothing at <code>{p.path}</code>. It may have moved, or the extension that provides it is turned off.</>}
        actions={<><Button onClick={() => p.navigate("/")}>Go to Home</Button><Button variant="outline" onClick={() => history.back()}>Go back</Button></>} />
    </div>
  );
}
