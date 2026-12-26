// Mounts a Preact app into the shadow root the shell hands to a route. The UI kit stylesheet is adopted into
// that root only; the extension's own stylesheet comes from the manifest. Theme changes re-render in place.
import { render, type ComponentChildren } from "preact";
import { Root, adoptStyles } from "@nebula/ui";
import type { Disposable, MountProps } from "@nebula/sdk";

export function mountApp(props: MountProps, view: () => ComponentChildren): Disposable {
  const host = document.createElement("div");
  host.className = "ext-app";
  props.root.append(host);
  const release = adoptStyles(props.root);
  const draw = (mode: "light" | "dark") => render(<Root theme={mode}>{view()}</Root>, host);
  draw(props.theme.mode);
  const sub = props.theme.subscribe(draw);
  return { dispose() { sub.dispose(); render(null, host); release(); host.remove(); } };
}
