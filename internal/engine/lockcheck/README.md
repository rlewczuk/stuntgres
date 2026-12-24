# internal/engine/lockcheck

The tests that verify the `Engine.Mu` lock contract of every function under
`internal/engine`, and that no code changes a published storage map in place.
The package has no production code and nothing imports it.
Its tests read the engine's Go sources with `go/parser` and `go/types` and import
the standard library only.

## Contract

A function's name declares what it does with `Engine.Mu`: `…Locked`,
`…AndUnlock`, `…Relock`, `…AndLock`, or no suffix. The definitions are under
*lock contract* in [docs/GLOSSARY.md](../../../docs/GLOSSARY.md) and under
"Lock order" in [core/README.md](../core/README.md#lock-order).
`TestEngineMuContract` interprets each function body path by path, takes the
contract of every function it calls from that function's name, and fails on a
function whose body does not keep the contract its own name declares.

The `legacy` table (`legacy_test.go`) lists the functions whose name does not
yet declare their contract. It may only shrink: renaming or converting a
function deletes its entry. A new function that releases a lock it was entered
with gets the suffix, never a table entry.

## Published maps

`TestPublishedMapsAreNotChangedInPlace` enforces the map rule of
[storage](../storage/README.md#invariants). It fails on an assignment to a map
field of `storage.Store` outside `storage/state_write.go`, and on a write to a
map that may come from such a field. It follows maps through variables,
parameters, results, struct fields and interface methods, without order or
calling context, and prints the path. It has no table of exceptions: write to a
map that was made in the same place (`make`, `maps.Clone`), and use a new
variable for it instead of one that also holds the captured map.

It also fails on a write to a map after its installation: after the map was given
to a `Replace…Locked` setter, or to a parameter or a field of a struct literal
that reaches one. The write must stand later in the same function and name the
same variable or field. Not seen are a write in another function, a write through
an alias, a write in a loop that installs further down, and a write after an
installation by a plain assignment to a struct field.

It does not see writes through `reflect` or generic helpers.

## Testing

Run after renaming, moving or splitting any function that takes, releases or
requires `Engine.Mu`, or code that builds or installs storage maps:

```sh
go test -count=1 ./internal/engine/lockcheck/
```
