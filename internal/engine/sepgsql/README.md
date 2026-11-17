# internal/engine/sepgsql

Immutable, explicitly simulated SELinux policy values. The package performs no
host I/O, reads no kernel policy and confers no catalog or SQL-role authority.
It imports only the standard library; `access`, `catalog`, `session`, `core`,
`control`, the role and table families and the root driver import it.

## Contract

- `SimulationConfig` supplies a `Policy`, installation/permissive/audit controls,
  and the audit callback.
- `Compile(config)` validates and snapshots configuration into an immutable
  `*Runtime`. Compiled policy reads need no runtime lock; accessors never lend
  mutable policy storage. Callback closure state is not made immutable or
  synchronized.
- `Runtime.Decide` answers one access check and returns the audit event to
  deliver, if any. Denied bits are retained even when a permissive context
  permits the operation.
- `Runtime.Deliver` synchronously invokes the audit callback on a private copy
  of the event. Callers must release request/runtime locks and leases before
  delivery; Deliver does not enforce release. Handlers must not synchronously
  reenter the same physical connection.
- `CreateContext`, `TrustedContext`, `InitialLabel` and `Translate` are pure
  lookups over the compiled policy. `InitialLabel` has no implicit fallback: an
  absent match and an explicit unlabeled association differ.
- `ClassNumber` returns a class’s numeric identifier; `Permission` maps a
  class/permission pair to a `Mask` bit; `Names` returns the permission names
  selected by a mask.

Catalog labels belong to `catalog`, session subjects to `session`; `access` and
`core` own enforcement and runtime integration.

## Testing

Pure policy units (`TestSepgsqlSimulation…`):

```sh
go test -count=1 -run '^TestSepgsqlSimulation' ./internal/engine/sepgsql/
```
