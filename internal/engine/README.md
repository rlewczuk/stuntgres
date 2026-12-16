# internal/engine

The root is the composition layer: engine constructors, family statement dispatch,
the engine factory, and `Reset`, `Dump` and `Restore`. Runtime state, admission,
the publish step and transaction lifecycle belong to [`core`](core/README.md).
Statement families own their `*cmds` executors and hosts; lower packages own the
decisions those executors orchestrate.

No production package imports the root except the driver, the wire server
`pgserver` and the libspq client `bindings/libspq/spq`. These adapters use only its
constructors and controls and name core types for everything else. Tests compose engines here and use
[`enginetest`](enginetest/README.md).

## Composition

`newEngine` seeds state with `core.NewEngine`, installs `Engine.Statements` with
`familyStatements`, and sets `Engine.Factory` to a constructor retaining immutable
`core.Startup`. `familyStatements` maps each statement type to one family entry
and decides nothing itself. Feature-owned catalog providers register before builtin namespace
descriptors. The factory supplies template seeds and isolated Restore stages.

`Reset(ctx, e)`, `Dump(ctx, e, dst)` and `Restore(ctx, e, src)` are composition
functions over `*core.Engine`. Reset and Restore publish through core's catalog
replacement API, not a separate publish path. Native Restore lives in
[`restore`](restore/README.md).

## Hosts

Family hosts live with their executors. Core supplies their common `DDLHost`;
[`restore`](restore/README.md) keeps `restoreHost`, which implements `control.Host`.

## Testing

Root tests cover constructor composition and controls.
Runtime tests live in core, family tests beside `*cmds` executors, and lower-package
engine fixtures in their owner's `enginetests`. See
[docs/TESTING.md](../../docs/TESTING.md) for placement.
