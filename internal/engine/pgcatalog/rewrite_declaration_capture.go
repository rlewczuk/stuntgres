package pgcatalog

import (
	"context"
	"fmt"
	"strconv"
	"sync"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/sqltype"
)

// CaptureBuiltinRewriteDeclarations attaches the released action payload of each
// nonzero-rule declaration to its unpublished seed owner. A payload is built when
// it is first read, from the immutable catalog that seed returns by then. Parsed
// canonical syntax remains presentation metadata.
func CaptureBuiltinRewriteDeclarations(read catalog.Read, seed func() catalog.Read) error {
	attached := 0
	for _, record := range builtinViews {
		if record.returnRule == 0 {
			continue
		}
		owner, ok := read.Relation(ids.ObjectAddress{ClassID: ids.RelationClassID, ObjectID: record.oid})
		if !ok || owner.CatalogReturnRule != record.returnRule || !owner.CatalogView || record.declaration == nil || record.declarationErr != nil {
			return fmt.Errorf("stuntgres: invalid builtin rewrite seed")
		}
		build := builtinRewriteQueries[record.oid]
		if build == nil {
			return fmt.Errorf("stuntgres: missing builtin rewrite payload %d", record.oid)
		}
		declaration := *record.declaration
		declaration.canonical = record.declaration
		declaration.action = sync.OnceValues(func() (*sqltype.NodeTreePayload, error) {
			a := newRewriteAnalysis(context.Background(), seed())
			payload := a.List(build(a))
			return payload, a.err()
		})
		owner.CatalogRewriteDeclaration = &declaration
		attached++
	}
	if attached != len(builtinRewriteQueries) {
		return fmt.Errorf("stuntgres: incomplete builtin rewrite inventory")
	}
	return nil
}

// builtinRewriteQueries is the complete released Query inventory, by relation.
var builtinRewriteQueries = map[ids.OID]func(*rewriteAnalysis) *sqltype.NodeTreePayload{
	ProgressCopyOID:          progressCopyQuery,
	ProgressCreateIndexOID:   progressCreateIndexQuery,
	ProgressAnalyzeOID:       progressAnalyzeQuery,
	ProgressClusterOID:       progressClusterQuery,
	StatDatabaseOID:          statDatabaseQuery,
	StatSubscriptionOID:      statSubscriptionQuery,
	StatSubscriptionStatsOID: statSubscriptionStatsQuery,
	StatWALOID:               statWALQuery,
	SeclabelsOID:             seclabelsQuery,
}

// progressQuery is pg_stat_get_progress_info(command) s LEFT JOIN pg_database d
// with the common leading targets.
func (a *rewriteAnalysis) progressQuery(command string) *rewriteQuery {
	q := a.query()
	columns := append(rewriteColumns(23, "pid"), rewriteColumns(26, "datid", "relid")...)
	for j := 1; j <= 20; j++ {
		columns = append(columns, rewriteColumns(20, "param"+strconv.Itoa(j))...)
	}
	s := q.function("s", columns, false, a.Function(3318, 2249, 0, 100, 0, true, a.text(command)))
	d := q.table(1262, "d")
	q.from = []*sqltype.NodeTreePayload{q.join(q.item(s), d, true, a.oidEqual(q.v(s, 2), q.v(d, 1))).node}
	q.column("pid", s, 1)
	q.column("datid", s, 2)
	q.column("datname", d, 2)
	q.column("relid", s, 3)
	return q
}

func (q *rewriteQuery) progressColumns(first int, names ...string) {
	for i, name := range names {
		q.column(name, 1, 3+first+i)
	}
}

func (q *rewriteQuery) param(n int) *sqltype.NodeTreePayload { return q.v(1, 3+n) }

// paramOID is the explicit int8 to oid cast of a progress parameter.
func (q *rewriteQuery) paramOID(n int) *sqltype.NodeTreePayload {
	return q.Function(1287, 26, 0, 0, 1, false, q.param(n))
}

func progressCopyQuery(a *rewriteAnalysis) *sqltype.NodeTreePayload {
	q := a.progressQuery("COPY")
	q.target("command", a.int8Case(q.param(5), 1, "COPY FROM", "COPY TO"))
	q.target("type", a.int8Case(q.param(6), 1, "FILE", "PROGRAM", "PIPE", "CALLBACK"))
	q.progressColumns(1, "bytes_processed", "bytes_total", "tuples_processed", "tuples_excluded")
	q.progressColumns(7, "tuples_skipped")
	return q.finish(nil)
}

func progressAnalyzeQuery(a *rewriteAnalysis) *sqltype.NodeTreePayload {
	q := a.progressQuery("ANALYZE")
	q.target("phase", a.int8Case(q.param(1), 0, "initializing", "acquiring sample rows", "acquiring inherited sample rows",
		"computing statistics", "computing extended statistics", "finalizing analyze"))
	q.progressColumns(2, "sample_blks_total", "sample_blks_scanned", "ext_stats_total", "ext_stats_computed", "child_tables_total", "child_tables_done")
	q.target("current_child_table_relid", q.paramOID(8))
	q.target("delay_time", a.Operator(593, 217, 701, 0, 0,
		a.Function(482, 701, 0, 0, 2, false, q.param(9)), a.Function(316, 701, 0, 0, 1, false, a.integer(1000000))))
	return q.finish(nil)
}

func progressClusterQuery(a *rewriteAnalysis) *sqltype.NodeTreePayload {
	q := a.progressQuery("CLUSTER")
	q.target("command", a.int8Case(q.param(1), 1, "CLUSTER", "VACUUM FULL"))
	q.target("phase", a.int8Case(q.param(2), 0, "initializing", "seq scanning heap", "index scanning heap", "sorting tuples",
		"writing new heap", "swapping relation files", "rebuilding index", "performing final cleanup"))
	q.target("cluster_index_relid", q.paramOID(3))
	q.progressColumns(4, "heap_tuples_scanned", "heap_tuples_written", "heap_blks_total", "heap_blks_scanned", "index_rebuild_count")
	return q.finish(nil)
}

func progressCreateIndexQuery(a *rewriteAnalysis) *sqltype.NodeTreePayload {
	q := a.progressQuery("CREATE INDEX")
	q.target("index_relid", q.paramOID(7))
	q.target("command", a.int8Case(q.param(1), 1, "CREATE INDEX", "CREATE INDEX CONCURRENTLY", "REINDEX", "REINDEX CONCURRENTLY"))
	phaseName := a.Function(676, 25, 100, 0, 0, false, q.paramOID(9), q.param(11))
	detail := a.Node(sqltype.NodeTreeCoalesceExpr, a.TypeField(25), sqltype.NodeTreeUint(100),
		sqltype.NodeTreeChild(a.List(a.Operator(654, 1258, 25, 100, 100, a.text(": "), phaseName), a.text(""))), sqltype.NodeTreeLocation())
	arms := make([]*sqltype.NodeTreePayload, 0, 10)
	for i, label := range []string{
		"initializing", "waiting for writers before build", "building index", "waiting for writers before validation",
		"index validation: scanning index", "index validation: sorting tuples", "index validation: scanning table",
		"waiting for old snapshots", "waiting for readers before marking dead", "waiting for readers before dropping",
	} {
		value := a.text(label)
		if label == "building index" {
			value = a.Operator(654, 1258, 25, 100, 100, value, detail)
		}
		arms = append(arms, a.int8Arm(i, value))
	}
	q.target("phase", a.nullCase(q.param(10), arms...))
	q.progressColumns(4, "lockers_total", "lockers_done", "current_locker_pid")
	q.progressColumns(16, "blocks_total", "blocks_done")
	q.progressColumns(12, "tuples_total", "tuples_done", "partitions_total", "partitions_done")
	return q.finish(nil)
}

func statWALQuery(a *rewriteAnalysis) *sqltype.NodeTreePayload {
	q := a.query()
	columns := append(rewriteColumns(20, "wal_records", "wal_fpi"), rewriteColumns(1700, "wal_bytes")...)
	columns = append(columns, rewriteColumns(20, "wal_buffers_full")...)
	columns = append(columns, rewriteColumns(1184, "stats_reset")...)
	w := q.function("w", columns, false, a.call(1136, 2249))
	q.from = []*sqltype.NodeTreePayload{q.Reference(w)}
	for i, c := range columns {
		q.column(c.name, w, i+1)
	}
	return q.finish(nil)
}

func statSubscriptionQuery(a *rewriteAnalysis) *sqltype.NodeTreePayload {
	q := a.query()
	su := q.table(6100, "su")
	columns := append(rewriteColumns(26, "subid", "relid"), rewriteColumns(23, "pid", "leader_pid")...)
	columns = append(columns, rewriteColumns(3220, "received_lsn")...)
	columns = append(columns, rewriteColumns(1184, "last_msg_send_time", "last_msg_receipt_time")...)
	columns = append(columns, rewriteColumns(3220, "latest_end_lsn")...)
	columns = append(columns, rewriteColumns(1184, "latest_end_time")...)
	columns = append(columns, rewriteColumn{"worker_type", 25, 100})
	st := q.function("st", columns, false, a.Function(6118, 2249, 0, 0, 0, true, a.constant(sqltype.Oid, "", true)))
	q.from = []*sqltype.NodeTreePayload{q.join(q.item(su), st, true, a.oidEqual(q.v(st, 1), q.v(su, 1))).node}
	q.column("subid", su, 1)
	q.column("subname", su, 4)
	for _, attribute := range []int{10, 3, 4, 2, 5, 6, 7, 8, 9} {
		q.column(columns[attribute-1].name, st, attribute)
	}
	return q.finish(nil)
}

func statSubscriptionStatsQuery(a *rewriteAnalysis) *sqltype.NodeTreePayload {
	q := a.query()
	s := q.table(6100, "s")
	columns := append(rewriteColumns(26, "subid"), rewriteColumns(20, "apply_error_count", "sync_error_count", "confl_insert_exists",
		"confl_update_origin_differs", "confl_update_exists", "confl_update_missing", "confl_delete_origin_differs", "confl_delete_missing",
		"confl_multiple_unique_conflicts")...)
	columns = append(columns, rewriteColumns(1184, "stats_reset")...)
	ss := q.function("ss", columns, true, a.call(6231, 2249, q.v(s, 1)))
	q.from = []*sqltype.NodeTreePayload{q.Reference(s), q.Reference(ss)}
	q.column("subid", ss, 1)
	q.column("subname", s, 4)
	for i, c := range columns[1:] {
		q.column(c.name, ss, i+2)
	}
	return q.finish(nil)
}

func statDatabaseQuery(a *rewriteAnalysis) *sqltype.NodeTreePayload {
	columns := []rewriteColumn{{"oid", 26, 0}, {"datname", 19, 950}}
	shared := a.query()
	shared.target("oid", a.integer(0))
	shared.target("datname", a.constant(sqltype.Name, "", true))
	databases := a.query()
	table := databases.table(1262, "")
	databases.from = []*sqltype.NodeTreePayload{databases.Reference(table)}
	databases.column("oid", table, 1)
	databases.column("datname", table, 2)
	q := a.query()
	d := q.subquery("d", columns, true, a.unionAll(columns, shared.finish(nil), databases.finish(nil)))
	q.from = []*sqltype.NodeTreePayload{q.Reference(d)}
	oid := func() *sqltype.NodeTreePayload { return q.v(d, 1) }
	q.column("datid", d, 1)
	q.column("datname", d, 2)
	zero := a.oidEqual(oid(), a.Relabel(a.integer(0), 26, 0, 1))
	q.target("numbackends", a.Case(23, 0, nil, a.call(1941, 23, oid()), a.When(zero, a.integer(0))))
	for _, c := range []struct {
		name       string
		id, result uint32
	}{
		{"xact_commit", 1942, 20},
		{"xact_rollback", 1943, 20},
		{"blks_read", 0, 20},
		{"blks_hit", 1945, 20},
		{"tup_returned", 2758, 20},
		{"tup_fetched", 2759, 20},
		{"tup_inserted", 2760, 20},
		{"tup_updated", 2761, 20},
		{"tup_deleted", 2762, 20},
		{"conflicts", 3070, 20},
		{"temp_files", 3150, 20},
		{"temp_bytes", 3151, 20},
		{"deadlocks", 3152, 20},
		{"checksum_failures", 3426, 20},
		{"checksum_last_failure", 3428, 1184},
		{"blk_read_time", 2844, 701},
		{"blk_write_time", 2845, 701},
		{"session_time", 6185, 701},
		{"active_time", 6186, 701},
		{"idle_in_transaction_time", 6187, 701},
		{"sessions", 6188, 20},
		{"sessions_abandoned", 6189, 20},
		{"sessions_fatal", 6190, 20},
		{"sessions_killed", 6191, 20},
		{"parallel_workers_to_launch", 6355, 20},
		{"parallel_workers_launched", 6356, 20},
		{"stats_reset", 3074, 1184},
	} {
		if c.id == 0 {
			q.target(c.name, a.Operator(685, 464, 20, 0, 0, a.call(1944, 20, oid()), a.call(1945, 20, oid())))
			continue
		}
		q.target(c.name, a.call(c.id, c.result, oid()))
	}
	return q.finish(nil)
}
