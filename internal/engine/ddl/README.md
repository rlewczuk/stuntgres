# internal/engine/ddl

Shared locked catalog-staging contract: authority, stage, allocator and host
capabilities used by feature decisions. The package sits below statement families
and never owns an Engine, statement scope, mutex or publication.

## What it owns

- `Authority` is an opaque per-call value combining `access.Environment` with a
  marker. Host operations return changed authority by value; handlers retain no
  engine-side authorization implementation.
- `Stage` embeds `CommandRecorder` and accepts private Create/Replace/Remove
  changes. Complete validation and atomic publication belong to its engine
  owner.
- `Allocator` supplies object identity and revision in the accepted operation's
  defined order. `TypeStaging` handles associated types and creation bookkeeping.
- `Host` supplies captured views, namespace/name/type/routine resolution, stage
  access and diagnostics. Feature hosts embed it and declare only additional
  family capabilities, not another authority protocol.
- `capability.go` declares the capabilities: narrow groups of Host methods that more than one decision package needs (`AuthorityAccess`, `StageAccess`, `ObservedDependencies`, `RelationResolver` and eleven more). `Host` embeds five of them; a narrower Host embeds only the ones its package calls.
- Shared helpers pair checks with the authority's own environment, retain actual
  object references, and attach command annotations through the stage's
  `CommandRecorder` without granting publication authority.

## Lock rule

Every Host method runs with caller-owned `Engine.Mu` held. None acquires/releases
it or waits on the lock manager. Callbacks, expression work and external I/O
must return to an unlocked orchestration boundary.

## Who embeds it

Routine, type, extension, index, table and schema feature hosts reuse this seam.
Core supplies `DDLHost`; families build their adapters over `{E, Op, CatalogStage}`.
Adding a feature host extends only the capability it genuinely needs.

## Host rules

- A method that nothing calls through an interface is not declared in it; its
  implementation is deleted when it has no other caller.
- Each interface method has one production implementation. When a second family
  needs it, both use the lowest family host they can import (`tablecmds.TableHost`
  for anything a table, index, partition, FDW, type or view decision needs).
- A method is declared in one interface, and an interface does not restate a method of an interface it embeds. When a second Host needs a method, the method moves into a capability that both embed: in `ddl/capability.go` when the two packages do not import each other, otherwise in the lower of the two packages (`routine.FunctionSelector`, `index.MethodInitializer`, `view.TemporaryOwnership`, `table.DropPass`).
- A capability is shared only by interfaces that mean the same method of the same engine value. A stage method and a host method with one name (`StageRead`), or a drop-pass method and a host or stage method (`Context`, `Remove`), are different methods and stay in their own interfaces.
- A Host embeds another package's Host only when its package passes the host to
  that package. `ddl.Host` is the shared base and may always be embedded.
- Lower packages see no concrete core type: a catalog stage is a `ddl.Stage` (or a
  narrower stage interface), an authority is a `ddl.Authority`.
- A function takes the narrowest interface that has the methods it needs: a capability or `ddl.Host` before a family Host. `seamcensus -mode narrow` lists the parameters that could be narrower.

## What stays in the engine

Core owns authority capture, stage begin/discard, lock windows and publication;
`schemacmds` and other statement families own utility dispatch and orchestration.
Stagers never start a second transaction or publish roots themselves.

## Testing

Pure host/helper units use small paired catalog/role fixtures without an engine.
Composed family tests cover actual staging/publication. Public SQL belongs to
reference packages under [docs/TESTING.md](../../../docs/TESTING.md).
