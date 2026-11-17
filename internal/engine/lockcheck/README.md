# internal/engine/lockcheck

The test that verifies the `Engine.Mu` lock contract of every function under
`internal/engine`. The package has no production code and nothing imports it.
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

## Testing

Run after renaming, moving or splitting any function that takes, releases or
requires `Engine.Mu`:

```sh
go test -count=1 ./internal/engine/lockcheck/
```
