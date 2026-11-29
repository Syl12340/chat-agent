// Package webscript is the versioned page-script environment: one call can open,
// read, locate, follow and export across several pages, and the next call keeps
// the page identities and whatever JSON state the model wrote down.
//
// # Why a declarative plan instead of a JavaScript engine
//
// The design document calls for a guest running a model-written script. The
// alternative considered was embedding github.com/dop251/goja, which is a pure-Go
// ECMAScript engine and the closest Go equivalent of the quickjs-emscripten
// package named in the external notes. It was not taken, for three reasons that
// are about this host rather than about taste:
//
//   - Dependencies. This project keeps four module requirements (coder/websocket
//     and golang.org/x/*) for a reason. goja publishes no semantic versions, so it
//     would be pinned to a pseudo-version, and it pulls dlclark/regexp2,
//     go-sourcemap/sourcemap and google/pprof into the build for a capability that
//     is not yet needed.
//   - Safety. A goja realm cannot bound its own heap. A model-written loop or a
//     large array allocation becomes a denial of service against the server that
//     also holds every other conversation. Bounding it properly means a separate
//     process with its own rlimits, which is the guest/broker work this task
//     deliberately leaves to the isolation investigation.
//   - The requirement is orchestration, not arbitrary computation. What the model
//     actually needs is "open this, take those links, read that table, export the
//     rows in one call", with budgets and structured failure. A closed step
//     vocabulary delivers that with no execution surface at all: every step maps to
//     one host action that already has an outbound policy, a size bound and a
//     failure taxonomy.
//
// So the program a model writes here is data, not code: an ordered list of steps
// over the injected objects web, page, locator, data, artifacts and workspace. The
// seam for a real guest is kept honest rather than sketched: Source is the
// interface the static HTTP backend implements (see webtools.Client), and a future
// browser or guest backend has to answer the same Open/Search calls and return the
// same webtools.Failure values and Source records. Backend selection is the
// `target` argument, and an unimplemented backend fails closed with
// BROWSER_UNAVAILABLE instead of pretending to browse.
//
// # What survives a call
//
// Page identity and revisions live in Runtime, which is process-lifetime and
// keyed by conversation, so a page opened in one call can be named in the next.
// Nothing else survives: in particular the aliases a plan uses (`as`/`from`) are
// local to one call, and no JavaScript variable, promise or closure is restored.
// State that must cross calls is the explicit `state` JSON the caller passes in
// and gets back, with a digest so a reader can tell whether it changed.
package webscript
