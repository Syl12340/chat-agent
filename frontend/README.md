# frontend

The default Chat Agent web client is built from React and TypeScript in this
directory. `web/` hosts the compiled entry and shared assets, alongside older
JavaScript and CSS that are still served during the migration.

## Build

```sh
npm ci
npm run build     # esbuild → ../web/dist/
npm run typecheck  # tsc --noEmit
npm run check      # compare web/dist with a fresh build in memory
```

Node is a build-time dependency only. The bundles in `../web/dist/` are
committed and `web/embed.go` embeds them, so a Go build can consume the checked-in
bundles without Node. Release validation needs Node and the locked frontend
dependencies. Both the formal Android build and
`deploy/build-server-release.mjs` verify generated assets before building.
Run `npm run build` and commit `web/dist/` whenever component sources or build
inputs change. `npm run typecheck` is separate; `npm run check` compares output
bytes with a fresh in-memory build and catches a forgotten bundle update.

The current stack is React + TypeScript + esbuild + CSS Modules. Further
migration boundaries and Cordis/slot adoption criteria are in the
[UI plan](../docs/ui-interaction-design-0.7.58.md).

## What is here

- `src/dsh/` — component source copied from DeepSeek Harness at a pinned commit
  (see `THIRD_PARTY_NOTICES.md`). Reuse is limited to components whose import
  chain ends at `react`, `react-dom` and `clsx`; anything reaching Cordis, the
  slot renderer or the session data layer stays upstream.
- `src/model-thinking/` — the composer's model and thinking-level panel.
- `src/chat/` — turn frames, process controls, tool details and reasoning rows.
- `src/entries/` — shared React bundle for model selection and chat views.

## The composer seam

`src/model-thinking/bridge.ts` declares the only interface between React and the
rest of the page. `web/chat-input.js` keeps the model and thinking selection
authoritative — its `<select>` elements still drive submission, remembered
preferences and the vision check — and exposes `modelState`, `applyModelSelection`
and `observeOptions`. The panel reads a snapshot and writes through that path, so
the two views cannot diverge and a failed bundle leaves the native selects in
place.

React owns the DOM inside its host element exclusively. Nothing else may write
into `#model-thinking-host`.

## Chat ownership (0.7.87)

`mountTurn`, `mountTool` and `mountReasoning` accept display props and expose
explicit empty adapter slots. React owns frame/chrome, labels, argument/output
text and turn usage. The host owns Markdown/KaTeX/GenUI inside `flow`, attachments,
copy/voice controls inside `actions`, artifact cards, plugin presentations,
file/search results and image-job controls. Neither renderer writes children
owned by the other. Image-job text updates go through component props.

`flushSync` preserves the existing synchronous history reconciler: references
are ready before ordering, focus and scroll restoration. Mount once per stable
card/tool identity; update props without remounting; dispose when removed or
logged out. The source module projects recorded tool output and keeps revisions
separate. It never fetches remote pages or invokes a model on a UI click.

The shared bundle is now required by chat rendering. Model selector native
controls remain its own fallback, but do not imply the whole app runs without
React. Publish source and generated bundles together with a new service-worker
cache version; no second copy of the React runtime is introduced.
