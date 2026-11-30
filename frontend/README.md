# frontend

React components for the chat-agent web client. `web/` stays hand-written
JavaScript; only components that are genuinely declarative live here.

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
dependencies: the formal Android build script already runs `npm run check`;
automating the same check in the server release entry point is still planned.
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
- `src/entries/` — one bundle entry per mounted region of the page.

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
