# PG18-ARCH-JOIN-EXECUTION — Joins that cannot explode in memory or work

Paths are under `internal/engine/` unless they start with `internal/`, `docs/` or `reference/`. Line numbers are those of commit 8e2de6928. Issue names without a prefix are under `GRIND/JOIN-MEMORY/`.

**This is a design, not present behaviour.** Nothing in §§ 5 and 6 is in the engine until the Issues of § 11 are done. Every claim carries one of three marks:

- **[M] measured** on the engine, on PostgreSQL 18.6 or on a prototype. § 8.1 says how.
- **[R] reasoned** from measured parts, but not built. § 11.4 names the Issue that proves it and the number that refutes it.
- **[L] known limit:** slower, larger or different from PostgreSQL also after the design. § 6.3 lists all of them.

## 1. Decision and scope

Joins with ordinary conditions made stuntgres compare every pair of rows or keep the whole cross product in memory. A search over three tables for 120 users reached 7.7 GB before it was stopped; PostgreSQL puts 2 pairs together for it. Each case so far was fixed for its own shape, and the next shape failed again.

**The root is two defaults that point the wrong way.** A join stores every row it produces unless something stops it. A condition is refused unless a list admits it, and a refusal also takes the join keys away. The design turns both around:

1. **Rows pass, stores are explicit.** No operator can keep its output. Rows are kept only by a reader that reads them again, and only the columns it needs.
2. **No condition can be refused.** Each conjunct is placed alone, by what it reads. One whose reads are unknown runs last and costs only itself.
3. **Candidates come from lookups.** One rule over AND, OR and comparison derives them. IN lists, `= ANY`, row equalities and keys common to all branches of an OR are cases of that rule and not rules of their own.
4. **No product is formed while a connected input is left.** Join order is a rule, not an estimate.
5. **A part that is opened again keeps what does not change.** So a correlated subquery or LATERAL item costs its matches where a lookup reaches it, without being rewritten.
6. **The result of a join is not stored whole to be joined again,** except as the smaller of two sides or within a budget. An operator over a join, such as DISTINCT, still holds its own rows (§ 6.3). Which side is smaller is found by reading both in turns, not by an estimate.
7. **Every question has one owner, and its answer for the unknown is the slow one,** never a wrong or a stored one.

UPDATE FROM, DELETE USING and MERGE consume the same join, pair by pair.

**Not decided here:** a cost model, spilling, index probes for joins (INDEX-LOOKUP-JOIN in [INDEX-ACCESS](PG18-ARCH-INDEX-ACCESS.md) § 5), the size of a value, inlining of SQL functions. **For the user to decide:** the memory limit, § 10. It is the only open choice.

Other documents: [QUERY-EXECUTION](PG18-ARCH-QUERY-EXECUTION.md) keeps the semantics of joins, stages and results. This document replaces its nested-loop algorithm (§ 4) and names the exception to "no physical optimizer" (§ 6). Terms are in the [glossary](../GLOSSARY.md): *conjunct*, *join input*, *bounded input*, *join unit*, *race*, *unit budget*, *join step*, *region*, *lookup*, *cover*, *key domain*, *prefix row*, *kept part*.

### Settled choices

| Question | Decision | Reason |
|---|---|---|
| How fast must ordinary queries stay? | at most 1.03 times the baseline in executed statements, and no more allocation (§ 5.8). No change of host settings. If a step still misses it after the listed repairs, its Issue stops and asks | "not slower" cannot be measured without a tolerance, and the clock of the host is too coarse for 3 % |
| A joined input returns more rows than its budget, and is needed again and again. Give up time or memory? | time: it is computed again, whatever reads it (§§ 5.5, 5.6). A DISTINCT, a grouping or another operator that holds the rows anyway is kept whole, as today (§ 6.3) | a slow statement can be cancelled; a server without memory takes every session with it. PostgreSQL forms as many pairs in the case measured (§ 6.3) |
| A subquery under EXISTS or LIMIT: compute its views ahead, to keep them for the next outer row? | no: nothing is computed there before it is asked for (§ 5.6) | the last prototype did so, and one query took 49 s and 3.6 GB for today's 0.03 s and 5 MB (§ 6.3) |
| FULL JOIN that PostgreSQL refuses and stuntgres runs today | refuse it too | a test here must fail where the application would fail on PostgreSQL |
| What comes after the measured cases? | the rest of the volatile functions first, then ranges, row locks, IN without a hash set | the prototypes called a function more often than today in one query; that must not stay in `master` |
| The owner of conditions merged before anything runs its result | allowed | it splits the largest change into two that can be reviewed; its check runs in every test build |

## 2. Present state and root causes

### 2.1 The way of a condition

- Binding places nothing. Joins are built in text order, left-deep for commas (`analyze/query_from_bind.go:796`). WHERE becomes one filter above all of them, ON stays at its join. The only placement during analysis is for CTEs that are read once (`analyze/query_cte_fold.go:77`).
- Placement happens while a filter opens (`openRetainedFilterNode`, `exec/query_open.go:195`): `AssociateJoinPrefix` may reorder a comma chain (`:232`), otherwise `Restrict` moves conjuncts (`:247`). What is left is tested above the join, after the join has stored the row.
- The join then asks `newJoinHash` whether its **whole** condition can be hashed (`exec/query_join_hash.go:27`).
- **There is no model of a condition. There are about 20 closed lists**, each a walk of its own over accepted node types. None can say "I do not know this one, but it reads only the right side". So unknown means refused, and a refusal mostly switches off its neighbours:

| Place | With a condition it does not know | What else that disables |
|---|---|---|
| `Restrict`, `blocked` (`plan/join_restriction.go:80`) | stays above the join | **every** connecting conjunct stays above too, the key included |
| `Restrict`, AND with a subquery on its right (`QueryRight`, `plan/join_restriction.go:53`) | the AND is not split | the whole AND |
| `mapAssociationScalar` (`plan/join_association_scalar.go:23`): literals, columns, six comparisons, AND, OR, NOT, a few casts | refused | through `blocked`, the key. Not on the list: IS NULL, IN, LIKE, arithmetic, functions, CASE, `varchar` to `text`, enums, domains |
| `associationContext` (`exec/join_association.go:22`), 15 conditions on the statement | false in a subquery, view, UNION arm, or beside any CTE | all moves to the right side and into the join |
| `joinHashAdmission` (`exec/query_join_hash.go:65`): an AND of built-in `=` whose right operand is a plain column | no hash | the hash for all other keys |
| `AssociateJoinPrefix` (`plan/join_association.go:62`) with `associationCapturedData` (`exec/join_association.go:224`) | no reordering | the reordering; it exists for catalog tables only |
| DML loops: `dml/update.go:268`, `dml/delete_using.go:80`, `dml/merge_rows.go:210`, `dml/foreign_row_mutation.go:184`, `dml/view_trigger_candidates.go:74`, `core/pg_database_update.go:189`, `core/pg_database_dml.go:160` | the whole condition is tested for each pair | no key at all, not even `int = int` |

- Two places already treat conjuncts independently: `restrictInputs` (`exec/restriction_pushdown.go:34`) and `NewQualification` (`exec/deferred_qualification.go:32`). So the engine can do it.
- **Copies of one rule disagree.** What a key is has five definitions: `joinKey` (`exec/query_join_hash.go:155`), `joinRestrictionKey` (`plan/join_restriction.go:140`), FULL JOIN legality (`analyze/query_join_legality.go:73`), `initializeJoinEquality` (`exec/query_join.go:563`), subquery membership (`analyze/query_subquery_bind.go:209`). FULL JOIN is therefore accepted by one and run as a nested loop by another. EXPLAIN prints the analyzed tree and execution opens another one: `a, b where a.team = b.id` shows `nested-loop` and runs as a hash join (`core/explain/explain_render_nodes.go:245`).
- **Whether a condition can raise an error is answered nowhere,** although the caution is meant to protect errors.

**One more condition beside the key [M].** `select count(*) from a, b where a.team = b.id and …`, 300 rows each. PostgreSQL needs at most 600 pairs in every row.

| Condition | Pairs | Rows kept | Peak MB | Pairs without `blocked` |
|---|---:|---:|---:|---:|
| none; on the left table; on both tables; `b.id <> 1` | at most 599 | at most 300 | 2.4 | at most 599 |
| on the right table: IS NOT NULL, IN list, LIKE, `+`, COALESCE, a function | 90,000 | 90,000 | 954 | 599 |
| on no table: `1 = 1`, `now() > …` | 90,000 | 90,000 | 954 | 599 |
| a subquery, written first | 90,000 | 90,000 | 954 | 599 |
| a subquery, written last | 90,000 | 90,000 | 954 | 90,000 (AND not split) |
| the same conditions in ON | 90,000 | 300 | 2.4 | — |

So whether `is not null` costs nothing or everything depends on which table is written first.

**The place decides too [M].** The same join on plain `int` keys needs 599 pairs at the top level and 90,000 in a derived table, view, UNION arm, scalar or IN subquery, inside a CTE, or beside an unrelated CTE. The cause is `s.hashOwner == nil` in `associationContext`, a pointer to the owner of a subquery cache, which `nested` always sets (`exec/query_stage.go:110`). With FOR UPDATE placement is skipped altogether (`exec/query_open.go:242`).

### 2.2 What is kept

- `joinRunner.emit` appends every joined row at full width (`exec/query_join.go:259`). Nothing removes one before the statement ends. A filter above it only selects (`exec/query_nodes.go:449`).
- **Hardly any reader needs those rows [M].** A log of every read of an older joined row over the focused tests found only: sort, window, the right input of another join, and the recheck after a lock wait, which needs the inputs and not the joined row. A scroll cursor does too (read, `core/sql_cursor_hold.go:168`). Whether a reader needs older rows is known when the plan is opened. No case was found that is known only later.
- **The store is a chain, not one place.** Derived tables (`exec/query_derived.go:10`), views (`exec/view_producer.go:111`), CTEs (`exec/query_cte.go:97`) and UNION ALL (`exec/query_set.go:534`) each copy their rows, although one reader goes through them once. A fix in the join alone moves the peak up by one operator.
- **DML keeps candidates.** UPDATE, DELETE and MERGE keep every matching pair before the first lock: 160,000 entries for 400 targets, 205 to 281 MB **[M]**.
- **Constant factors.** A value takes 272 bytes. `count(*)` over a join stores all columns and reads none. Growth by doubling (`exec/flat_growth.go:12`) reaches 2.2 to 3.4 times the kept bytes, and its copy cannot be cancelled: 1.1 s for 1 GB **[M]**.

| 400 rows each, 160,000 pairs [M] | Rows kept | Peak MB | PostgreSQL: hash and sort MB |
|---|---:|---:|---:|
| rejected in ON | 0 | 0.2 | 0.0 |
| rejected in WHERE, HAVING, by DISTINCT, inside EXISTS | 160,000 | 478 | 0.0 to 2.0 |
| rejected above a derived table | 160,000 twice | 679 | 0.0 |
| `order by a.id + b.id limit 1` | 160,000 | 478 | 0.0 (top-N) |

### 2.3 Repeated work

- A subquery opens a new state and plan for each outer row (`exec/query_subquery.go:221`). A correlated EXISTS over 400 rows tests 80,600 rows, PostgreSQL 400 pairs. A comma join inside one is cubic: 864,060 pairs for 120 rows, PostgreSQL 240 **[M]**.
- Uncorrelated `<= ALL` and `< ANY` over a join run the join again for each outer row **[M]**.
- LATERAL scans its input for each outer row, with every kind of key **[M]**.

### 2.4 The causes

| Code | Cause | Root |
|---|---|---|
| KEY-TYPE | equality with a conversion, an expression on the right, or unlike types is no key | a key is one shape on a list |
| ON-RESIDUAL | a further conjunct in ON disables the hash | the whole ON or nothing |
| AND-UNSPLIT | an AND with a subquery is not split | a flag made for literals reused for placement |
| BLOCKED | one unplaced conjunct holds back the others | a refusal switches off its neighbours |
| STATEMENT-GIVES-UP | placement is refused for the whole statement | the admission of one feature reused for another |
| TEXT-ORDER | unconnected inputs are joined first | order is never chosen |
| KEY-IN-OR | the key stands in every branch of an OR, or each branch has its own | no rule looks into an OR |
| NO-KEY | there is no equality | pairs are unavoidable, storing them is not |
| FILTER-ABOVE | rejected pairs are stored before the filter sees them | stores are implicit |
| KEEPS-OUTPUT, SUBQUERY-COPY, FULL-SORT | rows are kept without a reader that needs them; a sort under LIMIT keeps everything | stores are implicit |
| PER-ROW | an inner query is run again from the start | nothing is kept between openings |
| WIDE-ROW | a value takes 272 bytes, unread columns are stored, and stores grow by doubling | constant factors on top of the others |
| DML-LOOP, DML-CANDIDATES | DML has loops of its own and keeps all pairs | conditions never reach a join |
| SUBQUERY-FENCE, NOT-DERIVED | a condition is not offered to a plain derived table (`exec/restriction_pushdown.go:271`); a constant is not carried over an equality | placement stops at a subquery |
| NULL-SCAN | `> ALL`, NOT IN over rows with NULLs and `= ANY (ARRAY(SELECT …))` read the whole kept list for each row | beside joins: a list is searched, not looked up |
| SORTED-GROUP | with `enable_hashagg = off` grouping and DISTINCT compare a row with every group found so far | beside joins: a setting chooses a quadratic algorithm |

One sentence covers the first seven: **the engine asks "is this whole shape proven safe?" where PostgreSQL asks "where is the lowest place for this one condition?"**

## 3. Semantics

### 3.1 What PostgreSQL does

Measured on PostgreSQL 18.6: 291 cases under up to 48 combinations of planner settings and sizes. 256 gave one outcome everywhere ("fixed"); 35 depend on the plan. "Fixed" means equal in every configuration tried; it is no proof. READ COMMITTED, and 25 more cases under REPEATABLE READ.

**PostgreSQL never asks whether a condition can fail.** It places each conjunct by the inputs it reads. The error for a row without a partner then comes by itself, and no key has to be held back for it. These rules are adopted:

| Rule | Text |
|---|---|
| **P1 Place** | A conjunct runs at the lowest place that has all inputs it reads, reads inside its subqueries included. Risk of an error and volatility do not change the place |
| **P2 Keys first** | At a join the keys are tested first. Every other conjunct there sees only pairs with equal keys |
| **P3 Order** | At one place: cheaper conditions first, subqueries last, written order among equals |
| **P4 Outer** | ON of LEFT: conjuncts on the nullable side at its input, those on the preserved side at the join. ON of FULL: all at the join. WHERE: conjuncts on a preserved side at its input; a strict one on a nullable side reduces the join; others above it |
| **P5 No input** | Not volatile: once, before the join. Volatile: once for each pair that passes the keys |
| **P6 Volatile equality** | is not a key |
| **P7 Barrier** | A conjunct does not pass a `security_barrier`, MATERIALIZED, OFFSET or LIMIT. The keys still go into the join above |
| **P8 Unknown** | Nothing known about the reads: it reads every input in its scope and runs after all other conditions there. It never holds back another conjunct |
| **P9 Freedom** | Where PostgreSQL depends on its plan, take the bounded and cheapest path |

**Too late is safer than too early.** A condition evaluated later than in PostgreSQL can lose an error but gives the same rows, as long as it does not cross an outer join. Evaluated earlier it can fail a query that works on PostgreSQL. That is why P8 is late.

### 3.2 Situations

| Situation | PostgreSQL | stuntgres today | Least restriction |
|---|---|---|---|
| WHERE condition on one input fails for a row without a partner | 22012, fixed without an index on that key; with one it depends on the plan | same | P1 |
| the same in ON of an inner join; a one-sided scalar subquery | 22012, fixed | **returns the row** | P1; ON and WHERE of an inner join are one list |
| fails only for a pair with different keys, in ON | no error, fixed | **22012** | P2 |
| a cheaper condition written later excludes the row | no error, fixed | **22012** | P3 |
| the other input is empty | depends on the plan | — | P9: an empty input may end the join |
| `1 / 0 > 0` alone; a failing parameter condition in a generic plan | 22012, fixed | same; **no error** | P5 |
| LEFT JOIN, ON condition on the preserved side fails, no partner | null-extended, fixed | same, but 22012 when it is written before the key | P4 |
| an expression in a view over a join fails only for a row that no outer row asks for; the view is read in a subquery by a key | no error where the key goes into the view | **22012** | the key inside; an error in a filling without it is not the statement's (§ 5.6) **[M]**. Under a grouping, DISTINCT or another operator as today |
| an expression in a view over a join fails only for a row that comes after the one at which EXISTS or LIMIT stops | no error | no error | no error: only a row that was asked for can raise one (§ 5.6) **[R]**. The last prototype raised 22012 at n = 40 |
| volatile condition on one input: 5 rows, 3 pairs | 5 calls, fixed | **3 calls** for the left input | P1 |
| volatile function in the only equality | every pair is tested | same | P6 |
| NULL keys; `(a, b) = (c, d)` with a NULL field | no match; LEFT and FULL keep the row | same | a NULL key is not inserted, the row stays |
| `IS NOT DISTINCT FROM` | NULL matches NULL; compared pair by pair | same | may be a lookup: better than PostgreSQL |
| int, numeric, float mixed; NaN; 0 and −0; 1.0 and 1.00 | equal by the operator | same rows | the key must agree with the operator; each side keeps its own value |
| `char(n)` with `char(m)` or `varchar`; with `text` | trailing blanks ignored; those of the text count | same rows | hash after the analyzer's casts |
| nondeterministic collation | hashed with the collation of the operator | cannot be created here (no ICU) | no key if there is no such hash; it costs only itself |
| FOR UPDATE over a join | locks only rows of the result; after a wait all conditions run again with the same partner | same | the lock stands above the join and its filters |
| the same, LEFT JOIN, the partner is lost after a wait | row returned, null-extended | **row dropped** (`exec/query_locks.go:325`) | recheck by join kind |
| REPEATABLE READ, a result row was changed | 40001, also for DML; nothing for rejected pairs | same in all 50 runs | rejected pairs need no version |
| UPDATE FROM, DELETE USING, MERGE: a condition on both inputs fails for the third pair | earlier targets were changed, then 22012 | nothing changed before | pair by pair (§ 5.7) |
| a policy or `security_barrier`, and a user condition that is not leakproof | the policy first, fixed | same | a security level in P3 |
| the policy fails for a row that a cheap leakproof condition excludes | no error, fixed | **22012** | leakproof and cheap before the policy |
| FULL JOIN without a key that can be merged or hashed | 0A000 | 0A000; also for row equality and citext, which PostgreSQL accepts, and for joins that WHERE reduces | § 5.3 |
| row order without ORDER BY | depends on the plan, 3 to 8 outcomes | left order, then right order | none; stable here for unchanged plans |

### 3.3 What the present caution protects

Each flag was removed alone and the focused tests were run **[M]**. A green run proves little, so a flag goes because of PostgreSQL's measured behaviour, not because nothing failed.

| Code | Protects | With the design |
|---|---|---|
| `blocked` | the error of a one-sided condition for a row without a partner; one real test | the condition runs at its input and raises there |
| `QueryRight` | real for constant folding in FULL JOIN legality; nothing in placement | kept there, removed from placement |
| `generalized`, the lazy key memo | an expression key is not evaluated for an empty right side or after a NULL key; one real test | the step builds when its first row arrives, and a NULL key ends the row |
| `CorrelatedRight` | a LATERAL side has no shared hash table; one real test | a fact of the plan (`DependsOn`), not a flag |
| `keyed`, `ordinary`, `plainOnly`, `NoJoinAssociation`, `associationContext` | their own shape, or nothing that a test shows | removed |
| `retainsQueryIdentity` in the filter (`exec/query_open.go:242`) | row locks; no test shows it | removed after two-session lock tests exist |

Two outcomes stay different. `… where a.team = b.id + 1000 and a.id in (select 1 / (id - 1) from b)` raises 22012 in the design, because the IN reads one input and runs there. PostgreSQL and today's engine return no row for that data; PostgreSQL raises it in 41 of 48 configurations of a similar case, so its plan decides. And after a lock wait PostgreSQL keeps the inner row of an EXISTS and may drop a row that stuntgres returns.

## 4. Review of the algorithms and structure

| Part | Verdict | Why |
|---|---|---|
| Execution model: `Stage` with random access (`exec/query_stage.go:171`) | **replace** by a cursor that lends its current row | the store exists because the interface offers index access, not because readers need it |
| Nested loop | **change:** only as the way to test candidates; stores nothing | pairs are sometimes unavoidable, their memory never is |
| Hash join | **change:** keys plus residual, expressions on both sides, several alternatives | whole ON or nothing, a plain column on the right, one type |
| Build side: always the right input | **change:** a bounded input is stored where it is added; a join only as the side that ends first, or within a budget | for a table the smaller side is a constant factor; for a join it changes the power |
| Several inputs: nested runners, each storing its output | **replace** by steps over one row buffer | a step stores a bounded input, or of a join the side that ends first, and never the result of the step before it |
| Joins without equality | **change:** no store; a sorted build side for ranges | PostgreSQL uses an index there or compares pairs |
| Join order: text, with a proof for catalog tables | **replace** by a rule over connections | exact costs change a factor, a product changes the power |
| Placement: `Restrict`, `JoinLeftRestriction`, `JoinExpressionSides`, `mapAssociationScalar`, `moveCTEPredicates` | **replace** by one owner | § 2.1 |
| Barrier rules of `exec/restriction_pushdown.go` | **keep** as the test of whether a subquery takes a condition; drop the gate `needsRestriction` | they follow PostgreSQL; the gate leaves out the plain case |
| `initializeJoinEquality` | **keep** its effect, error 42P22 at open | an error rule |
| FULL JOIN legality | **keep** as an error rule, asked after reduction, with PostgreSQL's method flags | § 5.3 |
| EXPLAIN | **change:** print the steps that run | § 2.1 |
| Row format, 272 bytes for a value | **keep** here | a constant factor, a change in `internal/sqltype`, independent of joins |
| Aggregate, DISTINCT, set operations | **keep** the algorithm, **change** the input to one row at a time | their state is groups or distinct rows |
| Sort | **change:** own store with the needed columns, top-N under LIMIT | the only reader of a join that needs all rows at once, with window |
| Window; CTE read more than once | **keep** the store, narrowed | inherent |
| Derived table, view, CTE read once, UNION ALL | **change:** pass rows | one reader, once |
| Subquery and LATERAL for each outer row | **change:** reopen and keep what does not change | § 5.6 |
| IN over a subquery without a hash set | **change:** probe the kept result with the same key definition | the binder's own test misses some cases (`analyze/query_subquery_bind.go:209`) |
| Row lock | **keep** the algorithm; it passes its new row on instead of writing into a child's store (`exec/query_locks.go:525`) | § 5.5 |
| Seven DML loops | **replace** by the one join | § 5.7 |

**How PostgreSQL stays bounded [M].** It keeps only what a node needs: the smaller hash side with the needed columns, `Materialize` where an inner side is read again, a top-N heap under LIMIT (25 kB for 200,000 rows). Rejected pairs are never stored: 4,000,000 pairs of two skewed inputs used 63 kB. Beyond `work_mem`, 4 MB for each operator, it spills; no query failed for lack of it, down to 64 kB. What fits an in-memory engine: no store without a reader, needed columns only, explicit materialization, top-N. Hash batches and external sorts need a disk. `work_mem` as a hard limit does not fit, because PostgreSQL would succeed there. Today the setting is accepted and has no effect (`settings/resource.go:57`).

## 5. The design

A **block** is one SELECT level with its FROM tree and WHERE. A **join input** is a leaf of that tree: table, derived table, view, CTE reference, function, VALUES, LATERAL item, or a whole outer join. A **region** is a maximal group of inputs joined by inner joins in any syntax. A **prefix row** is the row of the inputs joined so far. A **part** is anything that can be opened: a block, an input, a subquery. An input is **bounded** if its kind guarantees that it returns no more rows than the tables, VALUES lists and stores that it reads hold together. Everything else is a **unit**, such as a join. Some units **hold their rows themselves** before a step sees one, such as a function in FROM or a DISTINCT over a join. The table in § 5.2 says what each kind is. A step that adds a unit is a **race**: it reads both sides in turns and keeps the one that ends first. The **budget** of a unit limits how many of its rows may be stored before that is known (§ 5.5).

### 5.1 The invariants

| | Rule | Why a shape that nobody listed still gets it |
|---|---|---|
| **I1** Rows pass | An operator hands on its current row and nothing else. A store belongs to the reader that reads rows again, receives only rows that everything below accepted, and holds only the columns that the reader demands | A join has no place to put a row: a cursor has no access by index. A new operator can at worst store its own input once. What is missing from the list of stores has no store |
| **I2** Conditions one by one | A conjunct runs at the lowest place that has what it reads. Unknown reads mean "everything": it runs last, at the top of its region. No rule looks at two conjuncts, except that the lookups of one step are collected | The answer to "what does it read" is total. The planner receives the block and nothing about the statement, the nesting, the CTEs or the row marks, so no context condition can come back |
| **I3** Candidates from lookups | Every conjunct of a step offers a *cover*, derived by one rule over AND, OR and comparison. The candidates of a prefix row are the union of the hits. A type gets lookups when it has a hash or an order | No rule looks at the form of either side of a comparison. A new way to write alternatives needs no rule if it is made of AND, OR and comparisons. A miss costs one conjunct its lookup and nothing else |
| **I4** No product while a connected input is left | Written order, except that an input reached by a lookup goes first, then one connected by any other conjunct, then an unconnected one, and among these one with a filter. A unit is ordered like a table | The order is computed from I2 and I3 alone. All syntaxes become inputs and conjuncts of one region first |
| **I5** Keep what does not change | A part that is opened again keeps every piece that reads nothing that changed and is not volatile, a unit within its budget (§ 5.6). For a reader that may stop early nothing is computed before it is asked for, and what is there is kept as far as it came. An outer row is one more joined input | No shape of subquery is recognized or rewritten. The question "what does it read from outside" has an answer for anything |
| **I6** One owner for each question; "unknown" is the slow answer | see below | A design that only widened today's lists would answer "refuse", and a refusal stores pairs |
| **I7** A join is not stored to be joined | The rows that a join step holds are either a bounded input, or a unit that holds its rows itself, for a reader that reads every row, or, where another unit is added, at most the smaller of the two sides plus the larger of that side and the budget of the unit, plus one row (§ 5.5). A kept join stays within its budget, plus one row. An operator that holds rows (sort and window too), or a UNION ALL, over a unit, in a part that is opened again, is kept whole, once; under a reader that may stop early only as far as it was asked for. § 6.3 names what functions, recursive CTEs and operators hold | Whether an input is bounded is answered by the table of kinds, and a kind without an entry is a unit. The other bounds follow from the loop of the race, which counts rows and knows nothing about its sides |
| **I8** Kept rows belong to what they were computed under | A store that is kept from one opening to a later one carries the values of the outer columns that this piece itself reads, at any depth, and the outer keys that were inside it. A later opening uses its rows only if both are identical as stored, which is more than equal by an operator: 1.0 and 1.00 are equal, but not their text. Else they are dropped before the part gives its first row. A store that points into the rows of another one is dropped with it. This holds for every store below a part that is opened again, at any depth | It is checked in one place, where a store is opened, and not in each kind of store. A new kind of store cannot leave it out |

| Question | Owner | Answer for the unknown | What that costs |
|---|---|---|---|
| Which inputs does a condition read? | `Describe` | all of its region | it runs last, as a residual |
| What does a part read from outside? | `Outside` | everything | the part is built again at each opening |
| Can this comparison be looked up? | `KeyFor` | no | a scan of the input that stores nothing |
| What is the key of this value? | the mapping of `KeyFor` | cannot say | the row is a candidate for every probe |
| Volatile? Leakproof? | catalog flags through `Describe` | volatile; not leakproof | it runs later, nothing is kept, no index probe below a policy |
| Is it untrue for a null-extended row? | `Describe` | not known to be | the outer join is not reduced |
| Who needs rows again? | the callers of `materialize` | nobody | no store |
| Can this input return more rows than what it reads holds? | the table of kinds, through `Plan` | yes: a unit | it is stored only as the side that ends first, or within its budget |
| Does the reader read every row? | the reader, in `Demand` | it may stop early | the first row of the prefix is matched before the prefix goes on, within the unit's budget; in a part that is opened again nothing is computed ahead |
| Where are a conjunct's columns? | the window of its owner (§ 5.3) | none: a difference from the binder's record is an internal error at plan time | the statement fails before a row is read |

This is no claim of completeness. The derivation knows AND, OR, NOT, `IS TRUE`, `IS FALSE` and the comparison forms. That is a list too, but of the connectives of the language and not of query shapes, and a missing entry never costs memory or a neighbour. What has no cover is in § 6.3.

### 5.2 The owner of conditions

One module in `plan`, four functions. No caller classifies an expression or a plan part itself.

```go
func Plan(b Block) *Region                       // total; once after binding; part of the frozen plan
func Describe(e Expr, s Scope) Facts             // total; unknown kind → reads all inputs and everything outside
func Outside(n Node) Outer                       // total; what a plan part reads that it does not produce
func KeyFor(op Operator, l, r Type, c Collation) (Key, bool)

type Facts struct {
    Reads     InputSet // inputs whose columns e reads, at any depth, through subqueries
    Outer     Outer    // outer frames, or All
    Volatile  bool
    Cost      int      // sum of procost; a subquery is above every expression without one
    Level     int      // security level; lower for a policy or barrier condition
    Leakproof bool
    Rejects   InputSet // inputs for which e cannot be true when all their columns are NULL (§ 5.3)
}
type Conjunct struct { Expr Expr; Owner Node; Facts Facts } // made only by Plan
type Region struct {
    Inputs []Input     // written order
    Gates  []Conjunct  // read no input, not volatile
    Steps  []Step      // physical order
}
type Input struct {
    Node      Node
    Unit      bool       // from the table of kinds; true for a kind without an entry
    OwnRows   bool       // from the same table: a unit that holds its rows itself
    DependsOn InputSet   // only for a dependent input: the inputs it reads; all inputs written before it if that is unknown
    Outside   Outer      // decides whether the input is kept, never the order
    Filters   []Conjunct // read only this input and no outer frame
}
type Step struct {
    Input    int
    Kind     JoinKind
    Form     Form          // what the step stores (§ 5.5): Added, Sides or Opened
    OnlyUnit bool          // only the rows of the input, not those of the prefix, can carry the access
    Access   []Alternative // empty: every row of the input is a candidate
    Residual []Conjunct
}
type Alternative []Lookup // all of them hold: one compound key
type Lookup struct {
    Probe, Build Expr // Probe reads nothing of the added input, Build nothing else
    Each         bool // Probe is an array; each element is one probe value
    Key          Key  // equality or range
    NullsEqual   bool
}
```

- **One table of kinds.** Every type of expression and of plan node has an entry: its children, what it reads itself (nothing; a slot; a value of an outer level that is no column; everything), and for a plan node whether it is bounded, a unit, or a unit that holds its rows itself. **A type without an entry reads everything and is a unit.** Today `ExpressionChildren` (`plan/expression_walk.go:17`) returns nothing for an unknown type; that default must turn.
- **Outside reads need one owner [M].** The second prototype found them by a walk of its own and was wrong three times, each time with wrong rows: a grouped, aggregated or window value of an outer query is no column; a LATERAL item in a parenthesised join reads items before the kept part; a foreign scan exports the whole outer row at run time and the plan does not show it (`exec/foreign_scan.go:224`). An existing unit test found the third, 26,800 random queries did not. A recursive CTE reads what its arms read, without its own worktable. "Everything" remains the answer for foreign scans, for a recursive CTE with SEARCH or CYCLE, and for any kind without an entry; § 6.3 says what that costs. TABLESAMPLE reads what its arguments read. Volatile is not a read: it decides keeping apart (§ 5.6). A reference to an outer CTE reads that CTE and not the current outer row.
- **Bounded or unit.** The second column is all that a step knows about its input. Beside it only the reader counts (§ 5.5).

| Kind of plan node | Is |
|---|---|
| table scan, also with TABLESAMPLE; VALUES; scan of a CTE that is stored because it is read more than once; worktable, foreign and catalog scan; aggregate without GROUP BY | bounded |
| function in FROM; recursive CTE that is read once | unit that holds its rows itself |
| aggregate with GROUP BY, DISTINCT, UNION, INTERSECT, EXCEPT | bounded if its inputs are, else unit that holds its rows itself |
| sort, window | bounded if its input is, else unit. It holds rows too, but is added like a join, for the sake of the row order |
| filter, projection, LIMIT, row lock, derived table, view, CTE read once | what its input is |
| UNION ALL | bounded if all its inputs are, else unit; one that holds its rows itself if every unit below it does |
| join of any kind; a select list with a set-returning function; **a kind without an entry** | unit |

- No operator makes a unit bounded: DISTINCT over a join can return every pair.
- GROUPING SETS, ROLLUP and CUBE return at most one row for each grouping set and input row. That can be more than the table has, by a factor that stands in the text.
- **A CTE that is read in a part that is opened more often than the block that defines it counts as read more than once** and keeps its store. As a unit it would run again, and `with t as materialized (select b.id, random() as r from b, c)`, read in a subquery, would show each outer row other values; PostgreSQL and today's engine show all of them the same **[M]**.

- **"Reads everything" never decides the order [M].** `DependsOn` is empty unless the input is dependent: written LATERAL, a function in FROM whose arguments read another input, or the right side of a join that the binder marked as reading its left side. SQL gives no other input the name of a neighbour. A dependent input whose reads are unknown depends on all inputs written before it and on none after it. So an unknown input has a place in every order, and one that is not dependent is built once in a block that is opened once.
- **Readers:** the executor runs `Steps`, EXPLAIN prints them, FULL JOIN legality asks for the cover of ON, DML passes a block whose first input is the target, and the access path of a table receives its `Filters`.
- **Not owned:** what an index method, a foreign server or partition pruning can do with a conjunct. They receive single conjuncts, so a refusal there costs one optimization at one input.

### 5.3 Placement

ON conjuncts of the inner joins of a region and the WHERE conjuncts above it are one list. Every AND is split. Nothing is split inside OR, NOT or CASE. An equality between two `ROW(…)` is split like an AND; a composite column is one value and is not, because `(1,NULL)::cmp = (1,NULL)::cmp` is true **[M]**.

| The conjunct reads | Place | Rule |
|---|---|---|
| no input, not volatile (outer frames allowed) | **gate:** once for each opening, before any input is read | P5 |
| one input, no outer frame | **filter of that input,** also if it can fail, is volatile or contains a subquery | P1 |
| one input and outer frames | **that input's step:** lookup or residual | P1, I5 |
| two or more inputs | the step that adds the last of them: lookup or residual | P1, P2 |
| no input, volatile | residual of the last step | P5 |
| unknown | **the last residual of the last step,** after all others, also if the block has one input; never a filter. One that a policy or barrier brings stays a filter of its own input, the last of its level | P8 |
| equality with a volatile side | residual | P6 |

**One exception, for volatile filters in a block that reads outer frames [R].** There a volatile filter of the highest security level is not a filter of its input but the first residual of that input's step, so it sees only the rows that a lookup reaches. Without this rule `exists (select 1 from b join c on b.id = c.id where b.x = a.x and f(c.x) >= 0)` calls `f` 600 times, where PostgreSQL calls it 140 times and today's engine 20 times **[M]**. PostgreSQL's count depends on its plan there, so P9 applies. Functions in PL/pgSQL are volatile unless marked otherwise, so the shape is not rare. An unknown conjunct needs no exception, because it is never a filter. Together: in a block that reads outer frames, what an input stores does not depend on a conjunct of the user that is volatile or unknown. `exists (select 1 from b y where y.id = a.id and y.x + random() > 0)` takes 203 and 803 pairs and evaluations at n = 100 and 400 with this rule and 5,462 and 81,812 without **[M]**; for a block with several inputs it is [R].

**Order at one place:** lookups; then (effective level, cost, written position), where a leakproof conjunct has the lowest level. This is a rule about work and not only about which error is seen: without it a subquery ran before a cheap filter and `not exists` over a join did not finish at n = 400; with it that takes 2,001 evaluations **[M]**. It is also the security rule: a user condition that is not leakproof never sees a row that a policy hides **[R]**.

**Outer joins** are one input of the region around them and have a step of their own:

| Conjunct | Place |
|---|---|
| ON, only the nullable side | filter of that side |
| ON, only the preserved side | the step: it decides the match and removes no row |
| ON, both sides; every ON of FULL | lookup or residual of the step |
| ON, no input, not volatile | once for each opening; if not true, no pair matches |
| ON, unknown | residual of the step, before null extension |
| WHERE, only the preserved side | handed to that side |
| WHERE, or ON of an inner join above, that rejects the null-extended row | the join is reduced and its inputs join the region around it |
| WHERE, other | filter above the outer join, after null extension |

**When does a condition reject the null-extended row?** A wrong yes turns an outer join into an inner one and loses rows without an error. So it is computed and not read off the form: with all columns of the input set to NULL, which truth values can the conjunct have? It rejects the input if TRUE is not among them. In 2,294 random conditions that reject by these sets none was wrong **[M]**.

| Form, for columns of the input | Values |
|---|---|
| a strict function, or a strict operator on two plain values, over such a column, directly or through others | NULL |
| `col IS NULL`; `col IS NOT NULL` | TRUE; FALSE |
| `x = ANY (arr)` | NULL if `arr` is of the input; FALSE or NULL if only `x` is, because the array can be empty |
| `x <> ALL (arr)` | NULL if `arr` is of the input; TRUE or NULL if only `x` is |
| `ROW(…) = ROW(…)`; `<>`; `<`, `<=`, `>`, `>=` | the AND of its fields; the negation of that; NULL if a first field is of the input, else all three |
| NOT, AND, OR, the six truth tests | by their tables |
| anything else | all three |

So `(c.x = 1) IS TRUE` rejects, and `NOT ((c.x <> 1) IS TRUE)` does not.

**Derived tables, views and CTEs read once** are offered their filters, and the inner block places them by the same rules (P7). The barriers of `exec/restriction_pushdown.go` stay. A refusal leaves the filter above, and the lookups of the outer join do not depend on it. This replaces `moveCTEPredicates` (`analyze/query_cte_fold.go:77`).

- A conjunct that reads a unit and an **outer frame** goes into the unit only if the unit runs again at each opening: it is past its budget, or it has a volatile part and is never kept (§ 5.6). It becomes a lookup if it reaches the unit's first input, else a filter of the input that it reaches. **It never moves an input.** The input is found by walking the conjunct through the select lists, not by a trial plan.

  Inside the unit it is an **outer key**. It passes select lists, at any depth, to the column or expression that the output is. One on an output that is volatile, set-returning or a subquery stays above and does not hold back the others. It passes no grouping, DISTINCT, set operation, sort, window, LIMIT or other barrier; there it stays above, as a residual.
- A conjunct that compares a unit with a **neighbour in the region** is not offered. A unit is never opened by a neighbour's key; § 7 has the numbers.

**Row security and lookups.** A row enters a build side only after the filters of its input, the policy among them, so any comparison may be a lookup there. An index compares the key before the policy has run. **An input with a condition of a lower level is probed through an index only if the comparison is leakproof;** otherwise the build side is hashed or sorted. PostgreSQL decides the same.

**Columns of a conjunct.** The row of a join is `left ++ right ++ merged`, and ON is bound with slots from its own join's left edge, so slot 4 can mean two columns in two conjuncts of one block. A conjunct is evaluated on a window of the block's row buffer that starts at the offset of its owner, and is never rewritten.

- A wrong offset gives wrong rows without an error in 7 of 36 FROM shapes **[M]**. So the plan resolves every column through the window and compares it with the source that the binder recorded; a difference is an internal error at plan time. That stopped 8 of 8 wrong shapes and all 99 wrong random queries, and never fired without a mutation **[M]**.
- The binder does not record the source today. One pointer for each written FROM item, about 30 lines, was tried on 52 shapes **[M]**. Column references (`view/rule_rewrite.go:67`, `:109`, `:157`) and joins (`:342`) made by the rule rewriter have none; it has to stamp them. `stored/remap_view_query.go:356` copies a `JoinNode` field by field.

### 5.4 Lookups and covers

`B` is the added input; everything else that is known (joined inputs, outer frames, constants) is the probe side. The rules are tried from the top:

```
cover(c):                                    -- none, or a list of alternatives
   c reads only B, not volatile:           [[TRUE = c]]      -- the rows of B for which c is true
   c reads nothing of B, not volatile:     [[c = TRUE]]      -- where true, every row of B is a candidate
   l = r, l IS NOT DISTINCT FROM r:        [[equality]]      -- KeyFor exists, no side volatile, one side reads
                                                                only B, the other nothing of B
   l < r, l <= r, l > r, l >= r:           [[range]]         -- the same, and KeyFor has an order
   x BETWEEN lo AND hi:                    as x >= lo AND x <= hi
   x IN (e1, …), x = ANY (array[e1, …]):   as x = e1 OR …
   x = ANY (arr), x reads only B:          [[equality with Each]]
   ROW(l1, …) = ROW(r1, …):                as l1 = r1 AND …
   ROW(l1, …) < ROW(r1, …):                [[range on the row value]]
   NOT c, c IS FALSE:                      cover⁻(c)
   c IS TRUE:                              cover(c)
   c IS NOT TRUE, c IS NOT FALSE,
   c IS [NOT] NULL, c IS [NOT] UNKNOWN:    none              -- true for a NULL as well, or for both values
   c1 AND c2:                              one has a cover → that one; one has a single alternative → joined to each
                                           alternative of the other; both have several → the one written first
   c1 OR c2:                               the alternatives of both, if both have a cover
   anything else:                          none

cover⁻(c):                                   -- the pairs for which c is FALSE; NULL is not FALSE
   c reads only B, not volatile:           [[FALSE = c]]
   c reads nothing of B, not volatile:     [[c = FALSE]]
   l op r with a negator, both strict:     cover(l negator r)   -- = and <>, < and >=, > and <=
   l IS DISTINCT FROM r:                   cover(l IS NOT DISTINCT FROM r)
   x <> ALL (arr):                         cover(x = ANY (arr))
   NOT c, c IS NOT TRUE:                   cover(c)          -- false exactly where c is true
   c IS NOT FALSE:                         cover⁻(c)
   c IS TRUE, c IS FALSE,
   c IS [NOT] NULL, c IS [NOT] UNKNOWN:    none              -- false for a NULL as well, for both values, or only for a NULL
   BETWEEN, IN, = ANY (array[…]),
   ROW(…) = ROW(…):                        written out as in cover, then by the next two lines
   c1 AND c2:                              the alternatives of cover⁻(c1) and cover⁻(c2), if both have one
   c1 OR c2:                               cover⁻(c1) and cover⁻(c2) combined as cover combines AND
   anything else:                          none

access(step) := cover(AND of the conjuncts of the step)
```

- **A cover must be complete: it finds every pair for which the conjunct is true.** It may find more, because a conjunct stays a residual unless it is one plain equality that the lookup confirms itself. So a *missing* cover costs time and never a row. An *incomplete* one gives wrong rows without an error: a lost row in an inner step, a false null-extended row in LEFT and FULL. That is why there are two forms, why each asks whether NULL is among the answers, and why test builds compare every access with the scan (§ 6.2).
- **Truth tests.** `NOT ((p.x <> q.y) IS TRUE)` is true also where a side is NULL, so it has no cover; reading it as `p.x = q.y` would lose those rows. `NOT (p.x <> q.y)` is the equality. Of 4,000 random conditions 2,393 have a cover by these rules and none lost a pair; with the rule "move every negation to the leaves" 42 did **[M]**.
- **"None" and "no pair" are two answers.** None: every pair is a candidate. No pair: the conjunct is true for none, as a constant FALSE or NULL. An arm of an OR that is "no pair" adds nothing; an arm that is "none" takes the cover of the whole OR away. For AND it is the other way round.
- **NOT IN over a subquery** is `(x = y) IS NOT FALSE` and has no cover. IN-SET answers it by two facts: the set holds a NULL, and x is NULL.
- The access of a LEFT or FULL step comes from its ON only. A WHERE conjunct as a lookup into a nullable side would lose rows.
- **A range is a lookup, because its hits satisfy it [R].** On a build side sorted by the key, the rows with `build < probe` are one run. In `p.id = m.sender or p.alt < m.id` the second arm costs one probe and its matches. The rule came from a refutation, § 8.1.
- The number of alternatives is at most the number of leaves in the text. One table for each distinct list of build expressions.
- **Order of evaluation for a prefix row [M]:** the probe values that every alternative needs, where a NULL ends the row; then the one-sided conditions; then the other probe values, speculatively. An error while computing a speculative value is not raised: that row counts as a candidate for everything, and the written condition raises what the written order raises.
- Operators are found by their meaning and not by the node type: citext, isn, ltree and hstore are bound as `SelectedOperatorExpr` and not as `ComparisonExpr`.

**`KeyFor`: a table is built over keys, never over the raw values of one side.** It maps both sides into one key domain in which keys are equal **if and only if** the operator is true, and in which the order of keys, if there is one, is the operator's. "If" lets a lookup confirm an equality; "only if" makes the cover complete. A mapping raises nothing. For a value it answers a key, "equals nothing" (NULL), or "cannot say".

| Comparison | Key domain | Offers |
|---|---|---|
| one type on both sides after the analyzer's casts, with a hash in the grouping kernel: bool, numbers, text types, `varchar`, domains, bytea, date and time, uuid, inet, jsonb, enum, arrays of these | the value under the operator's collation | hash **[M]**, for bool, date, time and interval [R]; order if the type has one [R] |
| int2, int4, int8 with each other; float4 with float8 | int8; float8 | hash **[M]**, order [R] |
| name with text | text | both [R] |
| date, timestamp, timestamptz in any pair | the instant, or the microseconds without a zone, as `internal/sqltype/timezone_comparison.go:23` compares them | both [R]; PostgreSQL only merges these |
| ltree, hstore | the value | hash [R] |
| ranges, multiranges, composites and arrays with ordered elements, macaddr8, citext, isn, cube | the value; a cube with NaN "cannot say" | order [R] |
| seg, aclitem, tsvector, tsquery, `xid = int4`, box, circle, lseg, line, path | — | none **[L]** |

- **Why a common domain.** Sorting a `timestamp` side in its own order and probing it with `timestamptz` loses rows: in America/New_York on 2024-03-10, `02:50` is before `03:00` and later as an instant, and 15 of 19 value pairs are out of order **[M]**. PostgreSQL's merge join fails there with XX000.
- Capability comes from the type system. Not from ORDER BY, which refuses ranges and composites although `<` works, and not from the flags in `pg_operator`, which describe PostgreSQL and are wrong here for citext.
- **FULL JOIN legality** stays PostgreSQL's error rule and follows PostgreSQL including its refusals. It is asked after reduction, counts the equalities that stand in every alternative of the ON cover, and reads PostgreSQL's method flags instead of this engine's capability. Otherwise every type that this engine learns would silently accept more than PostgreSQL.

### 5.5 Order, the step and rows

**Order.**

```
D := the outer frames that the block reads
first:  if an input whose DependsOn ⊆ D is in class 1 or 2 through D: by "repeat"; else the first input in the text
repeat: among the inputs not yet placed whose DependsOn ⊆ D take the lowest class; in class 3 the lowest sub-class;
        among those the first in the text
   class 1: every alternative of the access between D and the input has an equality whose probe reads D
   class 2: a pending conjunct connects the input with D
   class 3: neither
      a: one of its filters is an equality with a value that reads no input
      b: it has another filter
      c: it has no filter
```

- A block whose written order is connected by lookups keeps today's plan. A range does not raise the class.
- A unit is an input like any other. The conjunct that connects it is a lookup into its rows, and its nature changes nothing in the order.
- The sub-classes decide only where a product cannot be avoided: it is taken with the input that is restricted most, as far as that is known without counting. `from a, b, c, s where a.id = b.id and c.id = s.id and s.k = 5` forms 160,800 pairs at n = 400 in text order; with the rule all 24 orders of its FROM list are linear **[M]**.
- Outer frames count as joined, so in a subquery the input that the outer row reaches starts. Outer joins are fences unless they are reduced.

**What a step stores.** The first input streams. For each input that is added:

| Added input | Stored | Form |
|---|---|---|
| bounded; or a unit that holds its rows itself, if the reader reads every row | the added input | Added |
| dependent (LATERAL) | nothing: it is opened for each prefix row, as the text says | Opened |
| every other unit | what the race below leaves | Sides |

```
the race of the prefix P and the unit X
each row that a side gives is kept and looked up among the kept rows of the other side; an accepted pair goes on at once
whose turn it is, one row a turn; the first line that applies:
   1. one row of P, then X while it is within its budget      if the reader may stop early, or only the rows of X
                                                              can carry the lookup; never if X is marked (§ 5.6)
   2. P                                                       if the reader reads every row and P is one bounded input
   3. P if it has given no more rows than X, else X
when a side ends: its rows stay. The kept rows of the other side have met all of them: those that nothing matched go on,
extended with NULLs, if their side is preserved; then they are dropped, and what that side still gives streams past
```

This one loop is measured for SELECT in every line and for every kind of join **[M]**.

- **What it holds:** by line 2 the prefix, a bounded input; by line 3 at most twice the rows of the side that ends first, plus one; by line 1 at most the budget plus one row of X. Line 3 can follow line 1 in one step, so together they hold at most the smaller side, plus the larger of that side and the budget, plus one row. The loop needs to know nothing about the query for that. It is no promise that the rows are few: the smaller side can itself be a large join, and what X holds itself, a sort or a function in it, comes on top (§ 6.3).
- **Line 1 is today's form with a limit:** X is stored with its lookup, and P streams. The one row of P before it protects a costly unit: where that row finds a partner early, X is not read on. That takes 2 pairs and evaluations, and with X first 2,560,001 **[M]**.
- **A unit that is to be kept (§ 5.6) is filled before the loop if the reader reads every row.** When the first row of P has arrived, X is read alone until it has ended or passed its budget; in RIGHT and FULL also when P has ended without a row. None of its rows is looked up before that. If X has ended, it is the stored side at this opening and at each later one. If it has passed its budget, its rows are dropped before any pair was formed, X is *marked*, and the loop starts with lines 2 and 3: the waiting row is the first of P, and X starts again. So no pair is formed twice. Prototype 6 first mixed filling and looking up, and returned wrong rows in seven of seven runs **[M]**. With an empty P in FULL prototype 6 filled the unit again at each opening, 45,372 pairs; by this rule it takes 2,388 **[M]**.
- **If the reader may stop early, a unit in a part that is opened again is not filled before the loop.** It is read only as far as it is asked, by the rule for such readers in § 5.6 **[R]**. That is a loop over a sequence that is remembered, and not the race.
- **An empty prefix:** in INNER and LEFT the step ends, and X is never opened. In RIGHT and FULL every row of X is a result row, extended with NULLs: X streams past, and nothing of it is stored unless it is to be kept **[M]**.
- **The budget of a unit.** A store of it is past the budget when one of two limits is passed:
  - **Rows:** 16 times the rows of the tables and VALUES lists in its text, at least 8,192. What a function or a recursive CTE will return is not known, so it adds nothing. Both numbers are measured (§ 8.4) **[M]**.
  - **Bytes:** more rows than its tables have together, and more than 256 MB of cells **[M]**. Without it 16 times two tables of 100,000 rows would allow 19 to 44 GB at the 6 to 14 KB that a kept row takes in prototype 7.
  - So the bytes end only a unit that multiplies rows. One with at most one row for each table row, such as a view that joins two tables one to one, or a large table to a small one, is kept at any size, as today **[M]**. Its memory is linear in the table rows; § 6.3 has the size.
  - **The memory really taken is larger by a constant factor.** Until BLOCK-STORE it is 5 to 11: a unit that passed 256 MB of cells at 98,690 rows held 1,369 MB **[M]**. After it at most 1.2, and 16 bytes for each row and key table [R]. A limit for the whole statement, if the user wants one (§ 10), would count what is really taken.
- **A unit that holds its rows itself is stored where it is added if the reader reads every row, and raced if the reader may stop early.** **[M]**; EXCEPT and the order of INTERSECT [R]. A race saves no memory there, because the rows are held in any case: 1,030 MB either way for a function, 374 MB either way for a DISTINCT over 160,000 rows. It only loses PostgreSQL's row order: in 65 of 160 joins of a table with a function, and in 17 of 38 queries without ORDER BY each over a DISTINCT and over a grouping. A UNION has another order than PostgreSQL in all 38 either way, and stored it keeps today's. **A sort and a window over a unit are raced under every reader:** the race has PostgreSQL's order in 22 more of 38 queries each, and the peak is the same either way **[M]**.
  Under a reader that may stop early the race is needed. The rows of a function and of a recursive CTE count 0 in a budget, so of such an input alone line 1 reads at most 8,193 rows ahead: `with recursive t(n) as (select 1 union all select n + 1 from t) select 1 from a join t on t.n = a.id limit 5` ends after 5 pairs, where today's engine and prototype 6 do not end **[M]**. A function whose arguments read another input is dependent. Every other unit is raced under every reader.
- **Past the budget memory wins and time gives way.** X is no longer read ahead, and line 3 decides. Under LIMIT the step then costs at most what it costs without its LIMIT. If only X can carry the lookup and P ends first, the lookup is given up and the pairs are scanned. § 6.3 names both.
- **A reader reads every row** if its own code never stops before its input has ended: a sort, an aggregate, a store, a statement that writes what it reads, and the statement's result unless a cursor or a row limit of the protocol reads it. A filter, a projection, a derived table, UNION ALL and the stream of a step pass on what their own reader says. Every other reader may stop early: LIMIT, EXISTS, a correlated IN, ANY or ALL, a scalar subquery, and any kind that says nothing.
- **Which side is stored changes no pair and not the order of the inputs.** In outer joins and FULL both sides carry match marks while they are kept, and the unmatched rows of the stored side come when the stream has ended.
- Turns are counted in rows, never in time or work. So the same statement on the same data returns its rows in the same order every time.

**The step after that.** One loop for every kind of join, for a bounded input from the start, for a race once a side has ended. `B` is the stored side, `S` the stream:

```
B := its rows that pass its filters; one table for each distinct build list. Built when the first row of S
     arrives; if B is preserved, at the latest when S has ended
for each row s of S:
   candidates := with an access the union of the hits, in the order of B, each row once; without one all of B
   for each candidate: write it into the row buffer; test the residuals in order; if all are true pass the row on
   if S is preserved and nothing matched: pass s on, extended with NULLs
if B is preserved: when S has ended, its rows that nothing matched, extended with NULLs
```

- The scan prober is the nested loop and stores nothing. The hash prober is measured; the sorted prober is [R]. INDEX-LOOKUP-JOIN adds one behind the same seam. All deliver candidates in the order of `B`, so the prober never changes the row order.
- An empty build side ends a step without computing a probe value, for INNER only.
- Cancellation is checked for each row of `S` and each 1,024 candidates.

**A plain unit has no block.** A derived table, view or CTE read once is *plain* if its body is one SELECT over a FROM list with at most a select list on top: no DISTINCT, grouping, window, ORDER BY, LIMIT, set operation, sample, lock clause or barrier, and nothing volatile, set-returning or a subquery in the select list. `Plan` puts its steps into the region around it, as one group at the unit's place and in the unit's own order; the select list is computed after the last step of the group. A conjunct that reads only the unit joins the unit's own.

- This saves copies and allocations and decides nothing: pairs, rows, order and the stored side are the same with and without it (1,464 results **[M]**). A unit that is not recognized as plain is a block that is opened once.
- A group on a nullable side is extended with NULLs as a whole. A block that locks rows of the unit or reads `tableoid` or `ctid` keeps the block, until LOCK-RECHECK.

**Rows.**

```go
func Open(n Node, d Demand) (Cursor, Shape, error)      // Demand: the columns, and whether every row is read;
                                                        // it cannot say "keep your output"
type Cursor interface {
    Next() (bool, error)
    Row() *Row                     // lent until the next Next, Reopen or Close
    Reopen(outer Frames) error     // keeps what does not depend on the outer values
    Close() error
}
func materialize(c Cursor, cols []Slot) (*Store, error) // the only way to access by index
```

- **A lent row carries** its cells, one flag "some cell is unevaluated", the references of the table rows it consists of, and the input rows that unevaluated cells still read. Cells alone were tried and panicked in the DML tests **[M]**. A reader may replace an unevaluated cell by its value and nothing else.
- **The table occurrences of a row are fixed at open from the plan** (`QueryTreeOccurrences`, `exec/view_producer.go:70`). Today they are found at run time below a LATERAL item, which is why FOR UPDATE over LATERAL in LATERAL fails with XX000, and `tableoid` beside a LEFT JOIN LATERAL gives wrong rows **[M]**. Folded CTEs need a correction at `:79` **[M]**.
- **The store is one type in blocks of fixed size:** growth copies nothing, so the peak is at most 1.2 times what is kept, and the key tables [R].
- **Row locks.** The lock stands above the join and its filters and locks the current row by its references. A rejected row is never locked. After a wait the region runs again with each table occurrence replaced by the one row of the result, so a LEFT JOIN returns the null-extended row [R].

### 5.6 Parts that are opened again

A subquery stays "once for each outer row" in control flow. Where a lookup reaches its inputs, a run costs its matches; § 6.3 names the others.

1. The place that evaluates it keeps the opened block and calls `Reopen`. From the second opening on it keeps the plan and every bounded input that reads nothing that changed, with its tables; an aggregate, DISTINCT or set operation over bounded inputs is such an input, over a unit item 3 decides. A block that is opened once pays nothing, except for a unit that reads nothing from outside, under a reader of every row: item 3 computes it whole at the first opening.
2. An outer row is a joined input, so a conjunct that reads an input and the outer row is a lookup of that input's step.
3. **What is kept is decided by what a part reads and whether it is volatile, never by whether a lookup exists.** A kept input without an access is scanned at each opening: its stored rows that passed the filters, not the input. A table or VALUES without a filter keeps no copy of its rows, because the source serves as cheaply; its lookup tables are kept like all others. With this rule `lateral (select * from b y where a.k = 5 and y.k = 5)` takes 201 and 801 pairs and evaluations at n = 100 and 400, without it 10,001 and 160,001 **[M]**.
   The next four points are for a reader that reads every row (§ 5.5); the fifth is for every other reader.
   - **A unit that reads nothing that changed** is computed whole once, within its budget, and then kept with a table for the lookups of the block. It is filled before any of its rows is looked up (§ 5.5). Every opening reads it **[M]**. **If it passes the budget,** its store is dropped, the unit is marked, and from that opening on it runs at each opening, in its own order and with the outer key inside (§ 5.3). Store and mark live as long as nothing changes that the unit reads, also over the openings of a block further out. The bounded inputs of a marked unit keep their tables between openings, like those of every block that is opened again [R]; prototype 7 hashed them again each time. A unit with a volatile part is not kept: it runs at each opening, with the outer key inside from the first one on. That gives PostgreSQL's number of calls **[M]**.
   - **An operator that holds rows, over a unit** (grouping, DISTINCT, set operation, sort, window; also UNION ALL): its result is computed once, whole, and kept without a budget, as today **[M]**. One that reads an outer column is computed anew when that column has changed. No outer key passes it, so another run would hold the same rows again and only repeat the time. § 6.3 has the size, § 7 why no key passes.
   - **A recursive CTE defined inside the part** holds its rows itself. If it reads nothing that changed, it is computed once, and its rows stay also past the budget; then only the join or filter above it runs at each opening **[M]**.
   - If one unit is filled while another is, both budgets count.
   - **For a reader that may stop early nothing is computed before it is asked for [R].** Such a reader is EXISTS, a LIMIT without a sort below it, a correlated IN, ANY or ALL that ends at a hit, and every other one that does not say that it reads every row (§ 5.5). This replaces the four points above for plain units, operators over a unit, UNION ALL and recursive CTEs, and the point on functions in FROM below:
     - *What was computed is kept as far as it came,* with its lookup table, while nothing has changed that the part reads (I8). An opening, and each row of the prefix in it, first looks into the rows that are there, and then lets the part go on from where it stopped. So a prefix row sees each row of the part once, and none is computed twice. The end of the stored rows is not the end of the part, and the store knows that.
     - *A function in FROM* that is not volatile is called once while none of its arguments changes, and its rows are kept as far as they are asked for, without a budget. One that returns its whole result at once does so on that call. A volatile one does not follow this rule: see "Volatile parts" below.
     - *A part that reads an outer column* keeps its rows until that column changes, and then starts anew.
     - *The budget* is that of § 5.5, for a plain unit and a recursion. It can be passed only while one prefix row is on its way through the part: an earlier one that had come to the end would have completed the part within the budget. That row goes on to the end, first past the rows that are there and then past the rest, which is not stored. Then the store is dropped and the part is marked. The prefix rows after it, in this opening and in later ones, run with the part started anew, as for any marked part: the race with lines 2 and 3 of § 5.5, and the outer key inside where one passes. So each pair is formed once, and the part is computed at most once more in that opening. A recursion that costs less under today's rule stays under it.
     - *No filling beside looking up.* One loop goes through one sequence, one prefix row after the other. Prototype 6 let pairs form while the race filled the unit, and lost rows (§ 5.5).
     - *Not under this rule:* RIGHT and FULL with the part on the preserved side, which must know at the end which of its rows the passing prefix row has matched, and a volatile part, which is never kept. They run as today.
     - *The way back:* a kind of part for which this is not built, or for which it is slower than today, runs as today. So no query has to become slower, with one exception, the budget: a plain unit that passes it runs again at each opening, where today's engine computes it once and keeps it whole (n3 in § 6.3).
     - *Status.* EARLY-READERS builds it. Until then REOPEN-KEEP keeps the plan and the bounded inputs for such a reader, and a unit, an operator over a unit, a UNION ALL over units, a recursive CTE or a function in FROM there runs as before; it fills nothing and marks nothing. Measured is only filling on demand for operators and UNION ALL that read no outer column, in prototype 7e: 1 pair, as today, for EXISTS over a UNION ALL of two joins **[M]**. It had no lookup table for the rows that were there: with an equality and 400 outer rows it tested 31.9 million rows, as today, in 1.4 to 2.2 times the time **[M]**. Everything else prototype 7e filled ahead; § 6.3 has what that cost.
   - The order values of a kept store, such as those of a sort, are kept and copied with its rows. Prototypes 7 to 7c lost them once (§ 8.1).
   - **An error in the filling of a unit is not the statement's if an outer key passes into the unit [M]:** the filling computes rows that no outer row has asked for. It is dropped, and the unit runs with the key inside as if it had passed its budget. If that run raises the error too, it is real. A view over a multiplying join with a division by zero in a row outside the key returns PostgreSQL's rows for 30, 1,000 and 3,000 outer rows, and 22012 if the key reaches the row. This does not hold for a unit with a volatile part, and never for a cancellation, a memory limit if there is one, an error that ends the transaction or an internal error. Where no key passes, the error is the statement's, as today. **Under a reader that may stop early only a row that was asked for can raise an error [R].** If no key passes, it is the statement's, as today and on PostgreSQL. If one passes, it matters whether the present prefix row has already used a row of the unit, that is whether one has passed the conditions of the step. If not, the unit starts anew with the key inside, for this prefix row and the later ones, and an error in that run is real. If so, the error is the statement's, as today. No row is skipped or counted off in a new run, because with the key inside the rows can come in another order, and a wrong guess would lose or double rows without an error.
   - **A function in FROM is kept by its own rule, for a reader of every row:** it is called once if none of its arguments reads what changed, and its result is then kept whole. It is not under the budget, because a second call can return other rows (§ 6.3).
   - A kept part belongs to the place where it is read and not to its plan node: a CTE that is folded and read twice has two readers. Keyed by node, the two pushed each other's rows out, and 97,680 rows were built for 800 **[M]**.
4. **Row locks are no exception [R].** A lock clause asks two things for a row of its targets: that the row carries its identity, and that its new version is checked again after a wait. It changes nothing in what a part reads. A subquery in WHERE is no lock target and is kept by the ordinary rule. A part with lock targets is kept with the identities of its rows. Fallback: such a part is not kept.
5. A table whose keys depend on the session's zone records it. A probe under another zone gets every row as a candidate.
6. **A subquery that reads nothing from outside and is not volatile is read once, row by row, when its value is first needed.** It is no unit and has no budget, because its rows are not stored as they come. Its reader keeps only what decides the result, which can still be as many rows as the subquery returns if all are distinct (§ 6.3); **[M]** for IN and the ordered comparisons over one value, the rest [R]:

| Reader | Keeps | Result |
|---|---|---|
| scalar subquery; EXISTS | one row, a second one is the error 21000; one flag, and it stops at the first row | — |
| IN, `= ANY`, NOT IN, `<> ALL` over one value | the distinct keys that are not NULL, by `KeyFor` of the comparison; two flags: a NULL was read, a row was read | a hit decides. Without one: unknown if a NULL was read, or if the probe is NULL and a row was read; else FALSE, for NOT IN and `<> ALL` TRUE |
| the same over row values | the distinct rows. Two rows are the same if each field is equal or NULL in both. Rows with a NULL field are grouped by which fields are NULL | PostgreSQL's comparison of rows |
| `<`, `<=`, `>`, `>=` with ANY or ALL over one value of a type with an order | the smallest and the largest value that is not NULL, and the two flags | ANY compares with the value that is easiest to meet, ALL with the hardest. If that does not decide: unknown as above; else FALSE for ANY and TRUE for ALL, also without a row |
| `<> ANY`, `= ALL` | at most two distinct values that are not NULL, and the two flags | in the same way |
| an ordered comparison of row values; a type without hash and order | the distinct rows, or all rows where nothing tells them apart; read for each outer row | § 6.3 |
| `ARRAY(SELECT …)` | the array, which is the value asked for; `= ANY` probes a set over its elements | — |

**A kept part that is stale gives wrong rows without an error.** The rule against it is I8. It is about all stores: the rows of a unit or an operator, the captured rows of a view or a CTE, the tables of bounded inputs, the set of an IN, the two values of a comparison. Prototypes 7 and 7a broke it and returned wrong rows; 7b keeps it **[M]** (§ 8.1). Three things belong to it:

- **Going from "whole" to "key inside" or back is a change** like a new outer value: the mark and its end.
- **A store that points into the rows of a view** knows when the view is filled again, and is dropped then.
- **The stop of a filling, at its budget or by an error as above, is no error of the statement.** It unwinds that filling only, and marks no other view or store as failed.

The captured rows of a view move into the kept store of the part that reads it, so that one check covers all stores [R]. Fallback: the view keeps a check of its own, as in 7b **[M]**. The stores of a CTE and the sets of IN, ANY and ALL need none: no outer key passes into the first, and the second belong to subqueries without outside reads.

Three safeguards beside it [R]: the table of kinds is complete, and a test fails for a new kind; in test builds every kept part is also built fresh at each use and compared; if the size allows, a kept part is built without access to outer values that it did not declare.

**Volatile parts** are built again at each opening. A part that is volatile and reads nothing from outside is evaluated once in PostgreSQL and for each outer row here, as today: `select sum((select f(3))) from a` calls `f` once there and 20 times here **[M]**. VOLATILE-PARTS repairs that. **A volatile function in FROM whose arguments read nothing from outside is called once and run to its end, for every reader [R],** also under EXISTS and LIMIT, so that all its effects happen, such as calls of `nextval`, and an error in any of its rows is the statement's. PostgreSQL does so as far as is known from its source; VOLATILE-PARTS compares that with PostgreSQL 18.6 first and follows what it finds. Until then such a function runs as today. For a function in FROM PostgreSQL decides by the arguments: none of them reads an outer row, then one call, also if the function or an argument is volatile, and each member of ROWS FROM for itself **[M]**. That holds for the function scan only; a volatile select list, VALUES or filter runs again at each opening. A sample is the same at every opening while its arguments are unchanged, and is not kept if one is volatile **[M]**.

### 5.7 DML

UPDATE FROM, DELETE USING, MERGE and the loops for foreign tables and INSTEAD OF views become consumers of the join: a block in which the target is an input. **Status [R]:** the join is measured, PostgreSQL's behaviour is measured, the consumer is not built.

- **Pair by pair, as PostgreSQL [M there].** For each pair: evaluate SET; if the target was changed already, skip the pair, or raise 21000 in MERGE; otherwise lock, check again after a wait, fire BEFORE triggers, apply. The target counts as changed only after success, so a pair that a trigger rejected leaves it free for a later partner.
- **State:** the set of changed targets and the match marks of an outer step. The consumer adds nothing that grows with the pairs; its join holds what § 6.1 says.
- **Visible changes, all towards PostgreSQL.** A volatile function in the condition of a later pair sees the statement's own changes: PostgreSQL shows it 0, 1, 1, 2 changed rows, stuntgres 0, 0, 0, 0 today **[M]**. An error of the join comes after earlier rows were changed; the statement still leaves no change.
- **The join does not see its own writes [M]:** its inputs stay as captured, also while the statement waits. It gets an evaluation context apart from the one that applies rows. It is never read a second time.
- **UPDATE FROM and DELETE USING:** the target is the first input and streams, so today's pair order stays. Beside a unit the target is the stored side and the unit streams, so the pairs come in the unit's order; which of several matching pairs changes a row first is not fixed in PostgreSQL either [R].
- **MERGE** is a step from the source to the target, and the target is the stored side, so a source that is a join streams. The kind follows the WHEN clauses, not counting one whose action is DO NOTHING **[M there]**: INNER with only WHEN MATCHED; the source is preserved with NOT MATCHED [BY TARGET]; the target is preserved with NOT MATCHED BY SOURCE (`dml/merge_rows.go:251`); FULL with both. A FULL one follows the rule of FULL JOIN for its ON, and the error is raised at planning, also for empty tables; the other three run any ON. The target rows that nothing matched come when the source has ended.
- The two `pg_database` loops take their pairs from the same join and keep "collect, then apply", at most one entry for each database: a catalog row has no version and no row lock.

### 5.8 Speed of ordinary queries

A join must not become fast at the price of `select … where id = 7`. **The gate** for every Issue of § 11 that changes engine code. Costs that do not need a clock decide, because on the development host no run by the clock was valid in two attempts, while the executed statements of two runs differ by at most 0.008 % and follow the time **[M]**.

- **Benchmarks,** one prepared statement each: eight ordinary queries (point read, scan with a filter, six small joins) at n = 1,000 and 3,000, and six queries in which a join is an input at n = 3,000, for the time at n = 100,000. The baseline is the engine before the first step, the same for every Issue, so slowdowns cannot add up.
- **Costs for each execution:** (1) statements executed in the engine's packages, from a binary built with `-covermode=atomic -coverpkg=…`: the difference of two runs with two fixed numbers of executions; (2) allocations; (3) allocated bytes; (4) `work`, `builds`, `opens` and plans.
- **Valid** if a second build of the baseline equals the first within 0.5 % in (1) and one allocation in (2).
- **Met** if (1) is at most **1.03** times the baseline; (3) does not rise; (2) does not rise, or rises by at most 3 % where (3) falls by a quarter; and (4) does not rise for the eight ordinary queries.
- **From REOPEN-KEEP on also against today:** no query of the scenario sets takes more than 1.2 times the time (from 50 ms on) or `work` of the engine before the first step, unless § 6.3 names it or its class with both numbers, under "Slower than today". **For a part under a reader that may stop early there is one such exception, a plain unit that passes its budget (n3, class A):** REOPEN-KEEP leaves it as it runs today, and EARLY-READERS is not merged if one of the queries that prototype 7e lost there (§ 6.3), or of the scenario sets, takes more than 1.2 times today's time, `work` or peak (from 16 MB on) for another reason. Beside it only VOLATILE-PARTS may need more there, for a volatile function in FROM that is run to its end (§ 5.6).
- **Time is a wide limit:** at least 30 rounds in changing order, CPU time of the process. Valid if the control's median lies between 0.85 and 1.15; met at 1.15 or less. After three invalid runs the other costs decide alone, and the report says so. A slowdown below about 15 % that neither executes nor allocates more stays unseen **[L]**.
- **Missed:** find the cause by a profile; integrate PLAN-PASS together with the step if plan work is the cause. If it is still missed, the Issue stops and asks.

**A block with one bounded input, no join and no outer frame keeps today's drain,** which holds the rows of that input. A unit passes its rows on there too, or a view over a join would be stored whole. Without the drain prototypes 3 to 6 execute 2.3 % more statements for a point read, 4.4 to 4.6 % more for a scan with a filter, and make 3 more allocations **[M]**. ROW-INTERFACE and REGION-RUNNER have to show 1.03 for both.

Rules that follow: what is called for each cell stays inlinable, "is it unevaluated" is asked once for each row, and `Next` over a stored input with filters is one loop in one function.

### 5.9 What becomes of the present special cases

| Case | Decision |
|---|---|
| `blocked`, `keyed`, `ordinary`, `plainOnly`, `generalized`, the lazy key memo, `associationContext`, `NoJoinAssociation` | removed |
| `QueryRight` | removed from placement; kept for literals and for constant folding in FULL JOIN legality |
| `Restrict`, `JoinLeftRestriction`, `JoinExpressionSides`, `mapAssociationScalar`, `AssociateJoinPrefix`, `joinHashAdmission`, `joinRestrictionKey` | replaced by `Plan` |
| `CorrelatedRight`, `CorrelationPrefix` | become `Input.DependsOn` and the window of a LATERAL item |
| `retainsQueryIdentity` in the filter | removed when the two-session lock tests exist |
| Lists of "free of side effects" where placement asks them | `Facts.Leakproof` and `Facts.Volatile` |
| `NewQualification` | stays as the order at one place, extended by level and cost |
| `restriction_pushdown.go` | the barrier rules stay, the gate goes |
| `initializeJoinEquality` | its error 42P22 stays |

## 6. Bounds

### 6.1 Each operator

Memory is what the operator's own store holds. *Inherent* means that the operator cannot give its first row, or its result, without holding these rows. **Over a join they can be as many as all pairs;** § 6.3 names those cases.

| Operator | Memory at most | Why, whatever the query looks like | Work | Status |
|---|---|---|---|---|
| Join step that adds a bounded input, or for a reader of every row a unit that holds its rows itself | the rows of that input that pass its filters (references for a table, demanded columns for others) and 16 B for each row and table | bounded is a property of the plan node; a node that is not in the table of kinds is a unit and never gets here. What a unit holds itself is stated in § 6.3 | with an access: the inputs, one probe for each alternative and prefix row, and the hits; without: the product of the two sides, one residual each | [M]; sorted prober [R] |
| Join step that adds another unit: a race | the prefix, if it is one bounded input and the reader reads every row; otherwise the smaller side, plus the larger of that side and the budget, plus one row. The budget counts only where line 1 of § 5.5 applies | the loop counts the rows of both sides and knows nothing else about them | the work of both sides and a lookup for each of their rows; without an access the product. Past the budget § 6.3 | [M] |
| Dependent input | nothing beside its own parts | it has no store | its own work for each prefix row | [M] |
| Filter, projection, LIMIT | none; a block with one bounded input and no join keeps today's drain, which holds the rows of that input (§ 5.8) | no store of their own | rows handed to it; LIMIT stops the child | [M] |
| Aggregate | groups; arguments of ordered and DISTINCT aggregates | inherent | rows read | [M] |
| DISTINCT, UNION, INTERSECT, EXCEPT | the distinct rows of its inputs | inherent | rows read | [R] |
| UNION ALL, derived table, view, CTE read once | none; a UNION ALL over units in a part that is opened again: the row of a kept operator below | one reader, once | rows read | [R] |
| Function in FROM; recursive CTE, also one that is read once | all rows that it returns | nothing bounds them: § 6.3 | rows read | [M] |
| CTE read more than once or with DML | its rows, released by the last reader | inherent | once | [R] |
| Sort; window | sort keys and demanded columns of its input | inherent | n log n; a window as today | [R] |
| Sort under LIMIT | limit + offset rows | a heap of that size | n log(limit) | [R] |
| Final result, scroll cursor | output columns of the result | inherent | the result | count [M], width [R] |
| Row lock | none | it uses the current row | rows of the result | [M] |
| Subquery, LATERAL | for each one in the text: its bounded inputs, each once, not once for each opening, and what the next four rows say | kept parts are replaced in place and never added | the hits for each outer row, and every input that no lookup reaches | [M] |
| A kept unit in one, for a reader of every row | its budget: 16 rows for each table row, at least 8,192; and 256 MB of cells if it has more rows than its tables; for each place that reads it | the store is dropped when it passes the budget | the unit once, then the hits; past the budget the unit at each opening (§ 6.3) | [M] |
| Grouping, DISTINCT, set operation (also UNION ALL), sort or window over a unit in one, for the same reader | its whole result, once | inherent, and no outer key passes it | the unit once, then its rows as a lookup finds them, or all | [M] |
| Any of these two in one, a recursive CTE or a function in FROM that is not volatile, for a reader that may stop early | the rows that were asked for, with their lookup table: a plain unit at most the budget; a recursion too, or all rows that were asked for where it stays under today's rule; an operator and a function at most the whole result. It starts anew when an outer column that it reads changes | nothing is computed before it is asked for | no row twice while the budget holds; the limit of § 5.8. Until EARLY-READERS as today | [R] |
| Membership in, or comparison with, a subquery that reads nothing from outside | the distinct keys or rows of its result, or two values, and two flags (§ 5.6) | a duplicate adds nothing, and the rows are not stored | the subquery once, then one probe or comparison for each outer row | IN over one value **[M]**: 12 to 21 MB for 160,000 rows read; ordered comparisons **[M]**: 4 MB; others [R] |
| UPDATE FROM, DELETE USING, MERGE | the target where it is the stored side; changed targets, match marks | all are rows of the target | as the join | [R] |

**So the joins of a statement hold at most:** their bounded inputs and what functions, recursive CTEs and operators over units hold themselves (§ 6.3), each once for each place where it is read; and for each other unit in the text its budget if it is kept, else the smaller side of its step plus the larger of that side and the budget. No store holds pairs that were rejected, and none is there because of the number of openings.

**This is not "never more than the tables".** Two units joined with each other can both be larger than all tables, and then the smaller of two results is held, and both of them until it has ended. A CTE that is read twice, a sort or a result can be a join too. § 10 is about these.

### 6.2 Why the bounds hold for unknown shapes, and how that is checked

The reasons are in the table of invariants (§ 5.1). Each has a test over generated queries, so it does not depend on somebody having listed the shape. It reaches as far as the generator: what the generator cannot write rests on the argument alone.

| Invariant | Check |
|---|---|
| I1 | The type: a cursor has no access by index. A test lists the callers of `materialize` with a reason for each. In test builds a lent row is overwritten on `Next` |
| I2 | A generated test over all types of expressions and plan nodes: the reads found are the planted ones, or "all"; a new type fails the test and not a query. For a generated query Q and any further conjunct c, with the order of the inputs held fixed: `stored(Q and c) ≤ stored(Q)`, and `pairs(Q and c) ≤ pairs(Q)` if c reads at most one input or is of a kind that only the test knows. The order is held because a filter may choose another place for a product (§ 5.5). `builds` does not rise either |
| I3 | For every `=` that `pg_operator` marks as hashable or mergeable: join two tables on it, `pairs ≤ 2n`, or the type is on a recorded list. A property test for each key domain with clock changes, infinities, NaN, negative zero, scales and NULL fields. Writing a condition in another equivalent form keeps `pairs` within a constant factor. **The cover check,** below |
| I4 | Permuting FROM items, moving conjuncts between ON and WHERE, changing the syntax, wrapping the block, adding FOR UPDATE or an unused WITH: `stored` stays within the bound of § 6.1, `pairs` within a constant factor on unique keys. Excepted are unconnected groups of which one is small only through its own join (§ 6.3) |
| I5 | `builds` does not grow with the openings, except for a part that is volatile, that § 6.3 names, or, until EARLY-READERS, that has a reader which may stop early. Every kept part is compared with a fresh one in test builds. An input of a kind that only the test knows is written first, second and LATERAL: opened once in the first two, once for each prefix row in the third |
| I7 | **The wrapping test.** In a generated query replace any input by a join that returns the same rows: joined to a table of one row, a derived table or view over that, LEFT JOIN an empty table, two of these in each other. Also DISTINCT, GROUP BY over all columns, UNION with a SELECT that returns nothing, and an SQL function that returns its rows. Rows are equal, `work` stays within a constant factor while no unit passes its budget, and `stored_rows` stays within the bounds of § 6.1. A plain unit is also run as a block, and the rows must be equal. |
| I8 | In test builds a store compares what it carries with the present outer values and keys each time it gives a row, so a reader that goes around the check at opening is found. Generated subqueries of two and three levels: every kind of store, outer values that change at each level alone, budgets of one, a few and many rows, rows compared with PostgreSQL. A generator of such queries found the faults of § 8.1 |
| Window | The mutation test: with a wrong base every shape that differs must fail at plan time |

**The cover check** runs in test builds. For each prefix row of a step with an access it goes through the rows that the access did not propose and evaluates the conjuncts that the access was made from; if all are true, a pair was missed: an internal error that names step, conjunct and access. The proposed rows must come in the input's order, each once. Such conjuncts are never volatile; an error raised only by the check is ignored. It stops for a step after 1,000,000 rows, counts what it skips, and the generated tests and the scenarios at their smaller size assert that nothing was skipped. The generator writes NOT and all truth tests around comparisons, at any depth, over columns with NULLs on both sides, in ON of INNER, LEFT and FULL and in WHERE, also above outer joins with unmatched rows. In 52,800 random queries the check found no missed row; a planted wrong cover was stopped in 10 of 55 queries **[M]**.

**Counters** for each statement: `rows_read`, `lookups`, `pairs`, `evals`, their sum `work` (the prototypes counted pairs and evaluations only, and every number for them in this document is that sum), `builds`, `opens`, `store_bytes`, and `stored_rows` by reason:

| Reason | Rows of | Assertion |
|---|---|---|
| *build*, *kept* | bounded inputs and units that hold their rows themselves, as a build side or between openings | together at most the bounded inputs in the text, once for each reader, and what those units return (§ 6.3) |
| *side*, *ahead* | the side of a race that ended first; the rows of the other side that were kept until then | for each race *ahead* is at most *side* + 1, or for a unit its budget + 1 |
| *unit* | a unit that is stored whole to be joined | today's engine has them, and REGION-RUNNER; 0 from SMALLER-SIDE on, except in blocks that are opened again, until REOPEN-KEEP, and under a reader that may stop early until EARLY-READERS, or for good for a kind of part that went back to today's way (§ 5.6) |
| *kept unit* | a unit kept in a block that is opened again | its budget (§ 5.5) |
| *operator* | aggregate, DISTINCT, set operation, function, stored CTE, sort, window, the set of an IN or ANY | the row of § 6.1; over a unit § 6.3 names the scenario |
| *copy* | anything stored on another way than `materialize` | 0 after STREAM-CHAIN |

`stored_pairs` is the part of these rows that comes out of units. The reason *copy* is needed: one prototype counted its join steps only and showed 400 stored rows where a derived table held 160,000 copied ones **[M]**.

**Assertions** at two sizes that differ by four times: rows equal PostgreSQL's; `work` grows by 5 or less unless the scenario names its row of § 6.3; `store_bytes` in sum grow by 5 or less, also for those, unless that row names the memory: a result, a sort, a window, a function or an operator that holds the pairs. Rows of a unit are left out of this sum: the floor of 8,192 rows keeps a unit of n² rows whole at the sizes of a test, so their assertion is the bound in the table above, the budget or the smaller side. Only the two queries of the Epic are asserted in time, 1 s and 100 MB. A loaded host does not move counters.

### 6.3 What stays quadratic or unbounded

All **[L]**. Memory stays flat in every row that does not say otherwise.

| What | PostgreSQL | Until |
|---|---|---|
| A conjunct without a cover is the only link: `<>`, LIKE with a pattern from the other side, containment, a function of both sides, CASE, a volatile branch; or an OR with one such branch | quadratic too; linear where GiST or GIN serves containment | stays |
| A range is the only link, or an arm of an OR | pairs without an index; linear with an index if the range is selective | SORTED-LOOKUPS |
| A range that is not selective; two ranges on different build expressions; a range beside a skewed equality | its work follows the hits too; an index on (key, range) is better for the last | stays |
| An equality whose type has neither hash nor order here (§ 5.4) | merges or hashes seg, tsvector, tsquery and aclitem; loops for the others | a later Issue for the first four |
| An equality hidden in a function | linear when it inlines an SQL function | inlining, outside this design |
| `x = ANY (arr)` with the array on the added side | pairs, also with a GIN index; linear with a B-tree on x | stays |
| Two conjuncts of one step that both have several alternatives: only the first is used | can combine both | stays |
| Skewed keys with a rejecting residual | the same | stays |
| Several joins with fan-out: an intermediate result can exceed the final one | orders by estimates | stays |
| Unconnected inputs: a product, taken with the input that has a filter (§ 5.5) | the same | stays |
| An unconnected group that is small only through its own join and not through a filter: prefix rows × its first input | can join that group first | stays |
| An outer join that forces a product: `a left join (b join c on b.x <> c.y) on …`, 160,399 pairs at n = 400 | the same pairs, 160,400 **[M]** | stays |
| **A unit is computed whole although a key from outside reaches into it.** `from a, (select b.id, c.v from b, c) d where a.id = d.id and a.k = 5`: 160,800 pairs at n = 400 **[M]**, today up to 320,400 | flattens the unit and uses the key: 401 | later: KEY-FILTER, below |
| The same for an outer join in a comma list, `from a, b left join c on … where a.id = b.id and a.k = 5`: 160,800 pairs | 401 | later: OUTER-IN-REGION |
| A key reaches an input of a derived table only after an input from outside is joined between two of its inputs: 320,400 pairs, today 480,399 **[M]** | flattens: 1,200 | stays |
| **Two large units joined with each other: memory** of the smaller one, until the race has ended of both. Two views of 100,000 rows: 454 MB, today 1,448. If a selective third input is written last, `from bc u, bc v, a where u.id = a.id and v.id = u.id and v.v = u.v and a.k = 5` with `bc` a view of n² rows, it comes too late: 480,400 pairs and 360 MB at n = 400, today 640,400 and 2,128 MB; with `a` written first 320,800 and 1.4 MB **[M]** | stores one side, on disk above its limit; in the second query it joins `a` first: 801 pairs, nothing stored | stays, § 10 |
| A unit that reads what changed, or has a volatile part, runs again at each opening. An operator over it holds its rows, for one opening at a time: memory [R] | the same pairs for the first; holds them too | stays, § 10 |
| A block that is opened again computes its own join again at each opening: `not exists (select 1 from b join c … where coalesce(b.x, c.y) = a.id)`, 80,600 at n = 400, today 320,001. Written as a derived table the join is a kept unit: 1,201 **[M]** | a hashed anti join: 400 | stays |
| A correlated condition that cannot be looked up: outer rows × inner rows | the same for scalar subqueries, can hash some others | stays |
| `x in (select y …)` where the subquery is correlated by something other than an equality: `a.team in (select b.id from b where b.del <= a.u)`. The equality of the IN is no lookup inside the subquery. 80,600 evaluations at n = 400, also in prototype 2 **[M]** | a hash join on the IN, 400 pairs | IN-SET **[R]**, nothing built yet, § 11.4. NOT IN over many NULLs stays |
| **A correlated condition on two inputs of the subquery,** `p.id in (m.sender, q.boss)` over a join: outer rows × prefix rows. n = 1,920: 4.5 s | quadratic too, with a far smaller constant: 0.29 s | stays |
| A volatile part that reads nothing from outside is evaluated for each outer row | once | VOLATILE-PARTS |
| A foreign table, a recursive CTE with SEARCH or CYCLE that is defined inside the part, or an input of an unknown kind, in a part that is opened again: read again at each opening, outer rows × its rows. Examples: `exists (select 1 from f where f.id = a.id)` over a foreign table; a recursion of 4,000 rows with CYCLE for 400 outer rows takes 3.2 million evaluations, as today; one with SEARCH runs at each opening too **[M]** | a hash join reads the foreign table once | stays: the first sends the outer row to its server; a wrong entry would give stale rows without an error |
| The same over `b TABLESAMPLE …`: 5,150 and 80,600 evaluations at n = 100 and 400 in prototype 2 **[M]** | a hash join, 100 and 400 pairs | OUTSIDE-READS with REOPEN-KEEP [R] |
| UPDATE FROM, DELETE USING, MERGE: all pairs are tested and kept | hash joins | DML-JOIN-1, DML-JOIN-2 |
| A correlated part in a block with FOR UPDATE: outer rows × inner rows | linear | REOPEN-LOCKS |
| IN over a CTE of the outer query, or between int and bigint: every outer row reads the list. n = 1,600: 3 to 4 s, no better today | 1 to 4 ms | IN-SET |
| **DISTINCT, grouping, a window or a set operation over a join, as an input of a block that is opened once: memory** of all its rows. A neighbour's key is not offered. `from a, (select distinct b.id, c.v from b, c) d where a.id = d.id and a.k = 5`: 160,000 rows, 374 MB, today 1,178; with GROUP BY 420, UNION 1,121, INTERSECT 1,253, a sort 1,098, a window 1,045, today 1,027 to 1,258. **A LIMIT outside does not shorten them:** 160,005 pairs with DISTINCT, and 225 to 1,183 MB over the six **[M]** | holds them too, 160,400 pairs, 7.8 MB; under LIMIT 406 pairs with DISTINCT | stays, § 10; BLOCK-STORE narrows the row; later KEY-FILTER |
| **The same in a part that is opened again: memory** of its whole result, kept without a budget, as today; under EXISTS or LIMIT only as far as it is asked for [R]. A unit of 160,000 rows at n = 400: DISTINCT 380 MB, today 1,176; GROUP BY 423, today 1,024; UNION 1,122, today 1,248; a window 1,140, today 1,134; the latest row of each group 955, as today. UNION ALL over two such units, 320,000 rows: 1,308, today 1,436 **[M]**. Quadratic in the tables. The time is mostly today's or less; the exceptions are in "Slower than today" below. It is much only where the join below returns more than 16 rows for each row of its tables; otherwise it is no more than any kept unit. **An error in a row that the outer key leaves out ends the statement,** such as 22012 for a division by zero, as today | puts the key below the operator where it can: 1,200 pairs for three outer rows, and no error; 0 to 8 MB in these examples | later: GRIND/KEY-THROUGH-OPERATORS; § 10 |
| **A join above such an operator, in a part that is opened again,** is past its budget and runs at each opening (n3); the operator's result is computed once. `select x.id, x.v, c.y from (select distinct b.id, c.v from b, c) x join c on c.id = x.id`, read with a range by 30 outer rows: 14.4 million pairs and evaluations, today 9.8 million, in 11.7 s, today 25.6, and 540 MB, today 1,574 **[M]** | 9,252,000 pairs, 2.1 s | stays |
| **A function in FROM holds what it returns,** and keeps it between openings where it is called once; under a reader that may stop early only as far as it is asked for, unless it is volatile [R]. 160,000 rows: 1,030 MB for an SQL function over `b, c` and 1,128 for one in PL/pgSQL, as today, also without any join **[M]** | inlines the first, 401 pairs; stores the result of the second, on disk above its limit | stays, § 10 |
| **A recursive CTE holds all its rows, also if it is read once: memory.** `with recursive r(id, d) as (select id, 1 from b union all select r.id, r.d + 1 from r where r.d < 400) select count(*) from r`: 160,000 rows and 261 MB at n = 400, today 262 MB **[M]** | passes them on, 0.0 MB | stays, § 10 |
| **A recursive CTE that passes the budget, joined to a table inside a part that is opened again, and only a range links it to the outer row:** the recursion is computed once, the join at each opening. 40,000 rows, `x.id >= a.id`: 3.6 million pairs and evaluations for 30 outer rows and stopped at 60 s for 400, as today. With 3 outer rows 465,002, today 361,597. With `x.id = a.id` 265,500 for 400 outer rows, where today is stopped **[M]** | not run | stays (n3) |
| **A recursive CTE that passes the budget, under EXISTS or LIMIT in a part that is opened again:** it runs at each opening. 16,000 rows, 400 outer rows, the CTE written in the subquery: 9.4 million evaluations and 30.6 s today, the same work in prototype 7e **[M]** | 0.16 s | EARLY-READERS, if keeping the rows as far as they are asked for meets its limits [R]; else stays |
| **A CTE that is read more than once,** or in a part that is opened more often than the CTE's block, **is stored: memory** of its rows, over a join all pairs. A recursive one is stored before its readers start: all 20,000 rows for LIMIT 5 **[M]**; one without an end does not end [R] | stores them too, on disk above its limit, but only as far as a reader asks, 5 pairs | stays, § 10 |
| **IN, NOT IN or `= ANY` with many distinct values or rows, and `ARRAY(SELECT …)`: memory** of the set or the array. `(a.id, a.k) in (select b.id, c.v from b, c)`: 160,000 rows and 271 MB at n = 400, today 1,178 MB **[M]** | hashes the outer side and stores nothing, 160,400 pairs | stays, § 10; BLOCK-STORE narrows the row |
| An ordered comparison of row values, or a type without hash and order, with ANY or ALL: the list is kept and read for each outer row: memory of its distinct rows, or of all [R] | reads it for each outer row too [R] | stays, § 10 |
| `> ALL`, NOT IN over composites with NULLs; grouping with `enable_hashagg = off` | not joins; faster except for the NULLs | NULL-SCAN; SORTED-GROUP |
| **Result, sort, window, groups, distinct rows or the arguments of an ordered aggregate over many pairs: memory** as large as the rows asked for | spills a sort, sends a result row by row | stays, § 10 |
| A part below a barrier is computed without the conditions outside | the same | stays |
| A large bounded input added to a small prefix: memory of the large one | builds the smaller side | later: BUILD-SIDE |
| **Constants:** the user report at n = 1,200 takes 0.2 to 1.1 s, § 8.2 | 13 to 33 ms | outside this design |

**Limits of a unit.** They need a unit that is costly, or that passes its budget (§ 5.5). **By rows** it does with more than 8,192, if these are more than 16 for each row of its tables. **By bytes** it does with more rows than its tables have together, when their cells take more than 256 MB.

Why the limit in bytes asks for more rows than the tables have: with 256 MB alone the number of columns would decide. A value takes 272 bytes, all [R]:

| A kept row has | Rows in 256 MB | Above this many table rows the bytes decide before the factor 16 |
|---|---:|---:|
| 1 value | 987,000 | 62,000 |
| 11 values | 90,000 | 5,600 |
| 2 to 10 values, if all memory of prototype 7 were counted, 6 to 13.6 KB **[M]** | 45,000 to 20,000 | 2,800 to 1,200 |

An ordinary view that joins two tables one to one would pass a fixed 256 MB with 11 columns from 90,000 rows on and then be computed again at each opening. By the rule it stays kept, and so does a table of 120,000 rows joined to a small one with ten columns. A view with two rows for each table row and ten columns passes the bytes at 98,690 rows **[M]**.

"Measured past it" uses a smaller budget, 4 times and at least 1,024, so that the shapes pass it. The Issues refer to the first three as n1 to n3, and to the classes of the table after the next one by their letters.

| What | Power, and measured | PostgreSQL | Owner |
|---|---|---|---|
| **n1: only the unit can carry the lookup** (`= ANY` over an array of the prefix, a range) and it passes the budget, in rows or in bytes | prefix × unit: 1,280,364 pairs and evaluations at n = 400, today 2,708,000; within the budget 19,096 **[M]** | the same power, 2,554,370 pairs | stays; later the unit could be read in pieces |
| **n2: a reader that may stop early, in a block that is opened once, and the unit passes the budget, in rows or in bytes:** the early end can be lost | at most the step without its LIMIT; 92,855 and 1,709,868 at n = 400 and 1,600 with a budget of one times the tables, today 162,389 and 2,569,589 **[M]** | linear, 701 and 2,801 | stays |
| **n3: a kept unit passes its budget, in rows or in bytes:** a view in a subquery is computed again for each outer row, whatever reads it, EXISTS and LIMIT included | outer rows × the cost of the view; today computes it once. A costly view for each of 400 rows: past the budget stopped at 60 s, today 9.0 s; within it 0.5 s **[M]**. **The time can be worse than the pairs show,** because each opening reads the unit's tables again: 4 to 12.5 s for 100 openings of a one-to-one view of 50,000 rows with a limit forced small, kept 0.7 to 0.9 s **[M]**. A part of that is hashing the tables again, which prototype 7 still did; they are to be kept, and only the reading stays [R] | the same power, 64 million pairs, but 1.7 s | REOPEN-KEEP confirms the numbers of the budget; the limit stays |
| **A kept unit under a reader of every row, although one row or key was asked for:** it is computed whole, within its budget. The budget counts the rows that it returns, so a unit that rejects most of its pairs is computed to its end | the whole work of the unit, once for each new value of an outer column that it reads **[M]** | the pairs of the key, where it goes into the unit | stays; REOPEN-KEEP lists the cases |
| **A kept unit with at most one row for each table row has no limit in bytes: memory** | linear in the table rows, with the columns that are read as the factor. Ten columns: 2.7 KB of cells for a row, 270 MB for 100,000 rows and 2.7 GB for a million [R]; more with large computed values. 120,000 such rows take 1,634 MB in prototype 7 and today **[M]** | puts the key into the view and stores nothing [R] | stays; § 10 |
| **The first prefix row has no partner, and the unit is costly:** one row is wanted, the unit is computed whole | as today: 160,001 and 2,560,001 at n = 400 and 1,600, today 160,402 and 2,561,602 **[M]** | linear, 404 and 1,604 | stays |
| **A sort inside a unit** (a view with ORDER BY) keeps all its rows before the race sees one: memory | the rows of the view: 160,000 and 1,098 MB at n = 400, as today **[M]** | 1,200 pairs: the key goes into the view | SORT-STORE narrows the rows; else stays, § 10 |
| **The width of a kept row** | 6 KB with two columns, 13.6 KB with ten, 5 to 11 times its cells **[M]** | needed columns only | BLOCK-STORE, and the columns that are read (I1) |

**Slower than today.** These rows are the exceptions from the limit of § 5.8. What prototype 7e lost by computing ahead under a reader that may stop early (§ 5.6) is no exception; it is in the table after this one. Today and prototype 7e **[M]**, n = 400 where nothing else is said. The host was loaded, so ratios below 1.3 are uncertain; the owners measure again on a quiet one. "Work" is pairs plus evaluations. Class A follows from a rule of the design, the budget.

| What | Today → prototype 7e | PostgreSQL | Owner |
|---|---|---|---|
| **A. A plain unit past its budget, with an outer key that leaves many rows** (n3): `select a.id, (select sum((select count(*) from (select * from v s where s.v >= a.k) d where d.id >= e.id)) from a e where e.k <= 3) from a where a.k <= 5`, `v` a view of all pairs of two tables | 6.0 → 20.4 s, a second form 4.9 → 15.6 s; work 4.95 → 9.8 and 7.3 million; peak 1,450 → 1,975 MB. Four random queries 1.5 to 2.4 times, the worst 0.30 → 0.71 s with work 160,198 → 366,774. **Also under a reader that may stop early:** a random query with a correlated ANY 1.05 → 2.6 s, work 1.38 → 1.51 million; one over a join above a window 3.6 → 7.1 s, work 2.07 → 3.97 million; an EXISTS without a hit, `exists (select 1 from w d where d.v + d.id + a.k > 1000000)`, `w` a view of 17,777 rows, 400 outer rows: **9.3 s → stopped at 60 s**, 491 → 77 MB. The mark costs that and not the filling ahead: with a budget of zero, so that nothing is filled, the two random queries take 2.6 and 6.1 s | 2.4 million pairs, 0.1 s; the EXISTS 0.18 s | stays; REOPEN-KEEP, and EARLY-READERS for the second part |
| **A condition with a subquery on a view that a grouping reads,** in a part that is opened again: `lateral (select v.member_id, count(*) from v where v.member_id in (x.a, x.b) and exists (select 1 from t where t.forum <> v.code) group by v.member_id)`. The view is filled whole, and the EXISTS is tested for all of its 4,400 rows, where today tests it only for the rows of the key | 52 → 107 and 51 → 101 ms, medians of seven runs each, at less work, 31,602 → 15,141. Without the EXISTS 48 → 28 ms; with a plain table inside it still 51 → 88; with the EXISTS tested after the key 49 → 31 | 171 pairs, 1 ms | REOPEN-KEEP; testing such a condition only for rows that are asked for would repair it [R] |
| **F. A LEFT JOIN without a usable key and with a cheaper second condition,** which is tested first, as on PostgreSQL: `a left join b on a.k - b.k = 0 and a.u >= 5`; the same with a function or a parameter in the second condition | 125 → 158, 376 → 454 and 160 → 293 ms | 160,000 pairs, 14 to 25 ms | REGION-RUNNER |
| F, **not explained:** three joins at n = 100 whose key is inside an SQL function, such as `a cross join b where keq(a.k, b.k)` | alone, medians of seven runs: 757 → 807, 816 → 902, 1,503 → 1,678 ms at equal work; beside other runs up to 2.5 times | inlines the function: 100 pairs, 1 to 2 ms | REGION-RUNNER explains them before it is merged |
| F, a range over a grouping, equal work | 0.33 → 0.41 s | 660,000 pairs, 0.3 s | REOPEN-KEEP |
| **More work in less time:** `a join (b join e on e.id = b.id) on a.k <> b.k`; the same with skewed keys on both sides; the join above an operator, in the first table | work 160,799 → 319,600, 822 → 301 ms; 9,179 → 16,000, 37 → 20 ms; 9.8 → 14.4 million, 25.6 → 11.7 s. One query over an empty table: 0 → 201. 20 of 2,274 random queries do more than 1.2 times the work without a confirmed loss of time, such as 70,000 → 120,000 | 160,400 pairs; 8,400; 9.3 million | stays |
| **Higher peak in less time:** a view with a sort, window or grouping, read through a filtered derived table in a part that is opened again. The filtered rows are held beside those of the operator | 1,171 to 1,315 → 1,452 to 1,732 MB, 1,214 → 1,636, 1,023 → 1,292 | a window 6,000 pairs, 0 MB | stays; later GRIND/KEY-THROUGH-OPERATORS |

**Losses of prototype 7e that the design does not take over.** They are all under EXISTS, LIMIT or a correlated IN, ANY or ALL; the reader decides and not the class. The prototype computed a part before the first look also where the reader stops at the first row. Two reasons made that dear: the budget counts only the rows that a unit returns, so one that rejects most of its pairs is computed to its end; and a part that reads an outer column was computed whole for each of its values. By § 5.6 nothing is computed ahead there: REOPEN-KEEP leaves such parts as they run today, and EARLY-READERS is not merged with one of these losses. All **[M]**. In the rows on rejected pairs and on UNION ALL, `a` and `e` have 4,000 rows and n is the size of `b` and `c`.

| Under such a reader, in a part that is opened again | Today → prototype 7e | PostgreSQL |
|---|---|---|
| **B.** A view of all pairs of two tables, `exists (select 1 from v d where d.v + a.k > 1)`, n = 400 | 4 to 24 → 44 to 80 ms; work 4,004 → 16,807; 0.3 to 24 → 77 to 95 MB. Worst random queries 48 → 347 ms, 6 → 75 ms | 6 pairs, 1 ms |
| **B, the view rejects 99 of 100 pairs:** `where (b.x + c.v) % 100 = 2`, one outer row | n = 1,600: 1 pair → 2.56 million, 8 ms → 3.2 s. n = 4,000: 1 pair → 12.8 million, **4 ms → 19.8 s**, 0.5 → 619 MB | 2 pairs, 2 and 20 ms |
| **B, the same, and it reads the outermost row:** 100 outer rows, n = 400 | 15,150 pairs → 16 million, **0.6 → 23 s** | 5,400 pairs, 0.05 s |
| B, a join over a DISTINCT, n = 400 | 0.5 → 0.9 s, work 164,005 → 344,008, but 618 to 656 → 443 MB | 160,004 pairs, 39 ms |
| B, one outer row, a small view, n = 400 | 12 → 28 ms; work 3,796 → 5,609; 13 → 28 MB | 5 pairs, 1 ms |
| **C.** `with recursive t(n) as (select 1 union all select n + 1 from t) select count(*) from a where exists (select 1 from t where t.n = a.id)`, and the same read with LIMIT 1, n = 400 | 45 to 101 → 109 to 313 ms; equal work, 80,600; 5 → 13 to 16 MB | does not end |
| **C, a recursion of 16,000 rows in a view, past its budget:** `select a.id, exists (select 1 from rv t where t.n = a.id and t.m + a.k > 39) from a` | with 3, 30 and 400 outer rows 0.17 → 0.42 s, 0.28 → 1.8 s, **2.5 to 2.9 → 22 to 27 s**; work at 400: 4.8 → 9.4 million. Prototype 6 is as today | 0.01, 0.02 and 0.15 s |
| **E.** A grouping, DISTINCT or other operator that reads an outer column itself; random queries, n = 100 | the worst 13 → 284 ms, with work 3,143 → 83,030, and 59 → 413 ms | 18 pairs, 0.6 ms; 663 pairs, 1 ms |
| **E, a UNION ALL of two joins that read the outermost row:** 10 outer rows | n = 400: 165 pairs → 3.2 million, 0.05 → 11 to 12 s, 4.6 → 902 MB. n = 800: 165 → 12.8 million, **34 ms → 48.7 s, 4.7 → 3,605 MB** | 80 pairs, 0.01 s |
| **E, the same,** 100 outer rows, n = 400 | 15,150 pairs and 0.6 s → **stopped at 60 s** after 17 million, 902 MB | 5,400 pairs, 0.24 s |
| **A.** A plain unit, two random queries, n = 100 | under EXISTS 0.19 → 1.7 s, work 78,403 → 553,707; under a correlated IN 33 → 70 ms | 3,598 and 5,400 pairs, 1 ms each |
| **A function in FROM:** `exists (select 1 from generate_series(1, N) g where g + a.k > 1)`; single runs | one outer row: N = 100,000 7 → 173 ms, 0.4 → 66 MB; N = 1,000,000 8 ms → 1.0 s, 0.4 → 512 MB. 100 outer rows: 20 → 227 and 15 → 823 ms, the same under LIMIT 1. As today if an argument reads the outer row | not run |
| **F.** An operator that is filled on demand, without a lookup table for the rows that are there: an EXISTS over a sorted view and a LIMIT over a window, n = 400; four random queries, n = 100 | 0.84 → 1.04 s, 0.16 → 0.21 s; the random ones 1.35 to 1.5 times, up to 0.63 → 0.85 s | 58 ms, 2 ms |
| **An error in a row that nobody asked for:** a view with a division by zero in a late row, `exists (select 1 from v d where d.v > 0 and a.k > 0)`, n = 40 | a row → **22012**. At n = 400 a row again, because the view passes its budget before that row | a row |

**What the later work would save.** KEY-FILTER offers the distinct keys of a stored prefix to the unit that streams beside it, as a filter of the input that holds the key column. The unit keeps its order, so the cost is at most one probe for each row of that input; the first example would take about 1,600 pairs for 160,800 [R]. OUTER-IN-REGION lets an outer join of a comma list take part in the order.

## 7. Rejected alternatives

| Alternative | Why not |
|---|---|
| Teach the present lists more shapes | A closed list refuses by default, and about 20 must agree. The next shape fails again |
| Remove `blocked` and the statement check only | Fixes most measured cases, breaks a real error case, and leaves the next list to fail next |
| A key form of its own for IN lists, or for a range in an OR | Each would be the next shape. One rule over AND, OR and comparison has both as cases |
| Test conditions before a row is stored and keep the store | Bounds rejected pairs, not rows that nobody reads, nor the chain above the join |
| Keep the store and let each consumer drop rows | Measured: 478 MB to 5 MB with 60 lines. But it fails open when a consumer forgets. Used once, as the first step |
| Store pairs of row numbers instead of rows; pass batches | Still grows with the pairs; batches run ahead of LIMIT and of errors, which volatile functions show |
| A property "can raise an error" | PostgreSQL has none. It would be one more list whose unknown case blocks |
| Rewrite slots or the tree while placing | Needs a rewriter that knows every kind of expression; a kind that it misses gives wrong rows silently |
| Bind ON in the block's coordinates | About 12 files, and every move of a FROM subtree must then shift slots, where a missed shift is silent |
| Sort a build side in its own type's order and probe across types | Loses rows at a clock change (§ 5.4) |
| Require a hash for every type | Leaves the ordered types to a scan; the sorted build side serves them and ranges |
| Capability from PostgreSQL's catalog flags | They describe PostgreSQL and not this engine |
| Rewrite EXISTS and IN into semi and anti joins | A list of shapes that can be rewritten. Reopening gives the bound without one |
| Flatten derived tables and views into the region around them, as a rule of order | A list of legal cases would decide the plan, and the flat order gives up a selective join that the text nests [R]. A plain unit loses its block only after the order is decided |
| Store a unit whole, as any added input | One prefix row beside a unit of n² rows: 160,000 rows and 1,059 MB at n = 400 **[M]** |
| Open a unit by a key of the prefix, once for each prefix row | Good for nearly unique keys, a power worse for others: a table with a weak filter, joined by a key with 10 values to a view with a selective condition in its own text, takes 260,960 pairs for today's 6,560 at n = 1,600, and 7.3 s for 133 ms at n = 6,400. An opening costs 145 allocations and 61 kB. Only estimates can say when it pays **[M]** |
| Decide by a trial plan whether a key opens a unit | 289 plans for views nested 16 deep, 81 for 8 deep; with kept plans still 169 for 53 **[M]** |
| Choose the first input by class: bounded before unit, filtered before unfiltered | 32,360 pairs for 400 where the unit should come first; seven scenarios with an array as key that had been linear grew **[M]** |
| Move a unit to the front of its region, so that it streams | Changes which pairs are formed: 4,109,440 pairs and evaluations for today's 31,999 at n = 6,400, and 4 to 6 s for 0.1 s **[M]** |
| Under LIMIT and EXISTS, equal turns from the start | A costly prefix is read ahead although one row is wanted: 1,281,602 pairs and evaluations for today's 4,800 **[M]** |
| Turns by cost: the prefix goes on only while it has cost no more than the unit | One row has no bound of cost: a costly second prefix row takes 2,561,604 pairs and evaluations for today's 4,801. And the unit is read ahead without a bound: 80,001 rows and 122 MB, with the budget 27 MB **[M]** |
| Under LIMIT and EXISTS, store the unit whole, without a budget | Beside one prefix row 160,000 rows and 1,057 MB for today's 32; beside a costly prefix 238 MB, with the budget 27 **[M]** |
| Keep a unit whole wherever a block is opened again, without a budget | 160,000 rows and 1.1 GB at n = 400 for one scalar subquery **[M]** |
| Never keep a unit: open it at each opening with the outer key inside | Good for unique keys. Where the key has few values 4,109,440 pairs and evaluations for today's 25,599, and 9.5 s for 0.44 s, at n = 6,400 **[M]** |
| Let these two forms race by work | One opening of the keyed form has no bound if the key moves an input of the unit; without moving it the race gains little [R]. It also needs rules for errors of the form that loses |
| Another budget: 4 times the tables and at least 1,024 rows; or at least 65,536 | The first loses ordinary views with 8 to 11 rows for each table row; two queries over such views take 22 s and more for 0.3 s at n = 1,200. The second keeps no shape that 8,192 does not keep, and takes 531 MB for 133 **[M]** |
| Keep a plain unit past its budget for a reader that may stop early, as far as it was asked for | No time is lost, but the memory has no bound, as today: 491 MB for two tables of 400 rows, quadratic in them (§ 6.3) **[M]** |
| Compute a kept part ahead also for a reader that may stop early | The reader needs one row, and the budget does not end a unit that rejects its pairs: 12.8 million pairs and 19.8 s for today's 1 pair and 4 ms, 3.6 GB for 5 MB, and errors of rows that nobody asked for (§ 6.3) **[M]** |
| A limit of 256 MB for each kept unit | A view that joins two tables one to one is computed again at each opening, with 11 columns from 90,000 rows on (§ 6.3) [R] |
| The larger of 256 MB and the bytes of the unit's tables | A large table joined to a small one repeats the values of the small one in each row: with ten columns read it is past the limit from about 99,000 rows on, and this is a common view [R] |
| Race a unit that holds its rows itself under every reader | No memory is saved, and PostgreSQL's row order is lost in 65 of 160 joins of a table with a function, 82 of 200 with a function on both sides, and 17 of 38 each over a DISTINCT and over a grouping **[M]** |
| Store a sort or a window over a unit where it is added, as a grouping | No memory is saved, and 22 fewer of 38 queries each have PostgreSQL's row order **[M]** |
| Hold back every outer key if one entry of the select list is volatile | 4,000 calls of `nextval` for PostgreSQL's 10, and so another result **[M]** |
| Compute such an operator again at each opening, without a key | The same rows in memory each time, and 1,146,002 pairs and evaluations for 320,400 with three outer rows **[M]** |
| Pass an outer key through a grouping, DISTINCT, set operation, sort or window over a unit | A selective key would hold 17 MB for 1.2 GB. But a key that leaves many rows, or comes often, makes running again slower than keeping the whole, and that must be decided during the run. Four rules were built, and each failed on some form of query, the last by 80 times today's time; and rows computed under another key were returned. None of the 829 earlier queries and 5,859 scenarios needs it **[M]**. Later work |
| Decide the speed gate by the clock | No valid run in two attempts on the development host; the medians of two equal builds lay between 0.94 and 1.12 of each other **[M]** |
| Cost-based join order | There are no join statistics; a wrong estimate brings back plans that nobody can predict |
| Merge join; worst-case optimal join | The sorted build side gives the bound of the first without a second algorithm. The second costs passes in every ordinary query, and no measured query needs it |
| DML: keep the first partner of each target and ask for others later | Every pair must evaluate SET anyway, so all pairs would be read twice |
| Nothing kept under FOR UPDATE | Leaves those subqueries quadratic, and nothing that a lock changes makes a kept part stale |
| Spill to disk as the fix | PostgreSQL does not spill for the known cases either. It never stores those rows |

## 8. Prototype and measurements

### 8.1 How it was measured

- **Engine:** commit 8e2de6928 with counters in the join, the filter and the stores. *Pairs*: rows of two inputs put together. *Evaluations*: conditions tested, in filters too. *Kept*: rows appended to a store. *Peak*: growth of the Go heap during the statement, sampled. Limits for one statement: 3 GB of heap and 6 to 12 s of time, more for the known cases. The heap is sampled, so a stopped statement can show more than the limit.
- **PostgreSQL** 18.6 in a container, `EXPLAIN (ANALYZE)`: rows that reach a join, sort and hash memory. **Result rows were compared** wherever PostgreSQL gave a result.
- **Growth** is the factor for four times the input: 5 or less is linear, 8 or more is growing. It is counted on pairs plus evaluations and on kept rows.
- **Counters repeat exactly. Times do not:** other work ran on the host. Read them as orders of magnitude.
- **Prototypes,** each built in the real code for SELECT at every nesting, and frozen before the shapes that it had not seen were opened. They are not for integration.

**How seven prototypes led to the design.** Each refuted a rule of the one before it or of its own:

| | Tried | Refuted by | So the design has |
|---|---|---|---|
| 1 | passing rows, placement, order, lookups with one key | an IN list over an expression of the other side: 230,400 pairs for PostgreSQL's 720 | covers with alternatives (§ 5.4) |
| 2 | covers, kept parts, order by cost | an input that is itself a join was stored whole: 955 MB at n = 400. A range as an arm of an OR stays quadratic | I7; ranges are lookups |
| 3 | open such a unit by a key of the prefix, store nothing | keys that many rows share: 32,760 pairs and evaluations for prototype 2's 401 | no unit is opened by a neighbour's key |
| 4 | the same with another first input; plain units without a block; a speed gate without a clock | the same again: 7.3 s for today's 133 ms. Point reads and scans execute 2 to 5 % more statements | the race; the gate of § 5.8 and today's drain for one input |
| 5 | the race; turns by cost under LIMIT; an outer key that moves an input of a unit | 2,561,604 pairs and evaluations for 4,801, 9.5 s for 0.44 s, and 1.1 GB for a unit kept without a bound | one loop that counts rows, and a budget; no input is moved |
| 6 | that loop, with a budget of 4 times the tables' rows, at least 1,024 | the budget is too small: a costly view in a subquery stopped at 60 s, today 9 s | 16 times, at least 8,192 |
| 7 | the final budget with its limit in bytes; functions and operators over a join as races; two values for an ordered comparison | a function or a DISTINCT as a race: row order lost, no memory saved. Every key held back beside a volatile output: 4,000 calls for 10. It also showed that prototype 6 filled a kept unit again at each opening of a FULL JOIN with an empty prefix | such units are stored if every row is read; only the key on the volatile output stays above |
| 7a | the same, but operators over a join are stored where they are added if every row is read | a sort and a window stored so: row order lost, no memory saved. Wrong rows, as in 7, see below | these two stay races; I8 |
| 7b | these rules in one build, with I8 | no wrong row in the random queries that found the fault | — |
| 7e | the design as it stands here: no key through an operator, the error rule for units, recursions are kept if every row is read; parts are filled ahead also under EXISTS and LIMIT | the last point: 48.7 s and 3.6 GB for today's 0.03 s and 5 MB. Some other queries are slower than today | nothing is computed ahead for such a reader (§ 5.6), not built. § 6.3 names the others |

Prototypes 7 to 7d also passed outer keys through operators, by four rules that failed; that is left out (§ 7).

- **Not built in any:** ranges, sorted build sides, unlike date types, extension types, DML, a plan pass, and rows passed above the join except through plain units.
- **Prototypes 7 and 7a gave wrong rows [M].** A view in a subquery two levels deep handed out rows that it had kept from an opening with another key inside. It began with the keys through operators, but a plain unit past its budget has a key inside too, so I8 stays. A generator for parts that are opened again was written then: two and three levels, views in views, CTEs, IN, ANY and ALL, keys as ranges and equalities, outer values that change at one level alone. Queries that are not as in PostgreSQL, of 6,208 at n = 8 with budgets of one, 9 and 30 rows, and of 2,274 at n = 100 with the final one:

  | | Two readers of one view: rows missing | Other wrong rows | Internal error |
  |---|---|---|---|
  | Today | 79; 15 | 0; 0 | 0; 0 |
  | Prototype 6 | 63 to 70; 29 | 0; 0 | 0; 0 |
  | Prototypes 7 and 7a | 17 to 71; 36 | 15 to 29; 3 | 336 to 663; 64 |
  | Prototypes 7b and 7e | 0; 0 | 0; 0 | 0; 0 |

  Another 12,451 queries at n = 8 show no difference in 7b and 7e; one was stopped at 3 GB in every version. At n = 100 prototype 7e does not finish 42 of the 2,274, today's engine 409. The faults had three causes, the three points of § 5.6.
- **One fault is in today's engine:** a CTE that is `NOT MATERIALIZED`, reads a view and is itself read twice loses rows, because both readers share one capture. Any view does it, also one over a single table. GRIND/CTE-TWO-READERS repairs it and does not wait for this design.
- **None of the large sets found it:** not the 829 runs of earlier queries, the scenarios of § 9, or the 52,800 random queries, also with a budget of one row. They did not cover an outer value that changes while parts are kept within each other. So they say little about kept parts within kept parts. "PostgreSQL's rows" in §§ 8 and 9 means the rows of the queries named there and no more.
- **In these sets no wrong row was found** in the frozen prototypes 4 to 7b and 7e that today's engine does not give too. In 711 of 52,800 random queries one side gives an error where the other gives rows or another error; the same queries differ with every budget tried, down to one row, and in today's engine. 12 focused tests fail, the same in prototypes 2 to 7e; all pin removed mechanisms or a row order that PostgreSQL does not fix. All 45 reference packages pass with prototypes 4 and 6.
- **The final budget ran with prototypes 7, 7a, 7b and 7e** on the catalogue, on 829 runs of the earlier queries, on the random queries and on the focused tests. 678 scenarios of the catalogue grow, as with the smaller budget, and 828 of the 829 runs return PostgreSQL's rows; the other is the division by zero of § 8.2. Pairs and evaluations equal prototype 6's in all 829 runs and in every scenario that both finished, 5,853 with 7e, so these sets do not exercise the rules for functions and for operators over a join. The evidence for them is the shapes written for them, and the random queries.
- **Prototype 7e is the design as it stands for readers of every row,** frozen before these runs **[M]**. **For a reader that may stop early it is not:** it filled parts ahead there, and the design does not. The final rule for them (§ 5.6) is neither built nor measured, and until EARLY-READERS such parts cost what they cost today. After it a plain unit that passes its budget can cost more than today there too, as class A in § 6.3. So all numbers of 7e in §§ 8 and 9, such as the 678 growing scenarios, the 39 growing unseen queries and the 260 shapes below, hold for the finished work only when EARLY-READERS is merged and does as well. In full ran the 829 runs of earlier queries, the catalogue at both sizes, 885 further runs, 1,014 shapes at n = 400, all random queries above and the focused tests. No wrong row that today's engine does not give, and no panic. Where it does not return PostgreSQL's rows:
  - 828 of the 829 runs do, the other is the division by zero of § 8.2. Today stops in 15 of them, 7e in none.
  - Of the 1,014 shapes 42 do not, and today's engine does no better on any of them: 37 raise an error for a row that the key leaves out below an operator (§ 6.3).
  - 14 shapes are not finished, all of them unfinished today too; today does not finish 274.
- **Prototype 7e against today,** the 1,014 shapes, more than 1.2 times better, equal, worse: pairs 294, 428, 18; work 450, 274, 16; time 558, 149, 33; peak 224, 497, 19. The rest is finished by one of them only or by neither: 260 by 7e alone, none by today alone. That is true of these shapes only: the UNION ALL with 100 outer rows of § 6.3 is finished by today's engine alone, and so was one of the 2,274 random queries at n = 100, within a limit of 10 s. **So the design is not faster everywhere.** § 6.3 names what is slower, by class. Queries that were slower in one of two runs only were not repeated. 57 queries over recursions past the budget were run after these; all return PostgreSQL's rows, and they found the largest loss of class C. The largest of B and E and the new errors were found by a review, with 33 more queries.
- **Prototype 7e against 7c,** which passed outer keys through operators, 904 shapes: pairs better 185, equal 570, worse 79; work 162, 594, 78; time 426, 319, 89, but 7c ran under more load; peak 54, 633, 147. 60 are finished by 7e alone, none by 7c alone. Worse are queries with few outer keys over an operator or a UNION ALL: the memory of § 6.3.
- **One more fault of prototypes 7 to 7c:** the error "missing ordering output" for a DISTINCT ON … ORDER BY an expression over a materialized CTE of an outer block. A copied store lost its order values. It is repaired in 7e, and SCENARIO-TESTS gets the query.
- **Not run with prototypes 7 to 7e:** the reference packages, the speed gate, any time on a quiet host, and a recursive CTE without an end that is read more than once. **No Quickcheck** was run on any prototype. The times and peaks of §§ 8.2 and 8.4 are those of prototype 6 where nothing else is said.
- **Not run with prototype 5:** the reference packages, the wider selection of tests, the gate, and the time of the 48 queries of § 8.3. Its speed table and its check of the row order under other settings of the garbage collector came from a build before its freeze; this document uses neither.
- **Prototype 2** measured the scenarios of § 9, the effect queries and the reference packages before its last repair, which only stops keeping parts with foreign scans.

### 8.2 Known cases

The 46 cases, one by one, are in § 9.1. At n = 1,200 prototype 1 needs at most 1,200 pairs, 8 ms and 6.3 MB for those over two tables and 1,201 pairs, 31 ms and 6.3 MB for those over three. The one exception in time is the correlated NOT EXISTS, 1,089 ms; prototype 2 makes it linear.

| Query of the Epic | n | Today | Prototype 6 | PostgreSQL |
|---|---:|---|---|---|
| Channel autocomplete, three variants | 120 | all stopped by the limit of 3 GB, after 2.6 to 5.6 s, at 3.8 GB | 16 to 63 ms, at most 1.8 MB | 3 to 4 ms |
| User report, three variants | 120 | 13 to 19 s; on the loaded host stopped at 20 s | 86 to 181 ms, 9 to 11 MB | 6 to 8 ms |
| User report, two variants | 1,200 | stopped at 60 s | **1.09 and 0.44 s, 49 and 67 MB** | 22 and 33 ms |

**One of the two runs at n = 1,200 misses the Epic's limit of 1 s,** on a loaded host. Prototype 2 did the same 37,678 pairs and evaluations in 0.21 s when the host was quieter. The number of pairs and evaluations grows 4.0 times for 4 times the rows. REOPEN-KEEP measures it again on a quiet host and has to show the limit. Over all 173 runs of known cases and Mattermost queries prototype 6 holds at most 19 MB, and 172 return PostgreSQL's result. The other one, a division by zero that PostgreSQL does not raise, differs in every prototype. Today's engine stops in 14 of these runs.

**All scenarios of § 9, one rule for all engines:** pairs plus evaluations, or kept rows, grow by 8 or more. In the first row pairs that a large result needs do not count, in the second they do.

| | Today | Prototype 1 | Prototype 2 | Prototype 6 |
|---|---:|---:|---:|---:|
| 5,914 scenarios of forms, keys, conditions, inputs | **4,400** | **1,788** | **680** | **678** |
| 456 scenarios of statements, subqueries, operators and real queries (326 of them in § 9) | 266 | 176 | 99 | 98 |

What is left is in § 9.2: 671 of the 678 have a key type without a hash or no equality. The largest peak of a finished run in the first row is 48 MB; today's engine was stopped at up to 3,871 MB. 20 runs of prototype 6 were stopped at 12 s on the loaded host; repeated with a limit of 150 s all finish, with prototype 5's rows, and count here as finished. With prototype 2, 5,758 of the 5,914 return PostgreSQL's rows, 8 differ exactly as today, 106 have no PostgreSQL result and 42 did not finish. The row order equals today's in all 5,683 that can be compared.

### 8.3 Shapes that the design had not seen

Six sets, written by somebody who did not design. Each was opened only after the prototype named was frozen. "Growing" is by 8 or more for four times the rows, or stopped.

| Set | Unseen for prototype | n | Growing: today; prototype 7 | Largest peak, MB: today; prototype 7 |
|---|---:|---|---|---|
| 45 queries like the known cases | 1 | 30, 120 | 34; 8 | above 3,000; 44 |
| 58 about OR, IN lists and correlated subqueries | 2 | 120, 480 | 58; 4 | above 3,000; 19 |
| 81 joins of joins | 3 | 100, 400 | 48; 10 | above 3,000; 61 |
| 48, 31 of them ordinary | 4 | 500, 2,000 | 10; 0 | 330; 122 |
| 54 joins of joins | 5 | 100, 400 | 13; 5 | 121; 120 |
| **42 views in parts that are opened again, and joins that only one side can look up** | **6** | 100, 400 | 31; 12 | 176; 44 |

- **All 328 return PostgreSQL's rows,** with prototype 6 and the smaller budget and with prototype 7 and the final one; so does prototype 7e, and 39 grow there too. With the smaller budget 38 grow.
- **What still grows in the last set:** eight of the twelve grow in PostgreSQL's pairs too, and two more grow as today. One takes 11,939 pairs and evaluations where today's engine takes 50,794. The last is the query of the next point but one, whose view is now kept whole **[M]**.
- **What still grows in the others:** mostly UPDATE, DELETE and MERGE, which the prototypes leave to today's loops; IN-SET; and queries that are quadratic on PostgreSQL too.
- **Against today:** with the smaller budget no query of the six sets takes more than 1.15 times today's pairs and evaluations. With the final one a single query does, 1.5 times, and it is slower than today, 28 ms for 12 (§ 6.3): it opens an EXISTS over a view for one outer row only, and 7e computed the view whole to keep it, which the design no longer does. The time of the 48 is 0.25 of today's in the median and 1.09 at most.
- **What such a set does not show:** the rare shape. The query that refuted opening by a key is neither among the 81 nor among the 48, and the costly view that refuted the smaller budget was written afterwards.

### 8.4 Joins of joins

`a`, `b` and `c` have n rows with unique ids; `d` is a derived table or view `select b.id, c.v from b, c`, n² rows. n = 400, pairs and evaluations; peak. Prototype 6 has the final budget here; the last row is prototype 7:

| Query | PostgreSQL pairs | Today | Prototype 2 | Prototype 6 |
|---|---:|---|---|---|
| `a, d where a.id = d.id and a.k = 5` | 401 | 320,400; 1,060 MB | 160,800; 1,059 MB | 160,800; **2.5 MB** |
| `a, b left join c on c.v > 0 where a.id = b.id and a.k = 5` | 401 | 320,400; 957 MB | 160,800; 955 MB | 160,800; **4.5 MB** |
| `a left join (b join c on b.x <> c.y) on a.id = b.id and a.z + 1 = c.z` | 160,400 | more than 32 million, not finished; 955 MB | 160,399; 954 MB | 160,399; **4.7 MB** |
| `a left join (b join c on b.k = c.k) on a.id = b.id and a.z = c.z` | 40,400 | 80,699; 239 MB | 40,400; 239 MB | 40,400; **4.7 MB** |
| `a join (b left join c on b.x <> c.y) on a.id = b.id and a.z + 1 = c.z` | 799 | more than 34 million, not finished; 955 MB | 160,399; 954 MB | 799; **4.7 MB** |
| `select (select count(*) from d where d.id = a.id) from a where a.k <= 3` | 1,200 | 960,400; 1,112 MB | 481,200; 1,112 MB | **16,003; 133 MB** |

The control, a join of three tables, takes 4.5 MB. The last query passes the budget at 12,801 rows, 16 times its two tables; from that opening on the key goes inside. Prototype 6 did so one opening later and needed 335,202. **Both sides large:** `a, b t, u where t.id = a.id and u.id = t.id and a.k = 5`, where `u` has about n² rows, keeps 2 rows and 0.3 MB; today 160,000 rows and 1,059 MB **[M]**.

**A unit in a subquery: why a budget.** Pairs and evaluations; "keyed" opens the unit at each opening with the outer key inside:

| The unit | n | Today | Always kept | Always keyed | Budget | PostgreSQL pairs |
|---|---:|---:|---:|---:|---:|---:|
| the last query above | 400 | 960,400; 1,112 MB | 481,200; 1,112 MB | **3,202; 0.6 MB** | 16,003; 133 MB | 1,200 |
| a view that is selective in its own text; the key has 10 values | 6,400 | 25,599 | 7,043 | 4,109,440 | **7,041** | 640 |
| a costly view with 8 rows for each table row, read for each of n rows | 400 | 2,851,200; 9.0 s | 330,088; 1.3 s | not measured | **163,360; 0.5 s, 92 MB** | 64,000,160; 1.7 s |

**The size of the budget,** over 311 shapes at their largest size; the last column over the 21 that passed the first one:

| | 4 times, at least 1,024 | 16 times, at least 1,024 | 16 times, at least 8,192 |
|---|---:|---:|---:|
| shapes that pass it | 21 | 14 | 9 |
| of these not finished in 30 s | 2 | 0 | 0 |
| peak of the last query above, MB | 33 | 133 | 133 |

The nine have units of 160,000 rows. The factor matters as tables grow: at n = 1,200 two queries over views with 8 to 11 rows for each table row take 0.3 s with 16 and 22 s or more with 4 **[M]**. The larger of the two holds 19,170 rows there, in 201 MB. It would pass the limit in bytes at about n = 5,600 with 11 columns, and at about n = 62,000 with one [R].

**Speed of queries in which a join is an input,** tables of 100,000 rows, medians of five rounds; equal code differs by up to 1.26 times:

| Query; `v` and `u` are views over a join of two tables | Today | Prototype 6 | Ratio |
|---|---|---|---:|
| `a join v` | 1,177 ms; 899 MB | 520 ms; 17 MB | 0.44 |
| `a, b left join c` | 1,080 ms; 762 MB | 474 ms; 17 MB | 0.44 |
| `a left join v` | 1,035 ms; 899 MB | 530 ms; 17 MB | 0.51 |
| `a join v` with a filter on `a` | 1,008 ms; 837 MB | 607 ms; 13 MB | 0.60 |
| `u join v` | 1,716 ms; 1,448 MB | 1,074 ms; 454 MB | 0.63 |
| `a join b … left join v` | 1,499 ms; 1,247 MB | 1,241 ms; 605 MB | 0.83 |

### 8.5 Ordinary queries

**By statements executed,** prototype 6 against today **[M]**: joins 0.57 to 0.76, a small cross join 0.97, `exists` 0.004 to 0.013. A point read takes 1.02, a scan with a filter 1.04 to 1.05, each with 3 allocations more; the scan misses the gate, and § 5.8 keeps today's drain for both. By the clock, with prototype 2, joins took 0.53 to 0.91 of today's time, and two identical builds differed by up to 5 %, which is why the clock decides nothing fine. The six queries of § 8.4 have not been through the gate; SCENARIO-TESTS runs them.

**Volatile functions,** 40 queries with a counting function, prototype 2: rows equal in all. The number of calls equals PostgreSQL's in 28 (today 23). In one it is above both PostgreSQL and today, the case of § 5.3. In none is it below both.

**Size.** Prototype 1 has 711 lines for the runner and 892 for conditions, keys and order; prototype 2 adds 709 for covers and 973 for reopening; prototype 6 adds 2,182 to prototype 2: SMALLER-SIDE 639, INLINE-UNITS 589, CONDITION-OWNER 273, REGION-RUNNER 267, REOPEN-KEEP 216, OUTER-AND-INPUTS 80, ROW-INTERFACE 52, the rest counters; prototypes 7 to 7b add 992 to that, a part of them for the keys through operators. The race was expected at 200 to 300 lines and took 556, and prototypes 2 and 3 needed about twice their estimates. So § 11 takes measured lines as the lower end.

## 9. Scenario catalogue

**6,240 scenarios** at two sizes that differ by four times, each run on this engine and on PostgreSQL 18.6, plus the known cases of the Epic and ten queries of the second Mattermost round. Known cases and real queries stand here one by one, the others in groups by cause. The tables describe the engine before the rework. SCENARIO-TESTS replaces them: its list has one line for each scenario with PostgreSQL's result and the Issue that repairs it, and is checked on every run. Until then the file `e2a-scenarios.tsv` in the research of GRIND/JOIN-MEMORY/ANALYSIS has the line of each scenario: PostgreSQL, both sizes, time, peak, cause and repair.

**Reading the tables.** "a / b" are the smaller and the larger size: 100 and 400 rows for two inputs, 50 and 200 with a subquery, 15 to 60 or 30 to 120 for three inputs and real queries. In grouped rows pairs, evaluations and ms are medians (the upper of the two middle values), each column on its own, and the peak is the maximum. **"Growing"** and **"Left"** use one rule for today's engine and for prototype 2: pairs plus evaluations, or kept rows, grow 8 times or more for 4 times the input, or a limit stopped the query. In § 9.2 pairs that PostgreSQL needs as well for a large result do not count as growing; in §§ 9.3 and 9.4 they do. Prototype 2 has no ranges, unlike date types, extension types or DML. The *repair* is the last Issue of § 11.1 that the scenario needs, taken from what each prototype closed: prototype 1 for REGION-RUNNER, prototype 2 for LOOKUPS and REOPEN-KEEP; for the others it is reasoned **[R]**. Where the scenario reads a unit under EXISTS or LIMIT in a part that is opened again, REOPEN-KEEP stands for EARLY-READERS too, which follows it (§ 5.6). A number behind it counts scenarios. A cause code is assigned to a scenario by the first obstacle that its plan met; the codes are in § 2.4. So the counts for each cause show size, not proof.

### 9.1 Known cases, one by one

"After" is prototype 1 at the larger size. The first two groups run over `a(id, team, v varchar(26))`, `b(id, v)` and `k(id)`; the SQL of the three-table cases is below. Prototype 2 makes the correlated NOT EXISTS linear.

| Case | n | PostgreSQL pairs | Pairs | ms | Peak MB | After: pairs, ms, MB | Cause | Repair |
|---|---|---:|---|---|---|---|---|---|
| comma, `int` key | 300, 1200 | 1,200 | 599 / 2,399 | 2 / 7 | 1 / 4 | 1,200, 4, 0.2 | — | — |
| comma, `int` key, and IN (subquery) | 300, 1200 | 2,400 | 90,000 / 1,440,000 | 263 / 4,216 | 239 / 3,836 | 1,200, 8, 5.8 | AND-UNSPLIT | REGION-RUNNER |
| comma, `int` key, and (… OR IN (subquery)) | 300, 1200 | 1,200 | 90,000 / 1,440,000 | 187 / 2,780 | 239 / 3,828 | 1,200, 6, 5.7 | AND-UNSPLIT | REGION-RUNNER |
| comma, `int` key, and NOT EXISTS (correlated) | 300, 1200 | 2,400 | 90,000 / 1,440,000 | 326 / 5,772 | 241 / 3,835 | 1,200, 1,089, 6.3 | AND-UNSPLIT, PER-ROW | REGION-RUNNER, REOPEN-KEEP |
| JOIN … ON, IN in WHERE | 300, 1200 | 2,400 | 599 / 2,399 | 3 / 17 | 3 / 8 | 1,200, 7, 6.3 | — | — |
| comma, `varchar` key | 300, 1200 | 1,200 | 90,000 / 1,440,000 | 263 / 3,712 | 239 / 3,827 | 1,200, 4, 0.2 | KEY-TYPE | REGION-RUNNER |
| JOIN … ON, `varchar` key | 300, 1200 | 1,200 | 90,000 / 1,440,000 | 114 / 1,912 | 1 / 4 | 1,200, 4, 0.2 | KEY-TYPE | REGION-RUNNER |
| JOIN, key only | 300, 1200 | 1,200 | 599 / 2,399 | 3 / 7 | 1 / 4 | 1,200, 4, 0.2 | — | — |
| ON key and a condition, right side | 300, 1200 | 1,200 | 90,000 / 1,440,000 | 69 / 1,216 | 1 / 4 | 1,200, 4, 0.2 | ON-RESIDUAL | REGION-RUNNER |
| ON key and an IN list, right side | 300, 1200 | 1,200 | 90,000 / 1,440,000 | 61 / 1,109 | 2 / 5 | 1,200, 4, 0.4 | ON-RESIDUAL | REGION-RUNNER |
| ON key and a condition, left side | 300, 1200 | 1,200 | 90,000 / 1,440,000 | 82 / 1,096 | 1 / 4 | 1,200, 6, 0.1 | ON-RESIDUAL | REGION-RUNNER |
| ON key and a condition on both | 300, 1200 | 1,200 | 90,000 / 1,440,000 | 89 / 1,169 | 1 / 4 | 1,200, 4, 0.4 | ON-RESIDUAL | REGION-RUNNER |
| the same condition in WHERE | 300, 1200 | 1,200 | 599 / 2,399 | 3 / 5 | 1 / 5 | 1,200, 4, 0.2 | — | — |
| LEFT JOIN, key only | 300, 1200 | 0 | 599 / 2,399 | 2 / 6 | 1 / 4 | 1,200, 3, 0.2 | — | — |
| LEFT JOIN, key and `1 = 1` | 300, 1200 | 0 | 90,000 / 1,440,000 | 86 / 1,120 | 2 / 5 | 1,200, 4, 0.4 | ON-RESIDUAL | REGION-RUNNER |
| LEFT JOIN, condition on the right side | 300, 1200 | 0 | 90,000 / 1,440,000 | 60 / 1,263 | 1 / 4 | 1,200, 4, 0.2 | ON-RESIDUAL | REGION-RUNNER |
| LEFT JOIN, condition on the left side | 300, 1200 | 0 | 90,000 / 1,440,000 | 63 / 1,169 | 1 / 4 | 1,200, 5, 0.0 | ON-RESIDUAL | REGION-RUNNER |
| FULL JOIN, key only | 300, 1200 | 1,200 | 599 / 2,399 | 2 / 8 | 1 / 4 | 1,200, 4, 0.2 | — | — |
| three tables, comma join, `varchar` keys | 30, 120 | 2 | 1,800 / 28,800 | 21 / 147 | 13 / 204 | 121, 3, 0.2 | KEY-TYPE | REGION-RUNNER |
| three tables: and `c.type in (…)` | 30, 120 | 2 | 1,800 / 28,800 | 12 / 183 | 14 / 204 | 121, 3, 0.2 | KEY-TYPE | REGION-RUNNER |
| three tables: and three plain conditions | 30, 120 | 2 | 1,800 / 28,800 | 12 / 189 | 14 / 204 | 121, 3, 0.2 | KEY-TYPE | REGION-RUNNER |
| three tables: and an OR of two conditions | 30, 120 | 2 | 1,800 / 28,800 | 16 / 179 | 13 / 204 | 121, 3, 0.5 | KEY-TYPE | REGION-RUNNER |
| three tables: and IN (subquery) | 30, 120 | 3 | 27,900 / 604,181 (stopped) | 214 / 5,140 | 242 / 7,657 | 121, 4, 1.0 | AND-UNSPLIT, KEY-TYPE | REGION-RUNNER |
| three tables: and (… OR IN (subquery)) | 30, 120 | 2 | 27,900 / 604,181 (stopped) | 141 / 4,625 | 242 / 7,657 | 121, 3, 0.5 | AND-UNSPLIT, KEY-TYPE | REGION-RUNNER |
| three tables: and LIKE with `lower` | 30, 120 | 121 | 1,800 / 28,800 | 10 / 208 | 13 / 205 | 121, 3, 0.5 | KEY-TYPE | REGION-RUNNER |
| three tables: and a text search | 30, 120 | 11 | 60 / 2,640 | 3 / 21 | 1 / 21 | 11, 7, 0.7 | KEY-TYPE | REGION-RUNNER |
| three tables: EXISTS in the select list | 30, 120 | 2 | 1,800 / 28,800 | 10 / 133 | 13 / 204 | 121, 2, 0.5 | KEY-TYPE | REGION-RUNNER |
| three tables: ORDER BY CASE … LIMIT 50 | 30, 120 | 2 | 1,800 / 28,800 | 11 / 148 | 13 / 204 | 121, 3, 0.2 | KEY-TYPE | REGION-RUNNER, SORT-STORE |
| three tables: as a prepared statement | 30, 120 | 2 | 1,800 / 28,800 | 11 / 147 | 13 / 204 | 121, 2, 0.2 | KEY-TYPE | REGION-RUNNER |
| `a, b, c` chain, connected order | 100, 400 | 800 | 398 / 1,598 | 2 / 4 | 1 / 3 | 800, 2, 0.2 | — | — |
| `a, c, b` chain, unconnected first | 100, 400 | 800 | 10,200 / 160,800 | 28 / 415 | 30 / 479 | 800, 2, 0.1 | TEXT-ORDER | REGION-RUNNER |
| the same with JOIN … ON true | 100, 400 | 800 | 10,200 / 160,800 | 16 / 189 | 30 / 479 | 800, 3, 0.3 | TEXT-ORDER | REGION-RUNNER |
| `a.id < b.id and b.id < a.id + 3` | 100, 400 | 797 | 10,000 / 160,000 | 15 / 176 | 16 / 239 | 160,000, 131, 0.2 | NO-KEY, FILTER-ABOVE | ROW-INTERFACE (memory), SORTED-LOOKUPS (time) |
| key in both branches of an OR | 100, 400 | 400 | 10,000 / 160,000 | 12 / 158 | 0 / 1 | 160,000, 172, 0.2 | KEY-IN-OR | LOOKUPS |
| IS NOT DISTINCT FROM | 100, 400 | 160,000 | 10,000 / 160,000 | 26 / 335 | 30 / 478 | 160,000, 74, 0.0 | NO-KEY | LOOKUPS |
| `a.team + 1 = b.id` | 100, 400 | 399 | 10,000 / 160,000 | 18 / 282 | 30 / 478 | 399, 2, 0.2 | KEY-TYPE | REGION-RUNNER |
| `a.team::bigint = b.id` | 100, 400 | 400 | 10,000 / 160,000 | 22 / 335 | 30 / 478 | 400, 2, 0.2 | KEY-TYPE | REGION-RUNNER |
| LATERAL with the key inside | 100, 400 | 400 | 100 / 400 | 12 / 107 | 4 / 6 | 400, 107, 5.2 | PER-ROW | REOPEN-KEEP |
| correlated EXISTS | 100, 400 | 400 | 0 | 8 / 52 | 3 / 5 | 0, 51, 5.1 | PER-ROW | REOPEN-KEEP |
| two derived tables with OFFSET 0 | 100, 400 | 400 | 199 / 799 | 2 / 3 | 1 / 3 | 400, 3, 2.0 | — | — |
| skewed key, everything rejected | 100, 400 | 3,200 | 10,000 / 160,000 | 35 / 409 | 30 / 478 | 3,200, 8, 0.2 | KEY-TYPE | REGION-RUNNER |
| cross join LIMIT 1 | 100, 400 | 1 | 1 | 1 / 1 | 0 | 1, 1, 0.2 | — | — |
| FOR UPDATE | 100, 400 | 400 | 10,000 / 160,000 | 33 / 327 | 37 / 558 | 400, 7, 3.7 | STATEMENT-GIVES-UP | REGION-RUNNER |
| UPDATE … FROM | 100, 400 | 400 | 10,000 / 160,000 | 9 / 77 | 2 / 6 | not built | DML-LOOP | DML-JOIN-1 |
| DELETE … USING | 100, 400 | 0 | 10,000 / 160,000 | 11 / 108 | 0 | not built | DML-LOOP | DML-JOIN-1 |
| MERGE | 100, 400 | 400 | 10,000 / 160,000 | 11 / 86 | 3 / 7 | not built | DML-LOOP | DML-JOIN-2 |

```sql
-- the three-table cases: c = channels, t = teams, tm = team members, cm = channel members; varchar keys
select c.id, t.name from c, t, tm
where (c.teamid = t.id and t.id = tm.teamid and tm.userid = 'u7')
  and (c.type <> 'P' or c.id in (select channelid from cm where userid = 'u7'));
```

The peak of the three-table cases passed 7.6 GB before they were stopped at n = 120; PostgreSQL needs 2 or 3 pairs. Prototype 1 has no lookup for an OR, IS NOT DISTINCT FROM and ranges; prototype 2 needs 400 pairs for the first two.

### 9.2 Forms, keys, conditions and inputs (5,914 scenarios)

Two inputs in twelve forms (comma, INNER, LEFT, RIGHT, FULL, CROSS with WHERE, NATURAL, USING, LATERAL, LEFT LATERAL, parentheses, self-join), 66 kinds of keys, 28 further conditions, 33 kinds of inputs, and joins of three to five inputs.

| Cause | Keys | Place | Scenarios | PostgreSQL pairs | Pairs | Evaluations, larger size | ms | Peak MB | Growing | Left | Repair |
|---|---|---|---:|---:|---|---:|---|---|---:|---:|---|
| KEY-TYPE | chains | three and more inputs, nested | 8 | 240 | 1,800 / 28,800 | 14,400 | 54 / 227 | 242 / 3,832 | 8 | 1 | REGION-RUNNER 7, stays 1 |
| KEY-TYPE | chains | ON | 1 | 4,000 | 354,490 / 2,371,090 | 736 | 1,493 / 4,003 | 64 / 92 | 1 | 0 | REGION-RUNNER |
| KEY-TYPE | citext, composite, range | ON | 105 | 400 | 10,000 / 160,000 | 0 | 15 / 240 | 6 / 10 | 105 | 99 | SORTED-LOOKUPS 99, REGION-RUNNER 3, LOOKUPS 3 |
| KEY-TYPE | citext, composite, range | WHERE | 90 | 400 | 10,000 / 160,000 | 160,000 | 82 / 897 | 33 / 488 | 90 | 84 | SORTED-LOOKUPS 84, REGION-RUNNER 6 |
| KEY-TYPE | equality in an SQL function | ON | 33 | 400 | 7,952 / 14,427 | 0 | 6,003 / 6,002 | 22 / 36 | 33 | 31 | stays 31, REGION-RUNNER 1, REOPEN-KEEP 1 |
| KEY-TYPE | equality in an SQL function | WHERE | 30 | 400 | 8,847 / 16,588 | 16,587 | 5,374 / 6,003 | 47 / 134 | 30 | 28 | stays 28, REGION-RUNNER 2 |
| KEY-TYPE | name = text, date = timestamp | ON | 70 | 400 | 10,000 / 160,000 | 0 | 21 / 251 | 5 / 7 | 70 | 66 | KEY-TYPES 66, REGION-RUNNER 2, LOOKUPS 2 |
| KEY-TYPE | name = text, date = timestamp | WHERE | 60 | 400 | 10,000 / 160,000 | 40,200 | 44 / 370 | 33 / 479 | 60 | 56 | KEY-TYPES 56, REGION-RUNNER 4 |
| KEY-TYPE | row equality | ON | 33 | 400 | 10,000 / 160,000 | 0 | 17 / 218 | 6 / 8 | 33 | 0 | LOOKUPS 32, REGION-RUNNER 1 |
| KEY-TYPE | row equality | WHERE | 30 | 400 | 10,000 / 160,000 | 160,000 | 151 / 1,822 | 67 / 968 | 30 | 0 | LOOKUPS 28, REGION-RUNNER 2 |
| KEY-TYPE | varchar, domains, unlike numbers, expressions, casts, parameters, enum, arrays | WHERE | 629 | 400 | 10,000 / 160,000 | 160,000 | 101 / 1,037 | 67 / 955 | 629 | 0 | REGION-RUNNER 545, REOPEN-KEEP 84 |
| KEY-TYPE | varchar, domains, unlike numbers, expressions, casts, parameters, enum, arrays | ON | 587 | 400 | 10,000 / 160,000 | 0 | 28 / 384 | 6 / 8 | 587 | 0 | REGION-RUNNER 519, REOPEN-KEEP 68 |
| ON-RESIDUAL | `<>` | ON | 3 | 400 | 10,000 / 160,000 | 0 | 89 / 658 | 8 / 120 | 3 | 0 | REGION-RUNNER 2, LOOKUPS 1 |
| ON-RESIDUAL | all others | ON | 1,080 | 400 | 10,000 / 160,000 | 0 | 20 / 261 | 20 / 34 | 1,080 | 0 | REGION-RUNNER 923, REOPEN-KEEP 128, LOOKUPS 29 |
| ON-RESIDUAL | all others | three and more inputs, nested | 4 | 240 | 1,800 / 28,800 | 0 | 18 / 57 | 5 / 60 | 4 | 0 | REGION-RUNNER |
| ON-RESIDUAL | skewed keys | ON | 56 | 408 | 10,000 / 160,000 | 0 | 20 / 384 | 10 / 54 | 56 | 0 | REGION-RUNNER 48, LOOKUPS 5, REOPEN-KEEP 3 |
| NO-KEY | LIKE, containment, function of both sides | ON | 99 | 160,000 | 10,000 / 160,000 | 0 | 22 / 357 | 8 / 9 | 99 | 90 | time stays; memory ROW-INTERFACE 90, REGION-RUNNER 6, LOOKUPS 3 |
| NO-KEY | LIKE, containment, function of both sides | WHERE | 90 | 160,000 | 10,000 / 160,000 | 160,000 | 102 / 1,187 | 67 / 971 | 90 | 81 | time stays; memory ROW-INTERFACE 81, REGION-RUNNER 9 |
| NO-KEY | OR of two keys, `= ANY`, IS NOT DISTINCT FROM | ON | 132 | 160,000 | 10,000 / 160,000 | 0 | 27 / 380 | 7 / 14 | 132 | 0 | LOOKUPS 124, REGION-RUNNER 8 |
| NO-KEY | OR of two keys, `= ANY`, IS NOT DISTINCT FROM | WHERE | 120 | 160,000 | 10,000 / 160,000 | 160,000 | 104 / 1,033 | 66 / 970 | 120 | 0 | LOOKUPS 108, REGION-RUNNER 12 |
| NO-KEY | `<>` | WHERE | 6 | 40,200 | 2,500 / 25,811 | 2,693,758 | 569 / 6,000 | 33 / 480 | 6 | 0 | REGION-RUNNER 5, LOOKUPS 1 |
| NO-KEY | `<>` | ON | 5 | 40,000 | 2,500 / 17,461 | 2,568,394 | 575 / 6,001 | 38 / 68 | 5 | 1 | LOOKUPS 2, REOPEN-KEEP 2, time stays; memory ROW-INTERFACE 1 |
| NO-KEY | range, BETWEEN | ON | 66 | 160,000 | 10,000 / 160,000 | 0 | 30 / 395 | 8 / 12 | 66 | 60 | SORTED-LOOKUPS 60, REGION-RUNNER 4, LOOKUPS 2 |
| NO-KEY | range, BETWEEN | WHERE | 60 | 160,000 | 10,000 / 160,000 | 80,200 | 77 / 888 | 33 / 479 | 60 | 54 | SORTED-LOOKUPS 54, REGION-RUNNER 6 |
| PER-ROW | all others | LATERAL | 288 | 400 | 100 / 400 | 160,000 | 52 / 470 | 39 / 148 | 288 | 26 | REOPEN-KEEP 260, REOPEN-KEEP with SORTED-LOOKUPS 10, time stays; memory ROW-INTERFACE 6, REOPEN-KEEP with KEY-TYPES 4, REGION-RUNNER 2, VOLATILE-PARTS 2, LOOKUPS 2, stays 2 |
| PER-ROW | all others | WHERE above JOIN | 32 | 400 | 99 / 399 | 40,200 | 6 / 68 | 2 / 6 | 32 | 0 | REOPEN-KEEP |
| PER-ROW | all others | three and more inputs, nested | 2 | 240 | 60 / 240 | 28,800 | 59 / 192 | 4 / 7 | 2 | 0 | REOPEN-KEEP |
| PER-ROW | skewed keys | LATERAL | 4 | 8,000 | 500 / 8,000 | 160,000 | 84 / 454 | 5 / 37 | 4 | 0 | LOOKUPS 2, REOPEN-KEEP 2 |
| BLOCKED | `<>` | WHERE | 3 | 0 | 10,000 / 160,000 | 160,000 | 114 / 1,133 | 33 / 479 | 3 | 0 | REGION-RUNNER |
| BLOCKED | all others | WHERE | 210 | 400 | 10,000 / 160,000 | 160,000 | 114 / 1,204 | 67 / 955 | 210 | 0 | REGION-RUNNER |
| BLOCKED | all others | ON | 42 | 360 | 9,000 / 144,000 | 160,000 | 38 / 432 | 33 / 480 | 42 | 0 | REGION-RUNNER 38, REOPEN-KEEP 4 |
| BLOCKED | all others | three and more inputs, nested | 11 | 200 | 959 / 14,639 | 14,400 | 23 / 203 | 1,008 / 3,868 | 11 | 0 | REGION-RUNNER 10, REOPEN-KEEP 1 |
| BLOCKED | skewed keys | WHERE | 17 | 400 | 10,000 / 160,000 | 160,000 | 138 / 1,205 | 33 / 479 | 17 | 0 | REGION-RUNNER |
| AND-UNSPLIT | all others | WHERE | 237 | 320 | 2,500 / 40,000 | 40,200 | 37 / 335 | 239 / 3,827 | 237 | 0 | REGION-RUNNER 135, REOPEN-KEEP 102 |
| AND-UNSPLIT | all others | ON | 16 | 280 | 2,500 / 40,000 | 60,420 | 11 / 143 | 9 / 121 | 16 | 0 | REGION-RUNNER 8, REOPEN-KEEP 8 |
| AND-UNSPLIT | skewed keys | WHERE | 16 | 1,200 | 2,500 / 40,000 | 40,996 | 44 / 354 | 11 / 134 | 16 | 0 | REGION-RUNNER 9, LOOKUPS 4, REOPEN-KEEP 3 |
| KEEPS-OUTPUT | `<>` | all | 48 | 160,000 | 10,000 / 160,000 | 0 | 116 / 1,386 | 60 / 956 | 0 | 0 | ROW-INTERFACE (memory); the pairs are the result |
| KEEPS-OUTPUT | skewed keys | all | 22 | 8,000 | 595 / 8,380 | 400 | 11 / 137 | 33 / 478 | 0 | 0 | ROW-INTERFACE (memory); the pairs are the result |
| KEY-IN-OR | all others | ON | 34 | 400 | 10,000 / 160,000 | 0 | 35 / 399 | 4 / 6 | 34 | 0 | LOOKUPS 33, REGION-RUNNER 1 |
| KEY-IN-OR | all others | WHERE | 30 | 400 | 10,000 / 160,000 | 40,200 | 46 / 505 | 33 / 479 | 30 | 0 | LOOKUPS 28, REGION-RUNNER 2 |
| STATEMENT-GIVES-UP | all others | three and more inputs, nested | 22 | 400 | 10,000 / 160,000 | 160,000 | 132 / 1,238 | 48 / 754 | 22 | 0 | REGION-RUNNER 21, REOPEN-KEEP 1 |
| STATEMENT-GIVES-UP | all others | WHERE | 18 | 400 | 10,000 / 160,000 | 160,000 | 124 / 1,159 | 35 / 480 | 18 | 0 | REGION-RUNNER |
| TEXT-ORDER | all others | three and more inputs, nested | 21 | 240 | 960 / 14,640 | 0 | 16 / 196 | 70 / 3,871 | 21 | 3 | REGION-RUNNER 18, stays 3 |
| none | all others | all | 1,444 | 400 | 199 / 799 | 1 | 4 / 8 | 132 / 245 | 0 | 0 | — |
| **Sum** | | | **5,914** | | | | | | **4,400** | **680** | |

- **What decides.** With an `int` key and no further condition every form is linear except LATERAL. With a further condition in ON no key is, unless an input is empty, one row or a short VALUES list, or the pairs are the result (40 of 1,574). A comma join with an `int` key grows with 8 of the 20 plain conditions, among them `true`, an IN list, IS NULL and LIKE, and with all 8 kinds of subqueries. A CTE as an input makes the comma form and CROSS JOIN with WHERE grow with an `int` key too.
- **Otherwise the kind of an input rarely matters:** with an `int` key and no further condition, tables, views, derived tables, functions, partitioned, inherited and temporary tables and catalogs fall into the same class in each form. The exceptions are LATERAL, which does not grow over an empty, one-row or VALUES input, and one parenthesized join over catalogs, which grows.
- **What is left in prototype 2 (680):** citext, composites and ranges as keys (183), conditions without a cover (172), unlike date types and name (122), range conditions (114), an equality hidden in an SQL function (59), LATERAL items (26: 22 with one of these conditions, 2 over volatile functions, which VOLATILE-PARTS repairs, and the 2 below), and four joins of three to five inputs: two outer joins that fix the order, one with fan-out, and one whose only condition needs two unconnected inputs (`t3.id = t1.id + t2.id`). After the design the hidden equality, the conditions without a cover, their LATERAL forms and those four stay: 243.
- **Two of the 680 have a cause of their own:** `lateral (select * from b y where a.k = 5 and y.k = 5)`, INNER and LEFT, tests 160,000 rows in prototype 2 too. No condition links the outer row with `y`, and prototype 2 keeps nothing in a block over one input without an access, so the filter runs over all rows at each opening **[M]**. The design decides keeping by reads and not by lookups (§ 5.6): 801 instead of 160,001 in prototype 3 **[M]**. REOPEN-KEEP repairs both.

### 9.3 Statements, subqueries and neighbours (281 scenarios)

Each group of twelve statements uses the same conditions: a key, a one-sided and a two-sided condition beside it, `varchar`, a cast, a composite, a key in every branch of an OR, IN, NOT EXISTS, a volatile function, IS NOT DISTINCT FROM and a range. 213 of the 326 scenarios of §§ 9.3 and 9.4 grow today, 70 with prototype 2. SORTED-GROUP and NULL-SCAN are two causes outside joins: grouping by sorting, and a scan for NULLs in NOT IN.

| Group | Scenarios | n | PostgreSQL pairs, median (largest) | Pairs | Evaluations | ms | Peak MB | Growing | Left | Main causes | Repair |
|---|---:|---|---|---|---|---|---|---:|---:|---|---|
| places a join can stand: derived table, view, UNION arm, scalar, IN, CTE | 19 | 100, 400 | 400 (800) | 199 / 799 | 0 / 0 | 5 / 4 | 34 / 548 | 7 | 0 | STATEMENT-GIVES-UP, AND-UNSPLIT, PER-ROW | REGION-RUNNER, REOPEN-KEEP |
| update-from | 12 | 100, 400 | 400 (160,000) | 10,000 / 160,000 | 0 / 0 | 17 / 218 | 5 / 19 | 12 | 12 | DML-LOOP | DML-JOIN-1 |
| delete-using | 12 | 100, 400 | 400 (160,000) | 10,000 / 160,000 | 0 / 0 | 20 / 155 | 4 / 15 | 12 | 12 | DML-LOOP | DML-JOIN-1 |
| merge | 12 | 100, 400 | 400 (160,000) | 10,000 / 160,000 | 0 / 0 | 18 / 137 | 6 / 23 | 12 | 12 | DML-LOOP | DML-JOIN-2 |
| insert-select | 12 | 100, 400 | 400 (160,000) | 10,000 / 160,000 | 10,000 / 160,000 | 65 / 600 | 62 / 963 | 8 | 1 | KEY-TYPE, AND-UNSPLIT, FILTER-ABOVE, NO-KEY, KEY-IN-OR, BLOCKED | REGION-RUNNER, LOOKUPS, ROW-INTERFACE, SORTED-LOOKUPS |
| for-update | 12 | 100, 400 | 400 (160,000) | 10,000 / 160,000 | 10,000 / 160,000 | 91 / 789 | 70 / 1,105 | 12 | 2 | STATEMENT-GIVES-UP | REGION-RUNNER, LOOKUPS, REOPEN-LOCKS, SORTED-LOOKUPS |
| for-share-of-join | 12 | 100, 400 | 400 (160,000) | 10,000 / 160,000 | 0 / 0 | 14 / 164 | 4 / 13 | 11 | 2 | ON-RESIDUAL, KEY-TYPE, NO-KEY | REGION-RUNNER, LOOKUPS, REOPEN-LOCKS, SORTED-LOOKUPS |
| exists-over-join | 12 | 30, 120 | 240 (14,520) | 13,515 / 864,060 | 13,545 / 864,180 | 235 / 5,767 | 38 / 154 | 12 | 1 | STATEMENT-GIVES-UP, PER-ROW | REGION-RUNNER, REOPEN-KEEP, LOOKUPS, SORTED-LOOKUPS |
| in-over-join | 12 | 100, 400 | 800 (160,001) | 10,000 / 160,000 | 10,100 / 160,400 | 73 / 1,885 | 61 / 961 | 12 | 1 | STATEMENT-GIVES-UP | REGION-RUNNER, LOOKUPS, SORTED-LOOKUPS |
| limit | 12 | 100, 400 | 5 (1,606) | 406 / 1,606 | 406 / 1,606 | 2 / 19 | 3 / 11 | 0 | 0 | STATEMENT-GIVES-UP, AND-UNSPLIT, KEY-TYPE, NO-KEY | REGION-RUNNER, LOOKUPS, SORTED-LOOKUPS |
| plpgsql | 12 | 100, 400 | 0 (0) | 10,000 / 160,000 | 10,100 / 160,400 | 35 / 1,372 | 61 / 960 | 8 | 1 | KEY-TYPE, AND-UNSPLIT, FILTER-ABOVE, NO-KEY, KEY-IN-OR, BLOCKED | REGION-RUNNER, LOOKUPS, ROW-INTERFACE, SORTED-LOOKUPS |
| prepared | 12 | 100, 400 | 400 (160,000) | 10,000 / 160,000 | 10,100 / 160,400 | 39 / 1,537 | 61 / 960 | 8 | 1 | KEY-TYPE, AND-UNSPLIT, FILTER-ABOVE, NO-KEY, KEY-IN-OR, BLOCKED | REGION-RUNNER, LOOKUPS, ROW-INTERFACE, SORTED-LOOKUPS |
| update-from, further shapes | 6 | 30, 120 | 240 (240) | 1,800 / 28,800 | 0 / 0 | 9 / 38 | 3 / 33 | 6 | 6 | DML-LOOP | DML-JOIN-1 |
| SELECT forms, further shapes | 6 | 30, 120 | 120 (240) | 900 / 14,400 | 900 / 14,400 | 13 / 195 | 5 / 60 | 5 | 0 | STATEMENT-GIVES-UP, PER-ROW | REOPEN-KEEP, REGION-RUNNER |
| delete-using, further shapes | 1 | 30, 120 | 240 (240) | 27,900 / 1,742,400 | 0 / 0 | 46 / 5,818 | 3 / 30 | 1 | 1 | DML-LOOP | DML-JOIN-1 |
| merge, further shapes | 2 | 30, 120 | 240 (240) | 1,800 / 28,800 | 900 / 14,400 | 6 / 228 | 3 / 28 | 2 | 2 | DML-LOOP | DML-JOIN-2 |
| insert-select, further shapes | 1 | 30, 120 | 120 (120) | 59 / 239 | 0 / 0 | 9 / 50 | 2 / 7 | 0 | 0 | none | — |
| plpgsql, further shapes | 6 | 30, 120 | 0 (0) | 59 / 239 | 0 / 0 | 9 / 12 | 1 / 3 | 1 | 1 | DML-LOOP | DML-JOIN-1 |
| sql-function, further shapes | 3 | 30, 120 | 120 (240) | 59 / 239 | 30 / 120 | 6 / 4 | 0 / 1 | 0 | 0 | none | — |
| prepared, further shapes | 2 | 30, 120 | 120 (120) | 900 / 14,400 | 900 / 14,400 | 15 / 278 | 4 / 60 | 1 | 0 | KEY-TYPE | REGION-RUNNER |
| for-update, further shapes | 5 | 15, 60 or 30, 120 | 120 (120) | 900 / 14,400 | 900 / 14,400 | 11 / 130 | 21 / 1,108 | 3 | 0 | STATEMENT-GIVES-UP | REGION-RUNNER |
| for-key-share, further shapes | 1 | 30, 120 | 120 (120) | 900 / 14,400 | 900 / 14,400 | 13 / 316 | 5 / 75 | 1 | 0 | STATEMENT-GIVES-UP | REGION-RUNNER |
| values, further shapes | 1 | 30, 120 | 6 (6) | 64 / 244 | 0 / 0 | 9 / 2 | 0 / 0 | 0 | 0 | none | — |
| subquery: exists | 8 | 25, 100 or 100, 400 | 400 (800) | 0 / 0 | 5,249 / 80,999 | 91 / 342 | 8 / 68 | 8 | 1 | PER-ROW, STATEMENT-GIVES-UP | REOPEN-KEEP, SORTED-LOOKUPS, REGION-RUNNER |
| subquery: not-exists | 2 | 100, 400 | 400 (400) | 0 / 0 | 10,100 / 160,400 | 30 / 288 | 3 / 6 | 2 | 0 | PER-ROW | REOPEN-KEEP |
| subquery: in | 6 | 100, 400 | 400 (800) | 0 / 0 | 100 / 400 | 68 / 1,014 | 35 / 479 | 2 | 1 | PER-ROW, KEY-TYPE, STATEMENT-GIVES-UP | REGION-RUNNER, REOPEN-KEEP, IN-SET |
| subquery: not-in | 2 | 100, 400 | 400 (400) | 199 / 799 | 100 / 400 | 5 / 6 | 1 / 4 | 0 | 0 | none | — |
| subquery: any-array | 1 | 100, 400 | 0 (0) | 0 / 0 | 100 / 400 | 6 / 49 | 0 / 1 | 0 | 0 | PER-ROW | REOPEN-KEEP |
| subquery: all | 1 | 100, 400 | 0 (0) | 0 / 0 | 100 / 400 | 46 / 908 | 18 / 30 | 0 | 0 | PER-ROW | REOPEN-KEEP |
| subquery: scalar | 7 | 25, 100 or 100, 400 | 400 (400) | 10,000 / 160,000 | 10,100 / 160,400 | 165 / 1,707 | 61 / 962 | 7 | 0 | PER-ROW, AND-UNSPLIT, STATEMENT-GIVES-UP, KEY-TYPE | REOPEN-KEEP, REGION-RUNNER |
| subquery: join-on | 2 | 100, 400 | 800 (800) | 10,000 / 160,000 | 5,050 / 80,200 | 54 / 472 | 3 / 6 | 2 | 0 | ON-RESIDUAL, PER-ROW | REGION-RUNNER, REOPEN-KEEP |
| subquery: left-join-on | 1 | 100, 400 | 800 (800) | 10,000 / 160,000 | 5,050 / 80,200 | 46 / 442 | 3 / 6 | 1 | 0 | ON-RESIDUAL, PER-ROW | REGION-RUNNER, REOPEN-KEEP |
| subquery: left-join | 2 | 100, 400 | 400 (400) | 199 / 799 | 5,150 / 80,600 | 9 / 127 | 3 / 6 | 1 | 0 | PER-ROW | REOPEN-KEEP |
| subquery: lateral | 7 | 25, 100 or 100, 400 | 400 (400) | 100 / 400 | 10,000 / 160,000 | 36 / 282 | 11 / 67 | 5 | 0 | PER-ROW, STATEMENT-GIVES-UP | REOPEN-KEEP, REGION-RUNNER |
| above or below a join: count | 3 | 100, 400 | 160,000 (160,000) | 10,000 / 160,000 | 0 / 0 | 138 / 1,326 | 66 / 956 | 2 | 2 | KEEPS-OUTPUT, FILTER-ABOVE | ROW-INTERFACE, STREAM-CHAIN |
| above or below a join: aggregate | 1 | 100, 400 | 160,000 (160,000) | 10,000 / 160,000 | 0 / 0 | 228 / 1,100 | 67 / 956 | 1 | 1 | KEEPS-OUTPUT | ROW-INTERFACE, STREAM-CHAIN |
| above or below a join: limit | 3 | 100, 400 | 7 (15) | 15 / 15 | 7 / 7 | 11 / 10 | 2 / 9 | 0 | 0 | none | — |
| above or below a join: sort | 4 | 100, 400 | 1,611 (160,000) | 10,000 / 160,000 | 0 / 0 | 240 / 939 | 69 / 956 | 2 | 1 | FULL-SORT, KEEPS-OUTPUT, TEXT-ORDER | SORT-STORE, ROW-INTERFACE, STREAM-CHAIN, REGION-RUNNER |
| above or below a join: distinct | 2 | 100, 400 | 160,000 (160,000) | 10,000 / 160,000 | 10,000 / 160,000 | 246 / 1,834 | 60 / 956 | 2 | 1 | STATEMENT-GIVES-UP, KEEPS-OUTPUT | REGION-RUNNER, ROW-INTERFACE, STREAM-CHAIN |
| above or below a join: distinct-on | 1 | 100, 400 | 400 (400) | 10,000 / 160,000 | 10,000 / 160,000 | 153 / 1,488 | 60 / 956 | 1 | 0 | STATEMENT-GIVES-UP | REGION-RUNNER |
| above or below a join: group-by | 3 | 100, 400 | 400 (160,000) | 10,000 / 160,000 | 10,000 / 160,000 | 120 / 1,431 | 68 / 956 | 3 | 1 | STATEMENT-GIVES-UP, KEEPS-OUTPUT, KEY-TYPE | REGION-RUNNER, ROW-INTERFACE, STREAM-CHAIN |
| above or below a join: window | 2 | 100, 400 | 160,000 (160,000) | 10,000 / 160,000 | 10,000 / 160,000 | 111 / 2,536 | 70 / 977 | 2 | 1 | STATEMENT-GIVES-UP, KEEPS-OUTPUT | REGION-RUNNER, ROW-INTERFACE, STREAM-CHAIN |
| above or below a join: union | 1 | 100, 400 | 800 (800) | 20,000 / 320,000 | 20,000 / 320,000 | 220 / 3,270 | 86 / 1,091 | 1 | 0 | STATEMENT-GIVES-UP | REGION-RUNNER |
| above or below a join: union-all | 1 | 100, 400 | 800 (800) | 299 / 1,199 | 0 / 0 | 9 / 7 | 2 / 5 | 0 | 0 | none | — |
| above or below a join: intersect | 1 | 100, 400 | 800 (800) | 20,000 / 320,000 | 20,000 / 320,000 | 285 / 2,335 | 85 / 1,091 | 1 | 0 | STATEMENT-GIVES-UP | REGION-RUNNER |
| above or below a join: except | 1 | 100, 400 | 800 (800) | 20,000 / 320,000 | 20,000 / 320,000 | 224 / 2,468 | 86 / 1,091 | 1 | 0 | STATEMENT-GIVES-UP | REGION-RUNNER |
| above or below a join: cte | 8 | 15, 60 or 100, 400 | 400 (160,000) | 10,000 / 160,000 | 10,000 / 160,000 | 96 / 1,488 | 79 / 1,025 | 6 | 1 | STATEMENT-GIVES-UP, KEEPS-OUTPUT, TEXT-ORDER | REGION-RUNNER, time stays; memory ROW-INTERFACE, STREAM-CHAIN |
| above or below a join: derived | 4 | 100, 400 | 400 (160,000) | 10,000 / 160,000 | 10,000 / 160,000 | 266 / 2,096 | 73 / 1,025 | 2 | 2 | STATEMENT-GIVES-UP, KEEPS-OUTPUT | OUTER-AND-INPUTS, time stays; memory ROW-INTERFACE, STREAM-CHAIN |
| above or below a join: view | 4 | 100, 400 | 800 (800) | 10,199 / 160,799 | 10,000 / 160,000 | 202 / 1,382 | 61 / 960 | 3 | 0 | STATEMENT-GIVES-UP | REGION-RUNNER |
| above or below a join: rows | 2 | 100, 400 | 400 (400) | 199 / 799 | 0 / 0 | 11 / 29 | 1 / 3 | 0 | 0 | none | — |
| cursor | 3 | 100, 400 | 0 (0) | 2 / 2 | 0 / 0 | 3 / 3 | 1 / 3 | 0 | 0 | none | — |
| hashagg-off | 2 | 100, 400 | 0 (0) | 199 / 799 | 0 / 0 | 8 / 55 | 1 / 4 | 0 | 0 | SORTED-GROUP | SORTED-GROUP |
| hashagg-on | 1 | 100, 400 | 0 (0) | 199 / 799 | 0 / 0 | 3 / 5 | 1 / 4 | 0 | 0 | none | — |
| not-in | 3 | 100, 400 | 0 (0) | 0 / 0 | 100 / 400 | 4 / 22 | 1 / 2 | 0 | 0 | NULL-SCAN | NULL-SCAN |
| instead-of | 2 | 100, 400 | 400 (400) | 0 / 0 | 0 / 0 | 95 / 296 | 6 / 12 | 0 | 0 | DML-LOOP | DML-JOIN-2 |
| pg-database | 2 | 100, 400 | 0 (0) | 0 / 0 | 0 / 0 | 2 / 4 | 0 / 0 | 0 | 0 | DML-LOOP | DML-JOIN-2 |
| partitioned | 3 | 100, 400 | 400 (400) | 10,000 / 160,000 | 0 / 0 | 18 / 140 | 2 / 5 | 2 | 2 | DML-LOOP | DML-JOIN-1 |

What is left apart from DML: the range in each group of twelve; NOT EXISTS under a row lock (two, REOPEN-LOCKS); one correlated IN (§ 6.3, IN-SET); `cross`, `cross-limit` and `cross-then-reject`, which keep their pairs as in PostgreSQL but no longer their memory; a key written outside a derived table, where PostgreSQL is linear (OUTER-AND-INPUTS); and two keys outside a barrier (MATERIALIZED, OFFSET 0), quadratic there too.

### 9.4 Real queries, one by one

"After" is prototype 2 at 30 and 120 for Mattermost, 100 and 400 for Temporal, 10 and 40 for the catalog queries. A size in brackets is the one at which today's engine was stopped; the row then shows smaller sizes for today. 22 of the 45 grow today, one is left.

| Query | n | PostgreSQL: pairs, ms | Pairs | Evaluations | ms | Peak MB | Cause | After: pairs | evaluations | ms | MB | Repair |
|---|---|---|---|---|---|---|---|---|---|---|---|---|
| channel-autocomplete | 15, 60 (120: heap) | 184, 2 | 3,450 / 54,300 | 3,450 / 54,300 | 198 / 1,268 | 60 / 956 | KEY-TYPE, AND-UNSPLIT | 41 / 158 | 245 / 965 | 4 / 9 | 1.0 / 1.8 | REGION-RUNNER |
| user-report | 15, 60 (120: time) | 744, 5 | 15,750 / 844,200 | 1,269 / 20,328 | 129 / 3,106 | 7 / 12 | KEY-TYPE, PER-ROW | 303 / 1,212 | 637 / 2,554 | 18 / 49 | 3.8 / 8.5 | REGION-RUNNER, REOPEN-KEEP |
| favorites-to-sidebar | 30, 120 | 0, 2 | 180 / 2,880 | 66 / 264 | 2 / 16 | 1 / 1 | KEY-TYPE | 0 / 0 | 90 / 360 | 2 / 3 | 0.5 / 0.5 | REGION-RUNNER |
| favorites-migration-or-in-on | 30, 120 | 240, 6 | 1,800 / 28,800 | 90 / 360 | 23 / 133 | 1 / 4 | KEY-TYPE, ON-RESIDUAL | 36 / 144 | 60 / 240 | 3 / 5 | 0.6 / 0.8 | REGION-RUNNER |
| orphaned-sidebar-channels | 30, 120 | 4, 2 | 5,400 / 86,400 | 180 / 720 | 37 / 270 | 3 / 10 | KEY-TYPE, PER-ROW | 2 / 2 | 213 / 843 | 4 / 5 | 0.6 / 0.6 | REGION-RUNNER, REOPEN-KEEP |
| channel-member-counts | 30, 120 | 16, 2 | 480 / 1,920 | 136 / 496 | 17 / 18 | 0 / 0 | KEY-TYPE | 16 / 16 | 150 / 600 | 2 / 3 | 0.3 / 0.1 | REGION-RUNNER |
| member-counts-by-group | 30, 120 | 8, 2 | 240 / 960 | 120 / 480 | 26 / 11 | 1 / 1 | KEY-TYPE | 8 / 8 | 150 / 600 | 2 / 6 | 0.4 / 0.5 | REGION-RUNNER |
| update-last-viewed-at | 30, 120 | 1, 2 | 600 / 2,400 | 30 / 120 | 18 / 7 | 0 / 1 | DML-LOOP | 600 / 2,400 | 30 / 120 | 4 / 7 | 0.5 / 0.7 | DML-JOIN-1 |
| autocomplete-direct-messages | 30, 120 | 524, 3 | 360 / 5,760 | 42 / 168 | 15 / 16 | 1 / 2 | KEY-TYPE | 0 / 0 | 150 / 600 | 7 / 7 | 0.6 / 0.6 | REGION-RUNNER |
| search-group-channels | 30, 120 | 0, 2 | 720 / 11,520 | 72 / 288 | 13 / 27 | 1 / 3 | KEY-TYPE | 12 / 48 | 90 / 360 | 3 / 4 | 0.7 / 0.7 | REGION-RUNNER |
| channel-admins-missing-property | 30, 120 | 312, 9 | 4,170 / 65,280 | 96 / 384 | 74 / 376 | 5 / 14 | KEY-TYPE | 87 / 348 | 180 / 720 | 6 / 11 | 1.1 / 1.8 | REGION-RUNNER |
| team-members-to-add | 30, 120 | 178, 2 | 3,150 / 45,000 | 150 / 600 | 42 / 106 | 2 / 7 | KEY-TYPE | 108 / 432 | 45 / 135 | 3 / 5 | 0.9 / 1.7 | REGION-RUNNER |
| team-members-to-remove | 30, 120 | 232, 2 | 800 / 6,380 | 111 / 417 | 21 / 28 | 3 / 8 | KEY-TYPE | 43 / 160 | 140 / 500 | 4 / 6 | 1.0 / 1.6 | REGION-RUNNER |
| channel-members-minus-group-members | 30, 120 | 58, 8 | 11,820 / 181,200 | 150 / 600 | 189 / 623 | 18 / 51 | KEY-TYPE | 22 / 58 | 90 / 360 | 6 / 7 | 0.8 / 0.8 | REGION-RUNNER |
| parent-posts-or-in-on | 30, 120 | 3,105, 7 | 221 / 3,105 | 257 / 1,020 | 8 / 30 | 1 / 1 | NO-KEY | 13 / 45 | 257 / 1,020 | 3 / 3 | 0.7 / 0.9 | LOOKUPS |
| reply-count-case-key | 30, 120 | 0, 5 | 0 / 0 | 2,160 / 33,600 | 28 / 200 | 1 / 3 | PER-ROW | 0 / 0 | 408 / 1,644 | 5 / 15 | 1.2 / 3.5 | REOPEN-KEEP |
| post-authors-of-team | 30, 120 | 161, 1 | 4,200 / 60,000 | 360 / 1,440 | 47 / 455 | 4 / 14 | KEY-TYPE | 155 / 617 | 155 / 605 | 7 / 5 | 0.3 / 0.3 | REGION-RUNNER |
| delete-sessions-using-tokens | 30, 120 | 24, 1 | 900 / 14,400 | 0 / 0 | 19 / 87 | 0 / 0 | DML-LOOP | 900 / 14,400 | 0 / 0 | 4 / 37 | 0.2 / 0.4 **left** | DML-JOIN-1 |
| compliance-export-comma-and-left-join | 5, 20 (30: heap) | 320, 3 | 570 / 32,660 | 545 / 32,180 | 42 / 934 | 16 / 960 | KEY-TYPE, TEXT-ORDER | 282 / 1,128 | 120 / 480 | 16 / 48 | 6.0 / 18.5 | REGION-RUNNER |
| unread-threads-by-team | 30, 120 | 48, 1 | 1,620 / 25,920 | 66 / 264 | 16 / 208 | 1 / 2 | KEY-TYPE | 7 / 27 | 60 / 240 | 7 / 10 | 0.5 / 0.5 | REGION-RUNNER |
| job-type-summaries | 30, 120 | 16, 4 | 304 / 1,024 | 0 / 0 | 10 / 49 | 1 / 1 | KEY-TYPE | 16 / 16 | 0 / 0 | 3 / 7 | 0.6 / 0.6 | REGION-RUNNER |
| integrity-orphaned-records | 30, 120 | 0, 1 | 0 / 0 | 598 / 2,398 | 27 / 99 | 3 / 11 | PER-ROW | 0 / 0 | 241 / 961 | 7 / 35 | 3.5 / 10.9 | REOPEN-KEEP |
| known-users-self-join | 30, 120 | 12, 1 | 480 / 1,920 | 136 / 496 | 3 / 25 | 0 / 0 | KEY-TYPE | 12 / 12 | 240 / 960 | 2 / 4 | 0.1 / 0.2 | REGION-RUNNER |
| retention-policy-counts | 30, 120 | 95, 3 | 400 / 850 | 0 / 0 | 14 / 18 | 1 / 1 | KEY-TYPE | 40 / 85 | 0 / 0 | 3 / 6 | 0.7 / 0.7 | REGION-RUNNER |
| flagged-posts-for-export | 30, 120 | 20, 6 | 620 / 2,420 | 120 / 480 | 15 / 53 | 1 / 1 | KEY-TYPE | 20 / 20 | 120 / 480 | 3 / 7 | 0.7 / 0.7 | REGION-RUNNER |
| delete-orphaned-preferences-by-ctid | 30, 120 | 48, 3 | 7,200 / 115,200 | 60 / 240 | 70 / 1,010 | 1 / 3 | KEY-TYPE | 24 / 96 | 60 / 240 | 3 / 4 | 0.6 / 1.1 | REGION-RUNNER |
| materialized-view-posts-by-team-day | 30, 120 | 480, 1 | 3,600 / 57,600 | 0 / 0 | 25 / 530 | 2 / 9 | KEY-TYPE | 120 / 480 | 0 / 0 | 2 / 5 | 0.1 / 0.2 | REGION-RUNNER |
| lock-current-execution | 100, 400 | 1, 2 | 300 / 1,200 | 100 / 400 | 5 / 10 | 0 / 0 | KEY-TYPE | 1 / 1 | 100 / 400 | 4 / 10 | 0.7 / 1.0 | REGION-RUNNER |
| lock-current-execution-prepared | 100, 400 | 1, 2 | 300 / 1,200 | 100 / 400 | 4 / 5 | 0 / 0 | KEY-TYPE | 1 / 1 | 100 / 400 | 4 / 6 | 0.4 / 0.7 | REGION-RUNNER |
| all-current-executions-four-part-key | 100, 400 | 400, 1 | 30,000 / 480,000 | 0 / 0 | 63 / 1,028 | 1 / 5 | KEY-TYPE | 100 / 400 | 0 / 0 | 6 / 18 | 1.3 / 4.5 | REGION-RUNNER |
| all-current-executions-comma | 100, 400 | 400, 2 | 2,775 / 41,100 | 2,500 / 40,000 | 62 / 942 | 30 / 477 | KEY-TYPE | 100 / 400 | 0 / 0 | 3 / 18 | 1.2 / 4.4 | REGION-RUNNER |
| all-current-executions-for-update | 100, 400 | 400, 2 | 30,000 / 480,000 | 0 / 0 | 67 / 1,292 | 2 / 6 | KEY-TYPE | 100 / 400 | 0 / 0 | 4 / 22 | 1.8 / 6.7 | REGION-RUNNER |
| gorm/indexes | 10, 40 | 588, 3 | 3,869 / 4,679 | 170 / 230 | 97 / 79 | 34 / 44 | none | 28 / 28 | 361 / 451 | 25 / 84 | 27.7 / 33.3 | — |
| gorm/column-types | 10, 40 | 46, 6 | 1,484 / 1,544 | 2,126 / 2,276 | 148 / 144 | 35 / 38 | KEY-TYPE | 5 / 5 | 2,503 / 2,743 | 51 / 66 | 34.3 / 37.3 | REGION-RUNNER |
| atlas/foreign-keys | 10, 40 | 18, 4 | 6,410 / 7,460 | 173 / 353 | 72 / 66 | 9 / 13 | none | 18 / 18 | 526 / 766 | 23 / 19 | 7.6 / 9.8 | — |
| atlas/checks | 10, 40 | 6, 3 | 34,347 / 137,037 | 173 / 353 | 146 / 267 | 5 / 10 | ON-RESIDUAL | 14 / 44 | 526 / 766 | 6 / 10 | 3.9 / 4.7 | REGION-RUNNER |
| jet/columns | 10, 40 | 16, 2 | 1,261 / 1,381 | 3,902 / 4,652 | 26 / 19 | 6 / 6 | PER-ROW | 16 / 16 | 3,473 / 4,043 | 15 / 19 | 4.7 / 5.5 | REOPEN-KEEP |
| psql/describe-table-columns | 10, 40 | 0, 2 | 21,735 / 23,835 | 24,616 / 27,286 | 778 / 810 | 170 / 170 | PER-ROW, STATEMENT-GIVES-UP | 2 / 2 | 2,851 / 3,301 | 6 / 6 | 0.9 / 0.9 | REOPEN-KEEP, REGION-RUNNER |
| psql/describe-table-indexes | 10, 40 | 7, 1 | 23,691 / 64,101 | 1 / 1 | 93 / 296 | 28 / 33 | ON-RESIDUAL | 124 / 154 | 1 / 1 | 16 / 16 | 11.2 / 17.3 | REGION-RUNNER |
| psql/list-tables | 10, 40 | 40, 1 | 97 / 157 | 439 / 559 | 4 / 7 | 6 / 10 | none | 88 / 148 | 361 / 451 | 4 / 4 | 3.7 / 5.3 | — |
| mattermost/schema-dump | 10, 40 | 1,680, 7 | 21,260 / 91,040 | 216 / 246 | 134 / 288 | 28 / 36 | KEY-TYPE | 50 / 200 | 216 / 246 | 37 / 45 | 27.7 / 36.1 | REGION-RUNNER |
| mattermost/migration-primary-key-columns | 10, 40 | 2, 1 | 2,832 / 3,252 | 10 / 10 | 25 / 21 | 1 / 1 | none | 12 / 12 | 10 / 10 | 9 / 6 | 0.7 / 0.8 | — |
| pgjdbc/primary-keys | 10, 40 | 24, 2 | 3,380 / 3,950 | 405 / 495 | 37 / 20 | 12 / 14 | none | 44 / 44 | 520 / 670 | 16 / 11 | 9.3 / 11.0 | — |
| pgjdbc/imported-keys | 3 (40: heap) | 379, 13 | 56,651 | 11,738 | 2,548 | 2,338 | TEXT-ORDER | 7,427 / 8,267 | 887 / 1,217 | 40 / 33 | 10.4 / 13.1 | REGION-RUNNER |
| pgx/load-types | 10, 40 | 12,080, 9 | XX000 | 0 / 0 | 12 / 14 | 1 / 1 | defect | XX000 | — | — | — | a defect of its own |

`pgjdbc/primary-keys` and `pgjdbc/imported-keys` were written from memory; the tests take the text from the driver. `pgx/load-types` fails with "invalid expression row frame", which is no matter of joins.

**Second round of the Mattermost tests,** ten queries. Sizes 30 and 120, the first also 15 and 60. "After" is prototype 1, for the user report prototype 2.

| Query | n | PostgreSQL pairs | Pairs | Evaluations | ms | Peak MB | After: pairs; ms | Cause, the main one first | Repair |
|---|---|---:|---|---|---|---|---|---|---|
| channel search with OR and IN (subquery) | 15, 60 (120: heap) | 2 | 2,016 / 137,250 | 1,973 / 135,356 | 34 / 1,433 | 31 / 1,920 | 28 / 103; 3.7 / 6.1 | AND-UNSPLIT, then KEY-TYPE | REGION-RUNNER |
| user report | 30, 120 | 1,432 | 191,376 / 13,494,600 | 4,362 / 75,012 | 310 / 19,181 | 6 / 20 | 1,324 at 120; 36 | PER-ROW, ON-RESIDUAL | REOPEN-KEEP, REGION-RUNNER |
| property options, self-join on a `text` key with a constant in ON | 30, 120 | 500 | 31,250 / 500,000 | 375 / 1,500 | 22 / 315 | 1 / 2 | 125 / 500; 2.9 / 7.5 | ON-RESIDUAL | REGION-RUNNER |
| sidebar orphans, NOT EXISTS over a join | 30, 120 | 8 | 19,938 / 395,400 | 399 / 1,916 | 27 / 467 | 4 / 12 | 3 / 4; 5.6 / 12.6 | KEY-TYPE, PER-ROW | REGION-RUNNER, REOPEN-KEEP |
| profiles in a channel | 30, 120 | 240 | 5,310 / 86,280 | 204 / 836 | 12 / 108 | 3 / 10 | 33 / 123; 2.7 / 5.2 | KEY-TYPE | REGION-RUNNER |
| channels of a user | 30, 120 | 16 | 522 / 2,148 | 559 / 2,298 | 4 / 19 | 4 / 17 | 1 / 1; 2.5 / 4.2 | KEY-TYPE, linear | REGION-RUNNER |
| team member count | 30, 120 | 2 | 60 / 240 | 120 / 480 | 2 / 2 | 1 / 2 | 2 / 2; 1.9 / 2.5 | KEY-TYPE, linear | REGION-RUNNER |
| DELETE with IN (subquery) | 30, 120 | 10 | 0 | 1,250 / 5,000 | 13 / 38 | 1 / 3 | 0 / 0; 14.6 / 50.2 | none | — |
| posts for export, six tables | 30, 120 | 4,600 | 65,500 / 1,050,000 | 750 / 3,000 | 109 / 1,486 | 15 / 59 | 780 / 3,120; 8.5 / 29.5 | KEY-TYPE | REGION-RUNNER |
| `a > b` over two series | 30, 120 | 14,400 | 900 / 14,400 | 0 | 2 / 8 | 1 / 9 | 900 / 14,400; 2.2 / 14.2 | NO-KEY; the pairs are the result | ROW-INTERFACE (memory) |

**KEY-TYPE is the most frequent cause among Mattermost's queries, and it is not the main one of the two most expensive.** The channel search makes the same 17,205 pairs at n = 30 with `text` keys; without the OR it makes 1,665 with `varchar` and 54 with `text`. The user report is not helped by `text` keys either (13.5 million pairs), because its subqueries have a further condition in ON and run for each user. The property options have a `text` key from the start. So accepting `varchar` as a key would have repaired queries 4, 5 and 9 and left the ones that stop a server.

### 9.5 Shapes written for the test of the design

103 queries in two sets; what they prove is in § 8.3. Those that still grow in prototype 2, and those that decided something, at n = 120 and 480:

| Query | PostgreSQL | Prototype 2 | After the design |
|---|---|---|---|
| `… join po on po.fieldid in (pf.id, coalesce(nullif(pf.linkedfieldid, ''), pf.id))` | 720 pairs at 480 | 720 (prototype 1: 230,400) | linear, LOOKUPS |
| `… on p.id = m.sender or p.alt < m.id` | 230,400 pairs at 480, 1,920 at 1,920 with indexes | 14,400 / 230,400 | linear, SORTED-LOOKUPS |
| `… on g.mail in (r.mail, 'm1', 'm' \|\| r.cc)`, no index | 14,400 / 230,400 | 315 / 1,275 | better than PostgreSQL |
| `… on row (p.boss, p.grp) is not distinct from row (m.cc, m.grp)` | 14,400 / 230,400 | 4 / 4 | better than PostgreSQL |
| `… on (p.id = m.sender or p.id = m.receiver) is true` | 14,400 / 230,400 | 14,400 / 230,400 | linear, LOOKUPS |
| `… on p.id = m.sender or p.id + m.receiver = 50`; `… or (p.phone \|\| '#') like (m.mail \|\| '#%')` | 14,400 / 230,400 | the same | stays, § 6.3 |
| `(select count(*) from r where r.id < p.id)` | 14,460 / 230,640 rows read | the same | the hits are the work |
| `where p.id in (m.sender, q.boss)` in a subquery over a join | 14,399 / 230,400 pairs | linear in counters, quadratic in time | stays, § 6.3 |
| `c.valid @> o.id and …`; `case when … then o.cu_id = c.cid else …` | quadratic | quadratic | stays, § 6.3 |
| UPDATE FROM, DELETE USING and MERGE with a key in an OR or in a join | linear | quadratic | linear, DML-JOIN-1 and DML-JOIN-2 |
| three tables, IN (subquery), `for no key update of o, s` | linear | 230,880 evaluations; 1,441 without the lock | linear, REOPEN-LOCKS |

### 9.6 What is left out

| Left out | Reason |
|---|---|
| NATURAL and USING with keys that are expressions, casts, ORs or ranges | they allow only equal column names |
| FULL JOIN with a parameter | both servers may refuse it at PREPARE; covered without a parameter |
| Nondeterministic collations | they cannot be created here, there is no ICU |
| Keys of type time, interval, money, bit, xml, boolean, multirange, hstore, further arrays | the engine decides by classes, and each class has a key in the catalogue. The generated test of § 6.2 goes over all types of the catalog |
| Conditions with inputs beyond four conditions; conditions with keys where WHERE stands above JOIN … ON | with an `int` key the condition decides and not the form or the input |
| Every key and condition with three and more inputs | selected ones; the random queries mix them |
| Conditions that raise an error | the semantics cases of § 3 |
| TABLESAMPLE, recursive CTEs, ROWS FROM with several functions, foreign tables as join inputs | in a block that is opened once the join sees rows of a scan or a store like the inputs listed (inferred; TABLESAMPLE was run in both orders). In a part that is opened again: § 6.3 |
| Foreign tables in UPDATE FROM and DELETE USING | need a second server; their loop was read (`dml/foreign_row_mutation.go:184`) |
| COPY (SELECT …), EXPLAIN, CREATE and REFRESH MATERIALIZED VIEW as statements | assumed to run the same query path |
| Row security, foreign key checks, rules | they add conditions and no join form; row security is in § 3.2 |
| Two sessions with a real wait | the counting harness has one session; the lock cases of § 3.2 used two. GENERATED-TESTS adds them as tests |
| Parallel and spilling plans | this engine has neither for joins |
| SERIALIZABLE, RESTRICTIVE policies, WITH CHECK | not tested; the tests need them, the choice of the design does not |

## 10. Memory limit: the decision for the user

**What a statement can still need after the rework:**

- its bounded inputs: at most the tables it reads, once for each place in the text; and what a function in FROM or a recursive CTE returns;
- for each joined input that is needed again and again, its budget (§ 5.5): 256 MB of cells for each, or as many rows as its tables have together, also if these take more: 2.7 GB for a million rows of ten columns. The memory really taken is larger, until BLOCK-STORE 5 to 11 times **[M]**;
- the smaller side of each join between two joined inputs and, while the race runs, as many rows of the other side or its budget. Where both return more rows than their tables hold, this grows with the pairs that they return;
- what the query asks for at once: the result, a sort without LIMIT, a window, groups, distinct rows, the distinct values of an IN subquery, a CTE that is read more than once. In a subquery too, where it is kept for the next outer row. Over a join each can be as large as all pairs.

It never needs memory for pairs that a condition rejects, for copies of rows that are only passed on, or for each opening of a subquery.

**The question.** So a statement can still ask for more than the machine has. Today the operating system then stops the whole server, with every session. `work_mem` is accepted and ignored, and no execution code raises 53200. What should happen?

| | Neither | **Limit, error 53200 (recommended)** | Spill to disk |
|---|---|---|---|
| Such a statement | the server is killed | that statement fails, the server and the other sessions go on | succeeds slowly, as in PostgreSQL |
| Difference from PostgreSQL | a crash | an error where PostgreSQL would succeed, only above the limit | none |
| Cost | none | small, one Issue: after BLOCK-STORE all stores are one type, so one count and one check for each block | large: external sort, hash batches, row stores and a row format on disk, temporary files and their limit |
| Risk | the present one | a limit that is too low fails working statements | much new code on the busiest paths, each operator separately |
| In practice | a test run dies without a message | the test that asked for too much fails with a message that names the store | the test passes, after a long time |

**Recommendation: the limit, on by default. [R]**

- **Counted:** the memory that every store of a statement really takes: build sides and their tables, both sides of a race, kept parts (each with its own limit in bytes, § 5.5), sort, window, groups, distinct rows, CTE stores, the result, changed DML targets. **Not counted:** the tables of the database, and one huge value that a single expression builds (`repeat`, `string_agg`). That is a known gap.
- **Two limits:** a quarter of the memory that the process may use for one statement, and a half for all statements together. The base is `GOMEMLIMIT`, else the container's limit, else the machine's memory: 4 GB for one statement on a machine with 16 GB, 512 MB in a container with 2 GB. This limit goes before the budget of a unit: one store may take at most half of it, also with no more rows than its tables, and then the unit is computed again instead of failing the statement. In a process with less than 2 GB that is less than 256 MB [R]. The Epic's queries and the other known cases needed at most 67 MB in prototype 6, the user report at n = 1,200; today's worst case is stopped at more than 7 GB.
- **It can be switched off:** each limit is a setting, and 0 means none. It is not `work_mem`: PostgreSQL succeeds beyond `work_mem`, and applications set it low.
- **The error** names the limit, the statement's count, the largest store by kind and rows, and the setting. The transaction is in the state of any failed statement.
- **Why not spilling now:** the tables are in memory already, so what the inputs bound fits wherever the data fits. What does not fit is a result, a sort or a join of results as large as all pairs. That is rare, and spilling can still be added behind the same store.

No other step waits for the answer. MEMORY-LIMIT stays a draft until it is given; with "neither" it is dropped, with "spill" it is replaced by an Epic of its own.

## 11. Work order

### 11.1 The steps

Sizes are changed lines without tests: S up to 400, M up to 1,200, L up to 3,000. The basis is the lines of the prototypes where they built the part (§ 8.5), taken as the lower end. REOPEN-KEEP took about 1,500 there with the check of I8 and is at the lower end of L; SMALLER-SIDE has the least room in its size. EARLY-READERS has no prototype to count; its size is an estimate [R].

| Issue | Delivers | After it | Needs | Size |
|---|---|---|---|---|
| SCENARIO-TESTS | the counters of § 6.2, the scenarios of § 9 and the shapes of § 8.4 as tests with PostgreSQL's rows and growth, the list of known limits, the gate of § 5.8 with its baseline, the comparison of every query with today's engine | the state is measured on every change | — | L, tests |
| GENERATED-TESTS | the generators and random queries of § 6.2 with the wrapping test of I7, joins of two units of all four kinds in which either side ends first, the switch of the cover check, the mutation test, subqueries of two and three levels for I8, 40 queries that count function calls, lock tests with two sessions | unknown shapes are tested | SCENARIO-TESTS | L, tests |
| ROW-INTERFACE | cursors, `materialize`, `Demand` with "reads every row"; filter, aggregate, limit, projection, DISTINCT, set operations and subqueries read row by row | **a rejected pair is no longer stored** where a filter, aggregate, LIMIT, DISTINCT or set operation reads the join. Inside a derived table, view, CTE or UNION ALL it still is until STREAM-CHAIN, and under a sort or window until SORT-STORE | SCENARIO-TESTS | M |
| CONDITION-OWNER | `Plan`, `Describe`, `KeyFor` for plain keys, placement with the rule for volatile filters of § 5.3, bounded or unit, the order and the form of each step (§ 5.5), the check of the window. **Nothing executes its result yet;** in test builds it runs and is checked for every block. REGION-RUNNER starts to use it | no change of behaviour | SCENARIO-TESTS | M–L |
| REGION-RUNNER | the step of § 5.5 in the forms Added and Opened, and of the form Sides line 2: a prefix that is one bounded input is stored and the unit streams. For every kind of join and every SELECT context; row locks, EXPLAIN, the cover check | **a join stores bounded inputs and no pairs; a hashable equality is a lookup, whatever stands beside it and wherever the join is.** Until SMALLER-SIDE a unit is still stored whole where lines 1 and 3 belong | ROW-INTERFACE, CONDITION-OWNER, GENERATED-TESTS, STREAM-CHAIN | L |
| SMALLER-SIDE | the race of § 5.5: one loop with its three lines, and the budget of a unit; EXPLAIN ANALYZE names the side that was stored | **in every block that is opened once a join is stored only as the side that ends first or within its budget;** what functions and operators hold themselves stays (§ 6.3) | REGION-RUNNER | M |
| INLINE-UNITS | a plain unit without a block (§ 5.5), on either side of a race too; the way of a conjunct with an outer frame into a unit (§ 5.3), **behind a test switch** | no copies and allocations for plain views and derived tables | SMALLER-SIDE, OUTER-AND-INPUTS | M |
| STREAM-CHAIN | derived table, view, CTE read once and UNION ALL pass rows, a function in FROM those that it holds; the result keeps only the output columns | **nothing above a join copies its rows;** the result holds only what it returns | ROW-INTERFACE | M |
| OUTSIDE-READS | `Outside` and the table of kinds for plan nodes | no change of behaviour | CONDITION-OWNER | S–M |
| REOPEN-KEEP | § 5.6 without locks and for readers of every row, and units kept within their budget. For a reader that may stop early it keeps the plan and the bounded inputs only; units, operators over units, UNION ALL, recursive CTEs and functions in FROM run there as before. For a unit past its budget it turns on the way of INLINE-UNITS. An operator that holds rows, over a unit, is computed once and kept whole. **It owns the numbers of the budget** and confirms them on all scenarios, with the limit of 1.2 times today's time and `work` (§ 5.8) | **correlated parts with a lookup cost their matches**, except the kinds of input in § 6.3, parts that are volatile or locked, and units under EXISTS or LIMIT; **the user report meets the Epic's limit up to n = 1,200,** which this Issue has to show (§ 8.2) | INLINE-UNITS, OUTSIDE-READS, BLOCK-STORE | L |
| EARLY-READERS | the rule of § 5.6 for readers that may stop early: nothing is computed before it is asked for, what is there is kept as far as it came, and the way back to today's rule for each kind of part | **views, operators, recursions and functions under EXISTS and LIMIT are not computed again for each outer row within their budget,** and no query is slower there than 1.2 times today, except where a plain unit passes its budget (n3) | REOPEN-KEEP | M |
| VOLATILE-PARTS | a function in FROM whose arguments read nothing from outside is called once (§ 5.6); a volatile one is run to its end for every reader **[R]**, after a comparison with PostgreSQL 18.6; the cause of extra calls in LATERAL items | function calls as in PostgreSQL where it fixes them | REOPEN-KEEP | S |
| DML-JOIN-1 | § 5.7 for UPDATE FROM and DELETE USING | **no state of these grows with the pairs** | REGION-RUNNER, SMALLER-SIDE; GRIND/BEFORE-UPDATE-TRIGGER-SAME-STATEMENT, which is done | M–L |
| DML-JOIN-2 | § 5.7 for MERGE, INSTEAD OF views, foreign targets and `pg_database` | the same for these | DML-JOIN-1 | M–L |
| LOOKUPS | covers with alternatives for equality, truth tests and negation | keys inside OR, IN lists, `= ANY`, IS NOT DISTINCT FROM, row equality | REGION-RUNNER, SMALLER-SIDE | M–L |
| KEY-TYPES | key domains for name with text, date and time, ltree, hstore; the property test | an equality is a lookup for every type with a hash here | REGION-RUNNER, SMALLER-SIDE | M |
| SORTED-LOOKUPS | the sorted prober; ranges; types with an order only | ranges, BETWEEN, citext, range types, composites | LOOKUPS, KEY-TYPES | M |
| PLAN-PASS | the plan is made once after binding and shared by EXPLAIN and prepared statements | no plan work for each execution or outer row | REGION-RUNNER | M |
| OUTER-AND-INPUTS | conditions on the nullable side, reduction also by the ON of an inner join above, filters offered to derived tables with the answer whether they were accepted | a condition on the nullable side is tested once for each row and not for each pair; a condition written outside a derived table or view works inside it | REGION-RUNNER, SMALLER-SIDE | M |
| REOPEN-LOCKS | kept parts in blocks with row locks | correlated parts under FOR UPDATE | REOPEN-KEEP, LATERAL-IDENTITY | S–M |
| LOCK-RECHECK | the recheck runs the region | LEFT JOIN with FOR UPDATE keeps the row that lost its partner | REGION-RUNNER, SMALLER-SIDE | M |
| LATERAL-IDENTITY | table occurrences from the plan | FOR UPDATE over LATERAL in LATERAL returns rows | REGION-RUNNER | S |
| IN-SET | IN over a subquery that reads nothing from outside keeps its distinct keys and probes them with `KeyFor` (§ 5.6); a correlated IN offers its equality to the subquery as a lookup | IN over an outer CTE, int with bigint; IN correlated by something other than an equality **[R]** | KEY-TYPES, REOPEN-KEEP | M |
| FULL-LEGALITY | PostgreSQL's rule for FULL JOIN, after reduction, and for a MERGE with both NOT MATCHED kinds | the differences of § 3.2 | LOOKUPS, KEY-TYPES, OUTER-AND-INPUTS, DML-JOIN-2 | S |
| SORT-STORE | the sort's own store, top-N, window, DISTINCT ON | ORDER BY … LIMIT is bounded by limit + offset | ROW-INTERFACE | M |
| BLOCK-STORE | stores in blocks of fixed size with counts | the peak is what is kept | ROW-INTERFACE | M |
| REMOVE-OLD | deletes the old hash, association and flags with their unit tests | one implementation | REGION-RUNNER | S |
| NULL-SCAN | `> ALL`, NOT IN over rows with NULLs and `= ANY (ARRAY(SELECT …))` no longer read the whole kept result for each row; an ordered comparison keeps two values (§ 5.6) | three causes beside joins | IN-SET | S–M, not measured |
| SORTED-GROUP | grouping by hash also with `enable_hashagg = off` | the setting no longer chooses a quadratic algorithm | SCENARIO-TESTS | S, not measured |
| MEMORY-LIMIT | § 10. **Draft** until the user has decided | an error instead of a dead server | BLOCK-STORE | S–M |

Later and outside this work: GRIND/KEY-THROUGH-OPERATORS, outer keys that pass a grouping, DISTINCT, set operation, sort or window (§§ 6.3, 7); KEY-FILTER and OUTER-IN-REGION (§ 6.3); BUILD-SIDE, the smaller side for bounded inputs; constants over equalities; hashes for the ordered types; the size of a value. INDEX-LOOKUP-JOIN of [INDEX-ACCESS](PG18-ARCH-INDEX-ACCESS.md) § 10 needs REGION-RUNNER, PLAN-PASS, LOOKUPS and REOPEN-KEEP; INDEX-LOOKUP-DML-JOIN needs DML-JOIN-1 and DML-JOIN-2.

### 11.2 Order

The table of § 11.1 has 29 steps and the draft MEMORY-LIMIT.

**No step depends on the answer about the memory limit except MEMORY-LIMIT itself,** so all the others can start before it is given.

Memory first: the steps are ordered so that `master` has a store without a bound for as short a time as possible.

1. SCENARIO-TESTS.
2. ROW-INTERFACE, CONDITION-OWNER, GENERATED-TESTS.
3. STREAM-CHAIN and SORT-STORE; beside them OUTSIDE-READS and BLOCK-STORE, and MEMORY-LIMIT directly after BLOCK-STORE, only if the user wants it; its guard would be worth most while the next steps are not done. REOPEN-KEEP needs BLOCK-STORE, because before it a kept row takes 5 to 11 times its cells, and the numbers of the budget have to be confirmed on the final stores. Until then SMALLER-SIDE counts the bytes itself.
4. REGION-RUNNER, and directly after it SMALLER-SIDE. Nothing else that changes the step or its inputs goes between the two: every such Issue depends on SMALLER-SIDE. Of the steps that need REGION-RUNNER only PLAN-PASS, LATERAL-IDENTITY and REMOVE-OLD can run beside it: they do not change the step. PLAN-PASS changes only when the plan is made. It must not depend on SMALLER-SIDE, because it is merged together with REGION-RUNNER if that one misses the speed gate by plan work (§ 5.8).
5. DML-JOIN-1, then DML-JOIN-2; beside them OUTER-AND-INPUTS, INLINE-UNITS, REOPEN-KEEP, EARLY-READERS, VOLATILE-PARTS, in this order.
   From REOPEN-KEEP on every step has to keep the limit of 1.2 times today's time and `work`, with the exceptions of § 5.8. EARLY-READERS is a step of its own, because REOPEN-KEEP is large already and must not carry a part that was never built.
6. LOOKUPS, KEY-TYPES, PLAN-PASS, LOCK-RECHECK, LATERAL-IDENTITY, REMOVE-OLD.
7. SORTED-LOOKUPS, REOPEN-LOCKS, IN-SET, NULL-SCAN, SORTED-GROUP, FULL-LEGALITY.

| Store without a bound in `master` today | Gone after | Step |
|---|---|---:|
| rejected pairs below a filter, aggregate, DISTINCT, LIMIT | ROW-INTERFACE | 2 |
| copies of joined rows in derived tables, views, CTEs, UNION ALL | STREAM-CHAIN | 3 |
| the whole input of a sort under LIMIT | SORT-STORE | 3 |
| rejected pairs in every other place of a SELECT; a unit that comes first or follows one bounded input | REGION-RUNNER | 4 |
| a unit in every other place of a block that is opened once | SMALLER-SIDE | 4 |
| all pairs of UPDATE FROM and DELETE USING; of MERGE, INSTEAD OF views, foreign targets | DML-JOIN-1; DML-JOIN-2 | 5 |
| a unit that a reopened block keeps whole | REOPEN-KEEP; under a reader that may stop early EARLY-READERS | 5 |
| an operator over a unit that a reopened block keeps whole | none (§ 6.3); later GRIND/KEY-THROUGH-OPERATORS | — |
| the result, a sort, a window or groups over all pairs | none; what happens then is the question of § 10 | — |

No step adds a store. **An outer key does not reach into a unit before REOPEN-KEEP,** and through a grouping, DISTINCT or another operator not at all. It serves units that run at each opening. Until there is a budget, a unit that nothing changes is computed once and kept whole, as today, and running it at each opening instead would cost a power. So INLINE-UNITS builds the way, and only tests use it.

After REGION-RUNNER the queries of § 8.4 with a join as an input take 0.41 to 0.83 of today's time, with a unit stored where a race belongs and without STREAM-CHAIN; with the race 0.44 to 0.83 **[M]**, noise included.

**Two orders were chosen for memory against convenience.** STREAM-CHAIN goes before REGION-RUNNER, or a unit would stream into a copy that holds all of its rows: 1,057 MB at n = 400 although the join stores one row **[M]**. It feeds from the present join runner until then, which nobody has tried [R]. If that fails, one copy stays directly above the present join until REGION-RUNNER, as today. And SMALLER-SIDE goes before INLINE-UNITS, so it reads blocks in turns first; INLINE-UNITS then brings plain units to either side of it.

**Why volatile functions come early.** Prototype 2 called a function 600 times in one query where today's engine calls it 20 times (§ 5.3). The repair is one row of the placement rules: CONDITION-OWNER contains it, REGION-RUNNER checks it, and the regression never arrives. VOLATILE-PARTS brings the other, older differences.

**The Epic's two queries.** Channel autocomplete: memory after ROW-INTERFACE, time after REGION-RUNNER. User report: within the limit at the size of the evidence after REGION-RUNNER, but with quadratic growth; linear after REOPEN-KEEP. So the criterion is met after REOPEN-KEEP.

### 11.3 What a user can notice

Errors, DML and FULL JOIN move towards PostgreSQL's measured behaviour. Row order and the number of calls change only where PostgreSQL does not fix them.

- The first failing row decides which error is raised; a condition on one input raises there (§ 3.2).
- Row order without ORDER BY changes where today's plan builds a product; where a unit that is written second streams, so that the rows come in its order; where a LEFT JOIN with a unit on its right returns the unmatched rows last; and after a race. The same statement on the same data gives the same order every time.
- EXPLAIN prints the steps that run.
- UPDATE FROM, DELETE USING and MERGE apply pair by pair; beside a unit in the order of the unit.
- A volatile function can be called more or less often than today.
- An error in a view in a subquery, for a row that no outer row asks for, no longer ends the statement if the outer key passes into the view. Under a grouping or DISTINCT it does, as today. Under EXISTS and LIMIT only a row that was asked for can raise one, so no query fails there that works today [R].
- A subquery over a large view can take longer than today: past its budget the view is computed again for each outer row (n3 in § 6.3), under EXISTS, LIMIT and IN too.
- A FULL JOIN that PostgreSQL refuses is refused.

### 11.4 What is not measured yet, and what refutes it

| Promise | Issue | Refuted if | Then |
|---|---|---|---|
| A rejected pair is dropped with the present runner | ROW-INTERFACE | Quickcheck fails because of it; one focused test failed when it was tried | that bound comes with REGION-RUNNER |
| Volatile filters after the lookup | CONDITION-OWNER has the rule, REGION-RUNNER measures it | the query of § 5.3 calls `f` more than 140 times, PostgreSQL's number | REGION-RUNNER is not merged until the rule is repaired |
| Security levels | REGION-RUNNER | a fixed outcome of PostgreSQL differs in a row security case | — |
| Ranges are lookups | SORTED-LOOKUPS | the range queries of § 9 still grow on selective data, or rows or their order differ from the scan | ranges stay in § 6.3 |
| Keys in a common domain | KEY-TYPES | one pair of values where the operator and the keys disagree | that pair of types is scanned |
| Covers are complete | LOOKUPS, REGION-RUNNER | the cover check of § 6.2 reports a missed pair | that form loses its line in `cover` |
| A product is taken with the filtered input | CONDITION-OWNER has the rule, REGION-RUNNER measures it | `work` of the query of § 5.5 grows by 8 or more for four times the input in one of the 24 orders of its FROM list | § 6.3 names the shape, and the check of I4 excepts it |
| The bounds of a race (§ 6.1), measured in prototype 6 | SMALLER-SIDE | a step holds more in any test | a fault of the loop: its bound does not depend on the query |
| Line 1 of the race costs no power under LIMIT and EXISTS while the unit is within its budget, measured in prototype 6 | SMALLER-SIDE | pairs plus evaluations there are above 1.1 times today's | line 3 without line 1: rows and memory are safe, the early end can be lost, and § 6.3 names the shape |
| The numbers of the budget: 16 times, at least 8,192 rows, measured in prototypes 6 and 7 | REOPEN-KEEP | a scenario or a query of § 8.3 with a kept unit, within the budget or past it, needs more than 1.2 times today's time or `work` and is not in § 6.3, in "Slower than today" or among the limits of a unit | other numbers; the rule stays |
| The limit in bytes: 256 MB of cells for a unit with more rows than its tables, measured in prototype 7 | SMALLER-SIDE builds it, with a count of its own until BLOCK-STORE; REOPEN-KEEP confirms it | the cells of a store exceed it by more than one row, after BLOCK-STORE one block, a view that joins two tables one to one, or a large to a small one, passes it, or counting costs more than § 5.8 allows | a unit whose kept rows hold values of its own gets 8,192 rows only, until BLOCK-STORE counts |
| A unit that holds its rows itself is stored where it is added if the reader reads every row, and a sort or a window is raced (§ 5.5), measured in prototype 7b; EXCEPT is **[R]** | SMALLER-SIDE | one of them takes more memory so than as a race, or a query without ORDER BY loses PostgreSQL's row order by it | that kind is raced under every reader |
| A plain unit without a block forms the pairs of its block | INLINE-UNITS | rows differ, or `work` by more than 2 %, or the plans for views 16 deep are more than 2.5 times those for 8 deep | that unit stays a block |
| A unit streams beside the target of UPDATE and DELETE | DML-JOIN-1 | a result that PostgreSQL fixes differs | the unit is raced against the target |
| Volatile and unknown conjuncts, and a missing lookup, do not decide what is kept | REOPEN-KEEP | `builds` is above 1, or `work` grows by more than 5 for four times the input, in the queries of §§ 5.3 and 9.2 | such a block is built again at each opening, and § 6.3 names it |
| Kept parts are never stale (I8), measured in prototypes 7b and 7e with two checks; one check for all stores is **[R]** | REOPEN-KEEP | one difference between kept and fresh in any test, or from PostgreSQL in the random queries over parts that are opened again (§ 6.2), with budgets of one, a few and many rows; or outer values such as 1.0 and 1.00 taken as the same | that kind reads "everything"; if only a change of keys causes it, rows computed with a key inside are never kept for a later opening, which costs time and no row. If one check does not cover the captured rows of a view, the view keeps its own |
| An error in the filling of a unit is not the statement's if a key passes into it (§ 5.6), for a reader of every row; measured in prototype 7e for plain units. For a reader that may stop early only while the present prefix row has used no row of the unit **[R]** | REOPEN-KEEP; EARLY-READERS | a query fails that PostgreSQL answers with the key inside, or an error that the run with the key raises is lost, or a cancellation or an internal error is; or, for the second, a row is missing or comes twice after an error in the filling | the error is the statement's, as today, and § 3.2 names the difference |
| Under a reader that may stop early REOPEN-KEEP changes nothing but the plan and the bounded inputs (§ 5.6) **[R]** | REOPEN-KEEP | a query of the second table of "Slower than today" in § 6.3 takes more than 1.2 times today's time (from 50 ms on), `work` or peak (from 16 MB on), or ends with a new error | REOPEN-KEEP is not merged until it is repaired |
| Nothing is computed before it is asked for, and what is there is kept as far as it came (§ 5.6) **[R]** | EARLY-READERS | one of those queries, or one of the scenario sets, passes the same limits, unless its plain unit passes the budget (n3): that is reported with both numbers; or an error appears that neither today's engine nor PostgreSQL raises; or a row is missing or comes twice in the random queries over parts that are opened again, with budgets of one, a few and many rows. A part that is half there is where prototype 6 returned wrong rows (§ 5.5) | that kind of part runs as today |
| A budget passed in the middle of an opening: the prefix row on its way goes on to the end, and those after it run with the part started anew (§ 5.6) **[R]** | EARLY-READERS | in a block with a prefix of its own, with budgets of one, a few and many rows, a pair is missing or comes twice, or the part is computed more than once more in that opening | such a block runs as today |
| Correlated IN: its equality is a lookup inside the subquery, NULLs are decided apart | IN-SET | the query of § 6.3 forms more than 800 pairs at n = 400 or grows by 8 or more for four times the input, or one result with NULLs differs from PostgreSQL | the equality is not offered; the case stays in § 6.3 |
| A subquery without outside reads leaves only its distinct keys, or two values | IN-SET, NULL-SCAN | its rows are read for an outer row, or a result with a NULL value, a NULL probe, no row or NaN differs from PostgreSQL | that comparison keeps its list, as today, and § 6.3 names it |
| A volatile function in FROM whose arguments read nothing from outside is called once and run to its end, for every reader (§ 5.6) **[R]** | VOLATILE-PARTS, which compares it with PostgreSQL 18.6 before it builds it | a function in FROM that calls `nextval`, under EXISTS and under LIMIT 1, leaves the sequence at another value than PostgreSQL | the rule follows what PostgreSQL does; until then the function runs as today |
| Kept parts under row locks | REOPEN-LOCKS | a two-session test differs from PostgreSQL | parts with lock targets are not kept |
| Rows pass above the join; the width of the result | STREAM-CHAIN | a store exists that § 6.1 does not list | — |
| The DML consumer | DML-JOIN-1, DML-JOIN-2 | a store exceeds the targets changed plus the match marks | — |
| FULL JOIN rule | FULL-LEGALITY | one cell of key kind × further condition × reduction differs from PostgreSQL | the rule is corrected |
| Sort, top-N, blocks | SORT-STORE, BLOCK-STORE | a top-N store exceeds limit + offset, or a peak exceeds 1.2 times what is kept | — |
| Ordinary queries stay fast | every step | § 5.8 | the Issue stops and asks |

**No step waits for another prototype.** What is not measured sits behind a seam that the prototypes used, and falls back to a scan, to building again or, for EARLY-READERS, to today's way, none of which changes a result.

**Found on the way:** `IN (SELECT …)` over citext, isbn13 and seg fails with 0A000; that is GRIND/EXTENSION-EQUALITY-CONTEXTS. A CTE that is `NOT MATERIALIZED` and read twice loses rows if it reads a view (§ 8.1); that is GRIND/CTE-TWO-READERS. Three other defects are repaired since the commit that this document describes: `ctid` of a catalog stopped the server, a filter over a derived table could skip a conjunct, and a row that the statement's own trigger had changed was updated again.
