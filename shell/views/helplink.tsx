// The "Help" link of a shell page (Settings, Extensions): the same contract as extensions/_shared/src/help-link.tsx. It names a topic through
// the help service and draws nothing unless some extension can show that topic, so a workspace without the Help extension has no dead link.
import { useEffect, useState } from "preact/hooks";
import { Button, Icon } from "@nebula/ui";
import type { HelpApi } from "@nebula/sdk";

export function ShellHelpLink({ help, topic, section }: { help?: () => HelpApi | undefined; topic: string; section?: string }) {
  const [, tick] = useState(0);
  const api = help?.();
  useEffect(() => { const d = api?.onChange(() => tick((n) => n + 1)); return () => d?.dispose(); }, [api]);
  if (!api || !api.canOpen(topic)) return null;
  return (
    <Button variant="ghost" data-testid="help-link" data-help-topic={topic} data-help-section={section} aria-label={`Help: ${api.topic(topic)?.title ?? topic}`}
      title="Help: guide for this page" onClick={() => { api.open(topic, section); }}><Icon name="help" size={15} />Help</Button>
  );
}
