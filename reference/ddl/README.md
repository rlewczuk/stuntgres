# reference/ddl

Dual-mode scenarios for transactional catalog publication across DDL statements,
session-owned query-derived tables, relation/attribute/constraint/index/matview/partition
catalogs, administrative object comments, partitioned-index lifecycle and unread-view
DDL invariants. Type lifecycle belongs to [types](../types/README.md#testing);
table actions to [alter](../alter/README.md#testing); shared catalog rules to
[catalogs](../catalogs/README.md#testing).

## Testing

Follow [docs/TESTING.md](../../docs/TESTING.md). `TestMain` uses `fixture.Main(m)`.
Direct and prepared routes share one backend body. Explicit native-driver phases
use public connectors and `database/sql`; native controls remain separate from
shared SQL assertions.

Run a family with `make check RUN='...'`; add `REFERENCE=1` for the oracle.

- Catalog publication: `RUN='^TestReferenceEnumAlterFillReown'`
- Column-key publication: `RUN='^TestReferenceAlterAddColumnPrimaryKey'`
- Conditional table actions: `RUN='^TestReferenceAlterTableIfExists'`
- Session-owned CTAS: `RUN='^TestReferenceCreateTempTableAs'`
- Relation, attribute, constraint, index, matview and partition catalogs: `RUN='^TestReference(PgClass|PGAttribute|CatalogRelations|PartitionInfo|PGConstraint|PGTableViews|PGIndexes|PGMatviews)'`
- Partition constraint catalogs and stored regclass references: `RUN='^TestReferencePartitionConstraints(CatalogMetadata|NonuniqueCatalog|IncompleteReuse|Regclass(References|Controls))$'`; partition constraint DDL scenarios remain in [partitions](../partitions/README.md#testing).
- Administrative object comments: `RUN='^TestReferenceAdminComment'`
- Partitioned index lifecycle: `RUN='^TestReferencePGIndex(Partitioned|InvalidForeignReplay|Empty)'`
- Unread views across type/column DDL: `RUN='^TestReferenceAlterTypeUnreadView'`
