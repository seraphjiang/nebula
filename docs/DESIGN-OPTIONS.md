# Design options

Goal: pick the best look and feel without touching logic. The theme layer (docs/THEMING.md) and the command registry (docs/AUTOMATION.md) make visuals swappable, so options are compared on the same screens.

## Options
| id | option | how | status |
|---|---|---|---|
| A | In-house design pass (current) | @nebula/ui tokens + shell.css, docs/DESIGN.md | shipped |
| B | Lovable | generate screens from docs/design-options/lovable-prompt.md, export to a GitHub repo or zip, port the look (not the framework) | waiting for the export |
| C | Grafana/Backstage-style dense console | tokens-only variant as a second theme | not started |

## How an option is ported
Lovable emits React + Tailwind + shadcn. Nebula runs Preact with @nebula/ui and closed shadow roots, so we do not import React into the core. We take the design: colour and spacing tokens, typography, component anatomy and screenshots, and map them to a theme file in `shell/theme/` and to @nebula/ui components. Layout components (nav rail, split panes, agent sidebar) are shared across options.

## Scoring (1-5 each, filled in after the screens exist)
look and polish, information density, accessibility (axe, contrast), bundle size, theming effort, dark mode quality, mobile/tablet behaviour, fit for automation (testids, commands).

## Results
Pending. Screenshots go in docs/design-options/<id>/.
