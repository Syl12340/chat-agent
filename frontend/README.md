# frontend

React components for the chat-agent web client. `web/` stays hand-written
JavaScript; only components that are genuinely declarative live here.

## Build

```sh
npm install
npm run build     # esbuild → ../web/dist/
npm run typecheck  # tsc --noEmit
npm run check      # fail if web/dist is missing or older than src/
```

Node is a build-time dependency only. The bundles in `../web/dist/` are
committed and `web/embed.go` embeds them, so building and deploying chat-agent
needs nothing but Go. Run `npm run build` and commit `web/dist/` whenever you
change anything under `src/`; `npm run check` is what catches a forgotten build
before it ships an older UI than its source.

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
