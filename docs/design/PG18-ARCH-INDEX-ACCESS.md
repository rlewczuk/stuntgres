# PG18-ARCH-INDEX-ACCESS — How statements find rows through indexes

Paths are under `internal/engine/` unless they start with `docs/` or `reference/`. Issue names without a prefix are under `GRIND/MATTERMOST/`.

## 1. Decision and scope

1. One interface turns the conjuncts of a filter and the captured indexes of one table into scan positions. Every index method implements it; no consumer knows a method.
2. A scan position only proposes a row. The consumer tests visibility and evaluates the whole filter on every proposed row. A method may propose too many rows, never too few.
3. Positions are delivered in heap order, so results are the same as with a full scan, including their order.
4. B-tree equality on plain leading keys comes first, for SELECT, then for UPDATE and DELETE, on today's structures. Ranges, joins, GIN and new structures follow separately.
5. The B-tree root becomes a persistent B+tree and the heap rows a persistent vector, so that a commit copies only what it changes.

Not decided here: index-only scans and stopping early for `ORDER BY key LIMIT n`. Join order and join algorithms are decided in [JOIN-EXECUTION](PG18-ARCH-JOIN-EXECUTION.md) § 5: an order rule without estimates, and no merge join.

New terms are defined in the [glossary](../GLOSSARY.md): *access path*, *probe value*, *scan position*.

### Targets

Counts that a test can check. `n` is the number of rows, `k` the number of rows with the key, `m` the number of indexes of the table, `p` the number of rows the transaction itself wrote to the table.

| Statement | Today | Target | Reached with |
|---|---|---|---|
| `SELECT ... WHERE id = 'k77'` (varchar or text primary key), `WHERE n = 77` | filter on `n` rows | O(log n) entries compared, filter on `k + p` rows | INDEX-LOOKUP-EQ |
| the same after an UPDATE or DELETE of the table | also a visibility walk over `n` rows | no walk | HEAP-LAZY-VISIBILITY |
| `WHERE id IN ('k77', 'k78')` | filter on `n` rows | one search for each distinct value | INDEX-SCAN-BTREE |
| `WHERE tags @> '["t7"]'` | filter on `n` rows | posting lists of the keys, filter on the proposed rows | INDEX-SCAN-GIN |
| UPDATE, DELETE by primary key: find the row | filter on `n` rows | as SELECT | INDEX-LOOKUP-DML |
| single-row INSERT, UPDATE, DELETE: publish B-tree indexes | visits and copies `n` entries for each index | O(m log n) entries | INDEX-ROOT-TREE |
| single-row UPDATE: publish the heap | copies `n` rows | O(log n) blocks of bounded size | HEAP-COMMIT-COPY |
| single-row DELETE: publish the heap | copies `n` rows and all end markers | O(log n) blocks of bounded size | HEAP-COMMIT-COPY |

Time then depends on the table size only through the logarithm. For orientation, measured on 50,000 rows: 55 to 70 ms for a lookup, against 0.03 to 0.07 ms in PostgreSQL; on 100,000 rows: 12 to 16 ms for an INSERT, 104 ms for an UPDATE by primary key.

Writes to a table with a GIN, GiST, hash, BRIN or bloom index keep the maintenance cost of that method.

## 2. Present state

Each method has its own matcher, capture, fields in `plan.ScanDecision` and `candidateSelection` (`exec/query_sources.go`), and EXPLAIN label.

| Method | Matcher and probe | Capture | Decision |
|---|---|---|---|
| xid range | `plan/btree_xid_range.go`, `exec/btree_xid_range.go` | `index/btree_xid_capture.go` | Replaced by the B-tree family and removed in INDEX-XID-PATH. It keeps priority for the queries that it takes |
| partial index mask | `PartialCandidate` (`analyze/select_bind_run.go`), `PartialMaskContains` | `core/index_predicate_query.go` | Removed in INDEX-PARTIAL-WALK. It visits every row and only skips the filter for rows outside a partial index with an equal predicate. Until then it may stay active below a B-tree path |
| hash | `plan/hash_filter.go`, `hashFilterCandidates` | `index/hash_capture.go` | Moves in INDEX-METHODS-UNIFY |
| bloom | `exec/bloom.go` | `index/bloom_capture.go` | Moves in INDEX-METHODS-UNIFY |
| GiST scalar | `exec/btree_gist.go` | `index/btree_gist_capture.go` | Moves in INDEX-METHODS-UNIFY |
| intarray GiST, ltree array GiST | `exec/intarray_gist.go`, `exec/ltree_gist.go` | `index/intarray_gist_capture.go`, `index/ltree_array_gist.go` | Move in INDEX-METHODS-UNIFY |
| trigram GIN | `exec/trigram_plan.go`, `exec/trigram_scan.go` | `index/pgtrgm_capture.go` | Moves in INDEX-SCAN-GIN |
| trigram GiST, filter | the same | the same | Moves in INDEX-METHODS-UNIFY |
| trigram GiST, order (`<->` with LIMIT) | the same | the same | Stays. It delivers rows by distance, not by filter, and is the only method that does |
| catalog roots | `exec/catalog_root_candidates.go` | `index/catalog_root.go` | The source stays: its rows are generated and have no heap, visibility or cost. It shares the splitting of a filter into conjuncts from INDEX-LOOKUP-EQ on |

The probes for the other GIN classes exist already in `index/` (`GinArrayCandidates`, `GinJSONBCandidates`, `GinLexemeCandidates`, `GinHstoreCandidates`, `GinIntarrayCandidates`, `GinScalarCandidates`), but only tests call them. INDEX-SCAN-GIN connects them.

Four facts about the present code shape the design:

- **The common case is excluded.** The captures of hash, bloom, GiST and trigram need an implicit statement, no own rows, no row lock, and a snapshot equal to the last commit of the engine. Applications read and lock by primary key inside explicit transactions.
- **UPDATE and DELETE never capture indexes.** They take their source from `CaptureSource` (`exec/source_capture.go`), not from `captureTableQueryIndexesLocked` (`core/query_admission.go`).
- **Each capture walks all index roots of the database** under `Engine.Mu`, several times for each source.
- **`SelectQuerySource` (`exec/query_sources.go`) walks the whole heap** and builds `Heap.Visible` once the table has end markers, header changes or own replacements. All methods return ordinals of that list.

## 3. The interface

### Three phases

| Phase | Reads | Produces | Runs |
|---|---|---|---|
| Capture | published index roots | the usable indexes of one table: definition, root, ordering | under `Engine.Mu`, in the window that captures the rows |
| Planning | filter, index definitions, row estimate, settings | at most one access path: index, conditions, cost | without lock; also for EXPLAIN without ANALYZE |
| Probing | probe values, root | scan positions and counters | at the first row demanded; again after a rescan with other values |

Planning never evaluates a probe value and never reads a root. EXPLAIN and execution therefore call the same function with the same input and name the same index.

### Contract

The shape, not final names:

```go
// plan: one conjunct that one index key can answer.
type IndexCondition struct {
	Key      int       // position in the index
	Strategy int16     // operator family strategy
	Probe    expr.Expr // the operand without columns of the table
}

type AccessPath struct {
	Index      ids.ObjectAddress
	Name       string
	Conditions []IndexCondition
	Cost       ScanCost // comparable between methods
}

// plan: implemented once for each index method.
type MethodMatcher interface {
	Match(index *IndexShape, conjuncts []expr.Expr) ([]IndexCondition, bool)
	Cost(index *IndexShape, conditions []IndexCondition, rows float64, costs settings.PlannerCosts) ScanCost
}

// exec: implemented once for each index method.
type IndexProber interface {
	Probe(ctx context.Context, root *storage.IndexRoot, path *plan.AccessPath, values []sqltype.Value) (ScanPositions, error)
}
```

- `ScanPositions` holds heap positions in ascending order without duplicates, and the counts for statistics: searches and entries read.
- The common code, not the method, does the rest: split the filter, choose the path, evaluate probe values, handle NULL, add own rows, map positions to the source, count heap fetches, and feed the filter.
- `AccessPath` replaces the fields for single methods in `ScanDecision`. `ScanPositions` replaces those in `candidateSelection`.

What a method decides by operator family:

| Method | `Match` | `Probe` |
|---|---|---|
| B-tree | the operator is a member of the key's family with strategy 1 to 5; equality on a prefix of the keys, then one range | seek in the ordered root, walk the span |
| GIN | the operator belongs to the class; the key is the column or expression | keys from the query operand (`extractQuery`), then posting lists (`consistent`), without the exact recheck |
| hash | equality on the only key | one bucket |
| GiST, bloom | as in their present matchers | as in their present probes |

The operator is identified by its procedure and family membership in the captured catalog, as `CapturedBtreeXIDIndex.Bound` does, never by its name. A user operator called `=` does not match.

### Choosing a path

1. Without a matching index: full scan.
2. Each match gets a cost in the units of `plan.BtreeRangeScanScore`: operator, index entry and tuple costs, no page costs. The row count is `PlannerSourceRows`, the same for EXPLAIN and execution. A unique index with equality on all keys estimates one row; otherwise statistics of the column if present, else PostgreSQL's default of 0.005, at least one row.
3. The cheapest path wins if it is cheaper than the full scan, or if `enable_seqscan` is off. Ties: more equality keys, fewer index keys, lower OID.
4. **An applicable method of section 2 that has not moved yet wins over the B-tree.** `reference/catalog_privileges/statio_indexes_runtime_test.go`, `statio_user_indexes_runtime_test.go` and `statio_sys_indexes_runtime_test.go` have a hash and a B-tree index on one column and require that the B-tree is not read. The rule ends when hash moves; its matcher then has to keep that preference for equality on one key.
5. **The chosen path decides about parallel execution, not the captured indexes.** An index path runs serially; a full scan may still use workers. Today `parallelQueryGraph` (`exec/query_parallel.go`) refuses a source as soon as it carries captures of hash, bloom, trigram, intarray or ltree array indexes. The same test for B-tree captures would end parallel scans on every table with a primary key. `AdmitScan` runs before the decision about workers, so the path is known there.

There are no page costs, so an index also wins on tables of a few rows, where PostgreSQL reads the table. Results cannot differ (sections 6 and 9); only counters and EXPLAIN can.

### Rejected

- **A tenth method beside the others.** Smallest first step, but each consumer (DML, joins, EXPLAIN) would again be written for one method.
- **Converting all methods first.** No waiting project gains from it, and it puts the first step behind a large refactoring.
- **An iterator over rows instead of positions.** It would have to carry visibility, own rows and order through every method. Positions keep methods free of transactions. The cost is that a wide range is collected before its first row is returned.
- **Choosing by the real span at execution.** The xid path does this. It is more exact, but EXPLAIN without ANALYZE cannot know the span, so plan and execution could name different indexes.

## 4. Predicates and their order

The filter is split at AND only. A conjunct that no index can answer stays in the filter and does not prevent the use of an index.

| Step | Conjuncts |
|---|---|
| INDEX-LOOKUP-EQ | `key = probe` and `probe = key` on the leading plain columns of an ordinary B-tree index |
| INDEX-SCAN-BTREE | `<`, `<=`, `>`, `>=`, BETWEEN, `IN (...)`, `= ANY (array)`, IS NULL, row comparisons such as `(a, b) >= ($1, $2)`, DESC and NULLS FIRST keys, nondeterministic collations |
| INDEX-EXPR-PARTIAL | expression keys, partial indexes whose predicate the filter implies, with a condition on the first key |
| INDEX-PARTIAL-WALK | partial indexes whose predicate the filter implies, without a condition on the first key |
| INDEX-XID-PATH | with `enable_seqscan` off also a condition on a later key only, as the xid path does; predicates implied by the value of a parameter |
| INDEX-SCAN-GIN | operators of `jsonb_ops`, `jsonb_path_ops`, `array_ops`, `tsvector_ops`, `gin_trgm_ops`, and of the hstore, intarray and btree_gin classes |

**Conversions of the key** belong to the first step, because both waiting projects use them:

- `varchar` keys: the analyzer compares `(id)::text = 'x'::text`. The conversion from `varchar` to `text` only relabels, so the key matches. Joins need the same test: it is part of `KeyFor` in [JOIN-EXECUTION](PG18-ARCH-JOIN-EXECUTION.md) § 5.4, and whoever lands second uses the function of the first. `char(n)` to `text` strips blanks and does not match.
- Integer keys compared with another integer type (`bigint_column = 77`): the probe value is converted to the key's type. A value outside its range matches no row.
- The collation of the comparison must be the collation of the key.

**Expression keys and predicates.** `plan.IndexMatcher` answers both questions for any index method; it knows no operator class of a key.

- `Key`: an expression of the filter is a key if the bound trees are equal (`analyze.SameIndexExpression`), apart from relabels around the whole expression. An index keeps its definition as analyzed and with constants folded; the filter of EXPLAIN and of some subqueries is not folded, so both forms are compared.
- `Implies`: each conjunct of the predicate must follow from one conjunct of the filter. The rules are listed at the function. Operators must belong to the default B-tree family of the type, or be the negator `<>` of its equality, with the same collation, and constants must not depend on a setting. A parameter proves only the same expression and IS NOT NULL. What is not known to be implied is not implied.
- An index whose predicate is not implied is dropped before costs are compared, so no setting can force it.

**Probe values** may be any expression that reads no column of the table, contains no subquery and is not volatile: literals, parameters, stable functions such as `now()`. They are evaluated once for each scan.

- A NULL probe value of a strict operator gives no rows.
- If the evaluation of a probe value raises an error, the scan falls back to a full scan and the filter raises the error, or does not, exactly as without an index. Cancellation is returned at once.

A key prefix is useful alone: `shard_id = $1 AND task_id >= $2` already narrows to one shard in the first step.

## 5. Consumers

| Consumer | How it gets positions | Issue |
|---|---|---|
| SELECT, with and without `FOR UPDATE`/`FOR SHARE`, cursors, CTEs and subqueries on one table | the filter node over a table source (`exec/query_open.go`) | INDEX-LOOKUP-EQ |
| UPDATE, DELETE without FROM/USING | `collectUpdateCandidates` (`dml/update.go`) and `ExecuteDelete` (`dml/delete.go`) loop over the positions instead of `source.Count()` | INDEX-LOOKUP-DML |
| Join step, LATERAL, correlated subqueries | the values of the joined rows and of the outer row are probe values; positions are computed again for each of them, index and conditions only once. An index is one more prober of a step beside the hash and the sorted build side of [JOIN-EXECUTION](PG18-ARCH-JOIN-EXECUTION.md) §§ 5.5 and 5.6 | INDEX-LOOKUP-JOIN |
| UPDATE ... FROM, DELETE ... USING, MERGE | they consume the same join, with the target as an input ([JOIN-EXECUTION](PG18-ARCH-JOIN-EXECUTION.md) § 5.7); for each source row, probe the target | INDEX-LOOKUP-DML-JOIN |
| FK actions and checks on the referencing table | `ForeignKeyRows.Each` (`table/foreign_key_writes.go`) visits the positions of an index on the referencing columns, if there is one | INDEX-LOOKUP-FK |
| FK checks on the referenced table, uniqueness, ON CONFLICT | keep `ProbeForeignKeyIndex` and `UniqueRootStart`. They need the current state, not a snapshot, and always have their index. They share only the seek of section 7 | INDEX-ROOT-TREE |

- **Row locks and rechecks do not change.** UPDATE freezes its set of rows before the first wait. After a wait, READ COMMITTED evaluates the filter on the new version of the same row; a row that starts to match only through another transaction's commit is not found, as in PostgreSQL.
- **UPDATE and DELETE must capture index roots in the window that captures the data view.** `executeDelete` builds its source after releasing `Engine.Mu`, so the capture has to be passed to it.
- `WHERE CURRENT OF` addresses a row directly and never probes.
- **Below a row security policy or a `security_barrier` an index is probed only with a leakproof comparison,** because it compares the key before the policy has run. This holds for a filter and for a join.
- `TABLESAMPLE` keeps the full scan.

## 6. Correctness

### Snapshot

A root is usable for a source only if it describes the source's committed rows. A row commit does **not** install a new `*storage.Relation`: `installLocked` (`core/transaction_publish_run.go`) changes `Versions`, `Ends`, `Headers` and `Generation` of the existing one. Its address alone proves nothing. The check, in the window that captures the rows:

| Condition | Detects |
|---|---|
| the source's storage is the published storage of the table | TRUNCATE, VACUUM FULL, rewrites |
| same length and same backing of the row slice | an insert changes the length; an update copies the slice; VACUUM replaces it |
| same `Ends` root | a delete clones it |
| the source needs no birth filter | rows newer than the snapshot |

This replaces the comparison with the engine's last commit number, which fails after a commit to any other table. READ COMMITTED takes its snapshot and its rows in one window for ordinary statements, so the check holds there. HEAP-ROW-VECTOR must keep an identity that serves the second condition.

A REPEATABLE READ or SERIALIZABLE snapshot keeps the rows of its first statement. After a later commit to the same table the check fails and the scan reads the whole table. HEAP-LAZY-VISIBILITY removes this limit: `visibility.Root.Indexes` already keeps the unique roots of every table for foreign keys, and will keep all roots that queries can use. Roots are immutable, so keeping one costs a pointer.

### Rows of the transaction itself

Index roots contain committed rows only. The index conditions are therefore tested on every own and staged row of the table, and the matching ones are proposed. An expression key is computed for each of them; a row for which that fails is proposed, and the filter raises the error or does not. The predicate of a partial index is not tested. This costs `p` tests; a transaction that writes many rows and then looks up single ones pays for it. That is accepted until a measurement shows a need; `dml/private_unique_keys.go` is the model for an index over own rows.

A committed row that the transaction replaced or deleted is still in the root. The mapping from position to source drops it.

An own replacement takes the place of its predecessor in `Heap.Visible`, with a number behind all committed rows. The list is therefore not ascending, and a plain binary search on it is wrong. In the first step `SelectQuerySource` also records the ordinals of own rows; committed positions are searched among the other ordinals.

### Fall back to a full scan

| Case | Until |
|---|---|
| the transaction changed the definition of the table or one of its indexes | stays |
| repaired heaps (`pg_surgery`: a header stamp or additional rows) | stays |
| the index is not ready, not valid or not live | stays |
| the key is a domain, enum, array, range or composite, `xid8` (the xid path reads it), a network type or any other type that `btreeLookupTypes` (`plan/btree_lookup.go`) does not list; or the two sides have different types that are not both integers, such as `date` and `timestamp` | INDEX-KEY-TYPES |
| a key or predicate calls a function that is not builtin, or depends on another object than the table, types and collations. PostgreSQL trusts `IMMUTABLE`; but such a function can call another one that is replaced, or read data, and then index and full scan disagree | stays |
| a key or predicate has a value of a domain type, also inside an array, range or composite: its CHECK can change or call such a function, and then the full scan fails where the index does not | stays |
| the predicate follows from the filter only by the value of a parameter | INDEX-XID-PATH |
| snapshot older than the last commit to the table | HEAP-LAZY-VISIBILITY |
| partitioned and inherited tables, row security | INDEX-SCAN-SOURCES |

A constant that appears only when a function is folded, as in `n > abs(-7)` for the predicate `n > 5`, proves the predicate at execution but not in EXPLAIN, which then shows a full scan.

### Serializable, row security, errors

- **Serializable:** `SerializableReadLocked` registers coverage of the whole relation when the data view is captured, before a path is chosen. This stays, as [PG18-ARCH-SERIALIZABILITY](PG18-ARCH-SERIALIZABILITY.md) § 4 requires. False positives remain as they are.
- **Row security:** policies are evaluated before user conjuncts. An index condition from the user's filter decides which rows reach the policy, so its operator must be leakproof. Conditions from the policy itself need no such test.
- **Errors and volatile functions:** a B-tree path proposes only rows that satisfy all its index conditions, also those on later keys that do not narrow the search. Conjuncts on other rows are not evaluated: they raise nothing and have no effects, as in PostgreSQL. On proposed rows the filter is evaluated in its present order. When a probe value raises an error, the full scan evaluates it again, so a function that raises a notice before the error raises that notice twice.

## 7. Structures

### Ordered root

B-tree roots become a persistent B+tree with path copying. Other methods keep `IndexRoot.Entries`.

| | Persistent B+tree | Treap or other binary tree | Slice of chunks |
|---|---|---|---|
| Change one key | copies 3 or 4 nodes at 100,000 entries | copies about 20 to 40 nodes | copies one chunk and the directory, which grows with `n` |
| Memory for each entry | near a slice | one allocation, two pointers | near a slice |
| Walk in both directions | leaf by leaf | node by node | best |
| Rank and n-th entry | with counts in inner nodes | the same | needs sums over the directory |

Chosen: the B+tree. The slice of chunks is simpler, but its commit still depends on the table size. The binary tree costs most memory and is slowest to walk.

Requirements:

- A generic container in `internal/util`, beside `PersistentMap`: no SQL, standard library only. Old versions never change and need no locks to read.
- The comparison is passed to each call, may fail and may be cancelled. After an error the old version is still valid and no new one exists.
- Operations: build from sorted entries, seek to the first entry not less than a key prefix, walk from there in both directions, insert, delete, rank, n-th entry.
- Order: key, then row, then version, as `Ordering.compare` today.
- A commit with many changes compared to the size of the tree merges and rebuilds instead.

**Uniqueness.** Only the changed keys and their neighbours with an equal key are checked. The old root was checked when it was published, so pairs of unchanged entries cannot conflict. Today `MergeIndexRoot` compares every adjacent pair.

**Users of ordinals.** `RowEntries` and `RowEntryVersions` map a row to the ordinal of its entry. An insert shifts ordinals, so they will map a row to its key, in a persistent map. `Membership` becomes persistent too. `amcheck.go`, `pgstatindex.go`, `pgstattuple.go`, `exclusion_visit.go` and `dml/unique.go` read by walk, rank or n-th entry.

### Heap

- **Visibility for each row.** Scan positions become physical heap positions. The common code tests each proposed row against snapshot, end markers and own changes. `Heap.Visible` is built only when a full scan asks for it.
- **Rows.** `Relation.Versions` is a slice that a commit copies whenever it replaces a row. It becomes a persistent vector: blocks of rows under a tree of pointers. About 430 places in 140 files use the field, so this takes two Issues: first a type with accessors over today's slice, then the vector.
- **End markers.** `DeletionRoot` clones its maps for each deleting commit. They become `util.PersistentMap`.

Rejected for the rows: a base slice with a map of replaced rows on top. It needs the same accessors and in addition a rule when to merge, and that merge again costs O(n) in some commit.

## 8. Settings, EXPLAIN and statistics

| Setting off | Effect |
|---|---|
| `enable_indexscan` | no B-tree path. The present methods also obey it and keep that until they move |
| `enable_bitmapscan` | no GIN path |
| `enable_seqscan` | any applicable index wins, whatever its cost |

PostgreSQL still reads a B-tree through a bitmap scan when only `enable_indexscan` is off. stuntgres has one B-tree path, and `enable_indexscan` alone switches it, so that tests can compare results with and without the index.

**EXPLAIN** prints `Index Scan using <index> on <table>` for a B-tree path, with and without ANALYZE, in explicit transactions, with row locks, and for UPDATE and DELETE. `core/explain/explain_structured.go` prints this today only for an xid scan that ran. The matched conjuncts are not separated into `Index Cond`; the filter shows all of them. `actual rows` counts proposed rows. The estimated rows and the cost on the line are those of the full scan, not of the chosen span. GIN paths must show the index name; their node text stays free.

**Statistics** follow the rule of [DIALECT](../DIALECT.md) § Index monitoring: count what was reached.

| Counter | B-tree path |
|---|---|
| `idx_scan` | one for each search; also in explicit transactions, also without a match. A list makes one search for each distinct value, and several lists one for each combination, up to 1,000; a NULL bound and a NULL or empty list make none |
| `idx_tup_read` | entries in the walked span |
| `idx_tup_fetch` | committed rows read through positions |
| `idx_blks_read`, `idx_blks_hit` | through the read lease of the index, one access for each search, as the hash and xid paths do; all searches of one probe are recorded at once |
| `seq_scan`, `seq_tup_read` of the table | unchanged |

An empty table is searched like any other and counts one search. PostgreSQL 18.6 does this, measured for B-tree, hash, bloom, scalar GiST and trigram indexes. The hash, scalar GiST and trigram filters skip an empty source today; each keeps that exception until it moves behind the common interface, where it ends.

DIALECT says today that explicit transactions and older snapshots create no index events. INDEX-LOOKUP-EQ changes that text, and also the statement in [PG18-INDEX-BTREE](PG18-INDEX-BTREE.md) that B-tree roots do not serve queries.

### Tests that pin a full scan

With default settings a B-tree equality wins even on a table of two rows, because a table that was never analyzed counts as 1,000 rows. Tests that observe how many rows a scan reads therefore change, also where they set no planner option.

Searched: all test files of the repository, `internal/` included, and its scripts, SQL files and expected outputs, for

- plan text: `Seq Scan`, `Index Scan`, `Full Scan`, `Logical Scan`, `Access Method`, `... Candidates`, `actual rows`, `Actual Rows`, `EXPLAIN`, `auto_explain`;
- counters: `seq_scan`, `seq_tup_read`, `idx_scan`, `idx_tup_*`, `idx_blks_*`, `heap_blks_*`, `shared_blks_*`, `tup_returned`, `tup_fetched`;
- settings: `enable_seqscan` and the other scan settings, the cost settings;
- internal observations: `ScanDecision`, `HashCandidates`, `DMLTargetScan`, `DMLMergeTarget`, `LogicalAccess`, captured index lists, read leases.

Only Go tests pin a scan. Those with a B-tree index or a key were compared with the rules of this document by reading, many of them only in their queries and expectations. These change:

| Test | Pins | Issue |
|---|---|---|
| `reference/statistics/pg_stat_all_tables_access_test.go` (`tableStatIndexOnly`), `pg_stat_xact_all_tables_access_test.go` (`xactTableIndexOnly`), `pg_stat_all_indexes_access_test.go` (`stat_indexonly`) | stuntgres branch: full scan for `n = 2` | INDEX-LOOKUP-EQ |
| `internal/engine/core/pg_stat_all_indexes_paths_test.go` (`TestPGStatAllIndexesActualPaths`: `residual_fallback`, `private`) | no search and no count for the B-tree where hash does not apply | INDEX-LOOKUP-EQ |
| the same, `historical` | the same under an older snapshot | HEAP-LAZY-VISIBILITY |
| `internal/engine/core/autoexplain_ownership_test.go` (`UPDATE ae_role ... WHERE id=1`, `DELETE ... WHERE id=2`) | target scan of 2 rows, 2 accesses | INDEX-LOOKUP-DML |
| the same, `UPDATE ae_role ... WHERE id<0`; `reference/query_order/explain_analyze_dml_test.go` (`UPDATE ea_roles ... WHERE id<0`) | target scan of 2 and 5 rows | INDEX-SCAN-BTREE |
| the same two files, MERGE with a VALUES source; in the second also UPDATE FROM an empty source; `reference/query_order/autoexplain_mutations_test.go` (MERGE into `ae_merge`) | every target row read for each source row | INDEX-LOOKUP-DML-JOIN |
| `internal/engine/core/btree_xid_range_test.go` | internals of the xid path | INDEX-XID-PATH |
| `pg_stat_all_indexes_paths_test.go` (hash in the cases above, and `TestPGStatAllIndexesTransactionStop`), `reference/statistics/pg_stat_all_indexes_test.go` (`n = $1 AND payload = 'a'`), `reference/session_state/planner_costs_choices_test.go` | hash not used with a further conjunct or in explicit transactions; cost figures | INDEX-METHODS-UNIFY |
| `pg_stat_all_indexes_paths_test.go` (`TestPGStatAllIndexesActualPaths`: `empty`), `internal/engine/core/statio_indexes_test.go` (`no_probe_no_event`: `statio_empty_i`) | hash not searched on an empty table | INDEX-METHODS-UNIFY |

The tests of UPDATE and MERGE under `reference/query_order/` also find the target by the node type `Logical Scan`. With an index path it is `Index Scan`, even where the row counts stay: MERGE with `WHEN MATCHED` and DELETE USING, both from an empty source, in `explain_analyze_dml_test.go` (INDEX-LOOKUP-DML-JOIN).

In the first row only the branch for stuntgres changes: it then expects `Index Scan using`, one search and the fetched rows. The two branches stay different, because PostgreSQL's requires `Index Only Scan using` and takes the fetch count from `Heap Fetches`, and stuntgres has no index-only scan.

Assumption: that this table is complete. No test was run for it; each implementer runs the whole suite, and a failure outside the table is checked against §§ 3, 6 and 8 before its expectation changes.

## 9. Row order

Positions are sorted into heap order before the first row is read. A query without ORDER BY returns the same rows in the same order as with a full scan, so no test has to be found or changed. PostgreSQL returns index order from an index scan; a program must not rely on either, and heap order is what stuntgres programs have seen so far.

The xid range path returns index order today. It changes to heap order when it is replaced; `reference/query_order/xid_range_test.go` is the test to check then.

Index order is a property that a consumer asks for. Only INDEX-MINMAX does, reading one entry from an end of the root.

Rejected: always return index order. It saves the sort, but changes the output of existing programs for no gain.

## 10. Work order

| Issue | Delivers | Needs | Proves |
|---|---|---|---|
| INDEX-LOOKUP-EQ | the interface, B-tree equality, SELECT | — | rows read do not depend on `n`; same results with the index on and off |
| INDEX-LOOKUP-DML | UPDATE and DELETE on one table | INDEX-LOOKUP-EQ | the same for writes |
| INDEX-SCAN-BTREE | ranges, lists, NULL, row comparisons | INDEX-LOOKUP-DML | each operator against the full scan |
| INDEX-KEY-TYPES | keys of the other types, and sides of different types | INDEX-SCAN-BTREE | that operators and index order agree for each type |
| INDEX-EXPR-PARTIAL | expression keys, partial indexes with a condition on the first key | INDEX-SCAN-BTREE | implied and not implied predicates |
| INDEX-PARTIAL-WALK | partial indexes without such a condition; removes the mask | INDEX-EXPR-PARTIAL | the same results as the mask |
| INDEX-XID-PATH | implication by parameter values; removes the xid path | INDEX-EXPR-PARTIAL, INDEX-KEY-TYPES | `xid_range_test.go` |
| INDEX-LOOKUP-JOIN | outer values as probe values | INDEX-LOOKUP-EQ; REGION-RUNNER, PLAN-PASS, LOOKUPS and REOPEN-KEEP of [JOIN-EXECUTION](PG18-ARCH-JOIN-EXECUTION.md) § 11 | inner rows read for each outer row do not depend on `n` |
| INDEX-LOOKUP-DML-JOIN | FROM, USING, MERGE | INDEX-LOOKUP-DML, INDEX-LOOKUP-JOIN; DML-JOIN-1 and DML-JOIN-2 of JOIN-EXECUTION | the same for the target |
| INDEX-LOOKUP-FK | FK actions and checks on the referencing table | INDEX-LOOKUP-EQ | referencing rows read do not depend on `n` |
| HEAP-LAZY-VISIBILITY | visibility for each row, roots kept with a snapshot | INDEX-LOOKUP-DML | no walk after writes; REPEATABLE READ keeps the index |
| PERSISTENT-TREE | the container in `internal/util` | — | copies O(log n) nodes; old versions unchanged |
| INDEX-ROOT-TREE | B-tree roots on it, local uniqueness check | INDEX-LOOKUP-EQ, PERSISTENT-TREE | a commit visits O(log n) entries |
| HEAP-ROW-VECTOR | accessors for the heap rows, no new behaviour | INDEX-LOOKUP-EQ | existing tests |
| HEAP-COMMIT-COPY | persistent rows and end markers | HEAP-ROW-VECTOR | a commit copies a bounded number of rows |
| INDEX-SCAN-GIN | GIN, with trigram GIN | INDEX-EXPR-PARTIAL | its operators against the full scan |
| INDEX-MINMAX | min and max from an end of the index | INDEX-EXPR-PARTIAL | entries read do not depend on `n` |
| INDEX-SCAN-SOURCES | partitions, inheritance, row security | INDEX-SCAN-BTREE | the same results for each kind of source |
| INDEX-METHODS-UNIFY | the remaining methods; old fields removed | INDEX-SCAN-GIN | existing tests of each method |

- **First:** INDEX-LOOKUP-EQ, then INDEX-LOOKUP-DML, before anything else. They carry most of the gain and change no structure. One Issue for both would exceed a session.
- **COMMIT-CATALOG-SCAN is not needed first.** Step one walks the index roots once for each source, collects the indexes of the table and gives them to the present captures too, which now walk the roots several times each. The cost under the mutex falls. When the lookup from a table to its indexes from COMMIT-CATALOG-SCAN exists, it replaces that walk; whoever lands second does this.
- **Parallel work:** PERSISTENT-TREE conflicts with nothing. INDEX-LOOKUP-JOIN (after the join rework), INDEX-LOOKUP-FK and INDEX-ROOT-TREE touch different code. INDEX-SCAN-BTREE and HEAP-LAZY-VISIBILITY both change the common probing code and should run one after the other. HEAP-ROW-VECTOR touches about 140 files and should run alone.

### What each waiting project gets

| Project | Statements | Issue |
|---|---|---|
| Mattermost | lookups and writes by `varchar` primary key | INDEX-LOOKUP-EQ, INDEX-LOOKUP-DML |
| Mattermost | `id IN (...)`; jsonb containment; `MAX(CreateAt)` | INDEX-SCAN-BTREE; INDEX-SCAN-GIN; INDEX-MINMAX |
| Temporal | reads, `FOR UPDATE`, `FOR SHARE`, UPDATE and DELETE by full key on executions, current executions, shards, tasks and queues | INDEX-LOOKUP-EQ, INDEX-LOOKUP-DML |
| Temporal | task ranges (`task_id >= $2 AND task_id < $3`, `(visibility_timestamp, task_id) >= ($2, $3)`) | the shard prefix with INDEX-LOOKUP-EQ, the range with INDEX-SCAN-BTREE. The LIMIT saves nothing, see below |
| Temporal | join of current executions and executions | INDEX-LOOKUP-JOIN |

Not solved for Temporal: no path stops early for `ORDER BY key LIMIT n` (§ 1).

- `ORDER BY task_id LIMIT $n` (`execution.go`, `task_v1.go`; `task_v2.go` with further sort keys) reads and sorts the whole requested range for each batch. That is all pending tasks of the queue where the range has no upper end.
- The last message id (`queue.go`: `queue_type = $1 ORDER BY message_id DESC LIMIT 1`) reads and sorts all messages of the queue type. Its outer query filters on `message_id` alone, which is not a leading key, and reads the whole table.

Both stay proportional to the backlog, not to the table's history. If a backlog is large enough to matter, that needs an Issue of its own, on top of the index order that INDEX-MINMAX introduces.
