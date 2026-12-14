# reference/extension_vector

Dual-mode scenarios for the stock pgvector `vector` extension types.
Other extension types belong to [extension_types](../extension_types/README.md#testing).

## Testing

Follow [docs/TESTING.md](../../docs/TESTING.md). `TestMain` is
`fixture.Main(m, fixture.WithPgVector())`: the pinned PostgreSQL 18.6 oracle
receives the released pgvector 0.8.7 extension files from authenticated PGDG
metadata, while native scenarios install the stock provider with SQL only.

### Family selector

- `RUN='^TestReferenceVector'` in quick mode and with `REFERENCE=1`.

The single scenario asserts availability and `extversion`, idempotent install,
type/array metadata, `format_type` and `information_schema.columns`, text
insert/read for all three types, dimension diagnostics, prepared projections and
`DROP EXTENSION`. The native-only phase dumps, resets and restores the same
objects so declaration typmods replay.
