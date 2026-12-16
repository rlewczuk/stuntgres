# internal/engine/restore

Native Restore orchestration. This package owns `Replay`, the `Origin` trust
type, `restoreRun`, `restoreHost` and the ordered hook table that replay a native
Dump script into one checked catalog replacement.

## Imports

`restore` imports [`control`](../control/README.md), [`core`](../core/README.md)
and lower and family packages. It never imports the root engine package
(`stuntgres/internal/engine`). The root imports `restore` for `Reset`, `Restore`
and cluster replay, so the dependency stays one-way.

## Replay and Origin

`Replay(ctx, target, stage, src, origin, authority)` runs one native Restore:
it builds the `restoreRun` bound to `stage` and drives `control.Restore` with
`restoreHost` and `restoreHooks`. One `Replay` owns one run and one isolated
stage; neither is shared across calls.

`Origin` names how replay authority was established: `TrustedEngine`,
`DetachedPublic` or `TrustedCluster`. `Origin.Validate` checks the matching
`ControlSepgsqlAuthority`, and publication validates the origin again before
replacing the destination catalog. An unknown origin fails with
`stuntgres: invalid native control trust origin`.

A hook's table position fixes its order within a phase. Replay repairs operate on
the private stage and remain subject to ordinary identity, owner, dependency and
publish fences. Names and metadata comments alone grant no replay authority.

Registered executable prerequisites select authentic destination tokens by
logical registration identity and version; callbacks and physical session
resources are not serialized or reconstructed by replay.

## Testing

Package tests cover the restore hook table and admission; external tests use
`export_test.go` to drive composed-engine replay without an import cycle. Root
tests cover Dump's capture window, controls and constructor composition. See
[docs/TESTING.md](../../../docs/TESTING.md) for placement.
