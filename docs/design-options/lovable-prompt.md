# Prompt to paste into Lovable (generic; contains no private details)

Build the front end of "Nebula", a modern observability and analytics workspace (a lightweight successor to OpenSearch Dashboards). Use React, TypeScript, Tailwind and shadcn/ui. Mock all data. Light and dark themes through CSS variables only (no hard-coded colours in components).

Layout (desktop first, works down to tablet):
- Left navigation rail that can collapse to icons or hide completely (keyboard shortcut, state remembered).
- Main area that supports a left/right split: two panes with a draggable divider; each pane can be hidden, expanded and resized; double-click the divider to reset.
- Right side panel is an AI agent panel: chat with streaming replies, tool-call cards, approval prompts for risky actions, context chips (current page, selected data source); it can be maximized to full width and restored.
- Top bar: workspace/tenant switcher, data source selector, command palette (Ctrl/Cmd+K), theme switcher, user menu.

Screens: Sign in (local and single sign-on buttons); Home; Explorer (query editor with PPL and SQL tabs, field list on the left, histogram and results table on the right); Metrics (PromQL editor, time range, line charts with legend); Traces (trace list, waterfall of spans, span detail); Dashboards (grid of panels); Data sources (list, add with per-type form, test connection); Extensions store (cards, install, enable, permissions dialog); Settings.

Requirements: every interactive element has a stable data-testid and an ARIA label; all actions go through a central command list (id, label, handler) so they can be automated; keep components small and themeable; no inline styles; accessible contrast (WCAG AA).
