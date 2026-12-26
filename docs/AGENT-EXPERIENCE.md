# Agent experience

The right-hand sidebar is the agent sidebar. The core experience ships in the shell; features plug in through versioned extension points in `@nebula/sdk` (`AGENT_API_VERSION = 1`).

## Core (shell/agent)

| Part | What it does |
|---|---|
| Sidebar | Opens, closes, resizes (320 px up to 70% of the window), maximizes next to the navigation and restores. Width and maximized state persist per user. Commands: `agent.panel.open`, `agent.panel.close`, `agent.panel.maximize`, `agent.panel.restore` (the older `agent.open` and `agent.close` stay as aliases), `layout.pane.toggle|resize|reset` with `pane: "agent"`. Separator: drag, arrow keys (Shift = 4x), Home, End, Enter (maximize), double-click (reset). |
| Conversation | Streaming, tool-call cards, approval cards with diffs, reconnect and resume, stop, retry (shown with an error), new chat, usage line after each run. History lives in the server session. |
| Context chips | The route, the selected datasource and each context provider (extension and id) that is sent with the next message. The person sees what the agent is told. Page state for scripts is separate: `window.nebula.page.describe()`. |
| Slash commands | `/new`, `/max`, `/help` plus extension commands. Core names win; two extensions with the same name are reached as `/<extensionId>.<name>`. Slash commands never reach the model; an unknown `/word` is sent to it as an ordinary message. |
| Palette | Lists extension views ("Agent view: ...") and extension slash commands. |

## Extension points

Every registration needs (1) the permission `agent:contribute` in `permissions`, and (2) a matching entry in `contributes.agent.<kind>` of the manifest. Anything else throws and is recorded as `denied` in `registry.audit` (and on the bus topic `core.agent.audit`). Audit entries hold kind, name, event (`registered`, `denied`, `ran`, `failed`) and an error text, never inputs or outputs. Check `ctx.agent.apiVersion` first; older hosts lack these methods.

| Call | Manifest key | Behaviour |
|---|---|---|
| `registerTool({name, description, inputSchema, readOnly?, handler})` | `tools` | Appears to the model as the frontend action `<extensionId>.<name>`. Input is validated against `inputSchema`; `readOnly: true` runs on its own, anything else waits for the person's click every time. Same allowlist as all frontend actions. |
| `registerContextProvider({id, description, provide})` | `contextProviders` | Called synchronously at send time. Output is keyed `<extensionId>:<id>`, cut at 1000 characters, a throwing provider is replaced by a marker. Treated as untrusted data by the gateway. |
| `registerRenderer({id, description, propsSchema, mount})` | `renderers` | The model emits the component `ext:<extensionId>.<id>`; props are validated, then `mount` runs in its own shadow root (chart, trace, frame views). |
| `registerSlashCommand({name, description, run})` | `slashCommands` | `run(args, {ask})` may return a string shown to the person, or call `ask(prompt)` to send a prompt. |
| `registerSidePanelView({id, title, mount})` | `views` | A view in the sidebar below the conversation, own shadow root; opened from the palette or `core.open_panel`. |

## Isolation

- Registrations are namespaced by extension id; one extension cannot replace another's tool, provider or view.
- Nothing on `ctx` reads the registry: an extension cannot see another extension's context output. Only the shell calls `provide()`.
- Views and renderers mount in their own shadow roots; the sidebar itself lives in a separate shadow root that extension DOM cannot reach.
- Destructive tools follow the automation rules: confirmation by a person, no secrets in inputs shown (inputs are not audited), requests carry `X-Nebula-Source`.

## Reference use

`extensions/agent-sample` registers one of each point (a read-only `word_count` tool, a `sample_state` provider, a `counter` renderer, `/count`, a notes view). Explorer, Metrics and Trace extensions add their query tools and chart/trace renderers the same way once they exist (M8); until then they use the earlier `registerAction` and `registerComponent`, which still work.

## Tests

- `tests/unit/agent-extension.test.mjs`: gating (with mutation proof), audit, a scripted model that finds the tool in the context and completes the task through the rendered block, renderer validation, approval of non-read-only tools, isolation, slash commands.
- `tests/ui/layout.spec.mjs`: sidebar resize, maximize, restore, persistence, commands, chips and slash commands in the real page.
