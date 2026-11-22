# reference/query_join

Public SQL scenarios for inner and composed joins and their direct, prepared
and retained query consumers. Outer composition remains in
[query_outer](../query_outer/README.md).

## Testing

Use the exported `reference/fixture` scenario and assertion helpers;
`TestMain` calls `fixture.Main`. Follow [shared policy](../../docs/TESTING.md).
Run `make check RUN='^TestReferenceQueryJoins'`, adding `REFERENCE=1` for both backends.
