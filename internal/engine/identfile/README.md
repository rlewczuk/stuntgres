# internal/engine/identfile

Reader of an explicitly attached PostgreSQL identity mapping file. It parses
configuration only: it never authenticates, matches identities or resolves users.
It imports `sqlstate` and `sqltype` only and holds no engine state. The root
driver creates the `Source`; core retains it and `pgcatalog` reads it.

## Source

`New(path)` returns an immutable `Source`: startup filesystem authority for one
path and its include graph. `(*Source).Read(ctx)` captures the current bytes into
independent `Row` values: a numbered mapping (map, system name, user name) or a
diagnostic with its file and line. A nil Source is unattached and reads as no rows.

## Record reader

`ReadRecords(ctx, path)` owns the authentication-file lexer and include traversal.
A `Record` owns its filename, starting physical line, `Token` text and
initially-quoted state. The reader does not discover sources, parse methods,
resolve users or authenticate.

The host supplies an authorized path. Relative includes resolve against their
containing file; absolute spellings preserve filesystem/symlink semantics.
Traversal is bounded and does not cache file contents. Top-level I/O failures
are SQL exceptions (`FileError`); include failures become record diagnostics.
Cancellation propagates as a context error and never publishes a prefix.

Callers release Engine/Driver mutexes before entering the package.

## Testing

External units live in `enginetests`: the record reader (`TestAuthFile…`) and the
mapping parser (`TestIdentFileParser…`). Public SQL scenarios live in
`reference/catalogs`.

```sh
go test -count=1 ./internal/engine/identfile/...
```
