// The contextual "Help" link of a page (X30.2). It goes through ctx.help (the contributes.help point): it names a topic and a section, never an
// address or an extension, and draws nothing unless some installed extension can show that topic.
import { useEffect, useState } from "preact/hooks";
import { Icon } from "@nebula/ui";
import type { HelpApi } from "@nebula/sdk";

let api: HelpApi | undefined;
/** Called once from the extension's activate(): `useHelp(ctx.help)`. */
export const useHelp = (h: HelpApi | undefined) => { api = h; };

export function HelpLink({ topic, section, label = "Help" }: { topic: string; section?: string; label?: string }) {
  const [, tick] = useState(0);
  useEffect(() => { const d = api?.onChange(() => tick((n) => n + 1)); return () => d?.dispose(); }, []);
  if (!api || !api.canOpen(topic)) return null;
  return (
    <button type="button" class="hlp-link" data-testid="help-link" data-help-topic={topic} data-help-section={section}
      aria-label={`${label}: ${api.topic(topic)?.title ?? topic}`} title={`${label}: guide and quick tour`} onClick={() => { api?.open(topic, section); }}>
      <Icon name="help" size={15} /><span>{label}</span>
    </button>
  );
}
