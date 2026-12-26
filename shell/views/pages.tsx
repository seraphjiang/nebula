// Built-in pages that are not extensions: Home and the branded "not found" screen.
import { Button, EmptyState } from "@nebula/ui";

export { Home, type HomeItem } from "./home";

export function NotFound(p: { path: string; navigate(to: string): void }) {
  return (
    <div class="nbv" data-view="not-found">
      <EmptyState icon="compass" title="Page not found" description={<>There is nothing at <code>{p.path}</code>. It may have moved, or the extension that provides it is turned off.</>}
        actions={<><Button onClick={() => p.navigate("/")}>Go to Home</Button><Button variant="outline" onClick={() => history.back()}>Go back</Button></>} />
    </div>
  );
}
