// Built-in pages that are not extensions: Home and the branded "not found" screen.
import { Button, EmptyState } from "@nebula/ui";

export { Home, type HomeItem } from "./home";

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
