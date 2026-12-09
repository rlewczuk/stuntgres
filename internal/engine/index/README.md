# internal/engine/index

Index records, immutable keys/roots, binding, enforcement, publish transport,
DDL decisions and dump presentation below core. Statement orchestration belongs
to `indexcmds`; core owns stages, waits, storage and final installation.

## What it owns

Typed index method/class/family selection and key programs; COW physical roots;
logical system catalog index roots and cells (`CatalogRoot`, `CatalogCell`);
private row/version membership; unique/exclusion probes and accepted candidates;
constraint timing/events; snapshot/remint transport and logical verification.
Physical representations are method-owned, not interchangeable by shape.

## The DDL host

`Host` embeds `ddl.Host` and supplies removal, diagnostics, current catalog and
staging. `KeyHost` is the narrower binding seam; other focused hosts separate
prepare, build and maintenance needs. Locked metadata decisions never wait or
publish; orchestration runs expression/provider work outside the engine mutex
and readmits exact captured predecessors afterwards.

## The write host

`WriteHost` exposes bounded engine-owned capture/acceptance windows and unlocked
claim/wait capabilities. Captures return write authority with the same paired
catalog view; no per-row authority adapter is retained. Pure decisions consume
captured values and accepted versions, not a live mutable engine root.

## State slots and registries

Wait/exclusion registries are runtime-owned. Journal, stage and scope slots carry
private roots, constraint modes/events and savepoint snapshots. Their owners
recover slots through checked helpers; mutable slot state clones before writes.
PREPARE transfers the same roots/events rather than replaying them.

## Invariants

- Roots and produced key backing are immutable. Predicate qualification precedes
  key evaluation, and row/index installation shares the Finish/commit frontier.
  Failed batches, waits, builds or the publish step preserve predecessors.
- Class identity requires actual catalog method/family/member authority, not a
  physical method enum or structural equality. Installed support routines retain
  their declaration and current validation.
- Membership, positions and dirty probes refer to exact RowID/VersionID and
  storage provenance. Equal payloads or row numbers do not establish ancestry.
- Definition changes, metadata-only transport, produced-key reuse and
  rebuild intent are separate. Transport never silently reevaluates prior writes
  or erases construction history/debt.
- Constraint events record actual potential conflicts; transient modes/events
  are transaction state, never serialized catalog defaults.
- Partitioned roots own metadata; physical leaf providers enforce entries.
  Coverage/adoption preserves constraint/backing identity.
- Summary/bitmap candidates are conservative and require ordinary SQL recheck.
  Unsupported optimization evidence falls back rather than proving absence.
- Independent remint assigns destination identities from captured tuples;
  source allocation order and equal values are not replacement authority.
- `CatalogRoot` and `CatalogCell.Rows` are immutable and generation-bound
  (`root.Generation == cell.Generation`); entries index row ordinals in the
  owning cell. `CatalogCell` builds declared roots lazily off-lock with
  context-aware single-flight coordination and publishes them atomically via
  `atomic.Pointer`; build errors are never stored. `CatalogCell.mu` is a leaf
  mutex protecting only flight registration and is never held while building,
  comparing or waiting, nor acquired under `Engine.Mu`. Non-leading OID
  columns use per-cell sorted position lists and never override a column that
  leads a declared index.

## What stays in the engine

Index statement phases, transaction/ticket lifetime, live admission and authority,
the row publish step, provider callbacks and final catalog/storage fences. This
package owns no engine mutex or alternate publish path.

## Testing

Pure binding/root/probe/transport units live here; engine fixtures in `enginetests`
and core cover accepted roots and journal/publish lifetime. `indexcmds` tests
cover utility orchestration; public SQL belongs to reference index packages.
