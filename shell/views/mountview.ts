// Mount a Preact view into a shadow root with the kit's styles plus the views' own small stylesheet.
import "../kit/private"; // first: seals the shell's private Preact
import { mount } from "@nebula/ui";
import type { ComponentChildren } from "preact";
import { VIEWS_CSS } from "./kit";

export function mountView(root: ShadowRoot, vnode: ComponentChildren): { dispose(): void } {
  const style = document.createElement("style");
  style.textContent = VIEWS_CSS;
  const host = document.createElement("div");
  root.append(style, host);
  const un = mount(root, host, vnode);
  return { dispose() { un(); host.remove(); style.remove(); } };
}
