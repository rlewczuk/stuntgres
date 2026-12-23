package core_test

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"stuntgres/internal/engine"
	"stuntgres/internal/engine/core"
	"stuntgres/internal/engine/enginetest"
	"stuntgres/internal/engine/exec"
	"stuntgres/internal/engine/functions"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/pgcatalog"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/engine/statistics"
	"stuntgres/internal/sqltype"
)

func TestPGStatioSysIndexesSourceSelection(t *testing.T) {
	for _, mode := range []string{"none", "cache", "snapshot"} {
		for _, column := range []int{-1, 0, 1, 3, 4} {
			t.Run(fmt.Sprintf("%s/reject_%d", mode, column), func(t *testing.T) {
				userOnly := column == -1
				e, r, in, stamp := statioUserReader(t, mode, !userOnly)
				prefix := "information_schema."
				if userOnly {
					prefix = ""
				}
				x := statioKey(t, e, prefix+"user_reader_x_i")
				y := statioKey(t, e, prefix+"user_reader_y_i")
				if userOnly {
					// Keep only the user index: schema filter rejects user rows and Keep rejects bootstrap pg_catalog rows.
					in.Keep = pgcatalog.Keep{Column: 4, Test: func(v sqltype.Value) bool {
						n, err := v.Text()
						return err == nil && n == "user_reader_x_i"
					}}
				} else {
					in.Keep = pgcatalog.Keep{Column: column, Test: func(sqltype.Value) bool { return false }}
				}
				if got := statioUserProduce(t, in, pgcatalog.StatioSysIndexesOID); len(got) != 0 {
					t.Fatal("excluded row returned", got)
				}
				if len(r.fetched) != 0 || !stamp(false).IsNull() {
					t.Fatal("excluded row demanded Reader", r.fetched)
				}
				var writer statistics.Writer
				writer.IndexBlocks(&e.Statistics, x, statistics.Policy{Counts: true}, 0, 1)
				writer.Flush(&e.Statistics, time.Now(), true)
				in.Keep = pgcatalog.Keep{}
				rows := statioUserProduce(t, in, pgcatalog.StatioSysIndexesOID)
				if userOnly {
					wantFetches := pgcatalog.CatalogIndexCount()
					if len(rows) != wantFetches || len(r.fetched) != wantFetches {
						t.Fatal("user rows entered SYS", len(rows), len(r.fetched), wantFetches)
					}
					if r.fetched[x.Object.Address] != 0 || r.fetched[y.Object.Address] != 0 {
						t.Fatal("user index demanded Reader in SYS", r.fetched[x.Object.Address], r.fetched[y.Object.Address])
					}
				} else {
					wantFetches := pgcatalog.CatalogIndexCount() + 2
					statioUserWantPair(t, rows, "user_reader_x_i", 1, 0)
					statioUserWantPair(t, rows, "user_reader_y_i", 0, 0)
					if len(r.fetched) != wantFetches {
						t.Fatal("accepted SYS demand", len(r.fetched), wantFetches)
					}
				}
				if stamp(false).IsNull() != (mode != "snapshot") {
					t.Fatal("lazy snapshot timestamp")
				}
				ctx, cancel := context.WithCancel(t.Context())
				cancel()
				in.Context = ctx
				address := ids.ObjectAddress{ClassID: ids.RelationClassID, ObjectID: pgcatalog.StatioSysIndexesOID}
				in.Source = in.Catalog.MustRelation(address)
				in.Ref = in.CatalogOwner.Domain.Ref(in.Catalog.Epoch(), address)
				before := r.fetched[x.Object.Address]
				produce, _ := pgcatalog.ProducerFor(pgcatalog.StatioSysIndexesOID)
				if _, err := produce(in); !errors.Is(err, context.Canceled) {
					t.Fatal("source cancellation", err)
				}
				if r.fetched[x.Object.Address] != before {
					t.Fatal("precanceled provider demand")
				}
			})
		}
	}
}

func TestPGStatioSysIndexesReaderConsistency(t *testing.T) {
	for _, mode := range []string{"none", "cache", "snapshot"} {
		for _, first := range []ids.OID{pgcatalog.StatioAllIndexesOID, pgcatalog.StatioSysIndexesOID} {
			for _, column := range []int{0, 1, 3, 4} {
				t.Run(fmt.Sprintf("%s/%d/%d", mode, first, column), func(t *testing.T) {
					e, r, in, stamp := statioUserReader(t, mode, true)
					x := statioKey(t, e, "information_schema.user_reader_x_i")
					y := statioKey(t, e, "information_schema.user_reader_y_i")
					parent := enginetest.RoleTableRef(t, e, "information_schema.user_reader_x")
					var writer statistics.Writer
					writer.IndexBlocks(&e.Statistics, x, statistics.Policy{Counts: true}, 0, 1)
					writer.Flush(&e.Statistics, time.Now(), true)
					in.Keep = pgcatalog.Keep{Column: column, Test: func(v sqltype.Value) bool {
						if column == 0 || column == 1 {
							n, err := v.OID()
							want := uint32(x.Object.Address.ObjectID)
							if column == 0 {
								want = uint32(parent.Address.ObjectID)
							}
							return err == nil && n == want
						}
						n, err := v.Text()
						want := "user_reader_x_i"
						if column == 3 {
							want = "user_reader_x"
						}
						return err == nil && n == want
					}}
					if !stamp(false).IsNull() {
						t.Fatal("eager timestamp")
					}
					old := statioUserProduce(t, in, first)
					statioUserWantPair(t, old, "user_reader_x_i", 1, 0)
					if len(old) != 1 || len(r.fetched) != 1 || r.fetched[x.Object.Address] != 1 {
						t.Fatal("Keep read rejected Y", r.fetched, old)
					}
					for range 2 {
						writer.IndexBlocks(&e.Statistics, x, statistics.Policy{Counts: true}, 1, 0)
					}
					writer.IndexBlocks(&e.Statistics, y, statistics.Policy{Counts: true}, 0, 1)
					writer.Add(&e.Statistics, statistics.Key{Object: parent}, statistics.Fact{Inserts: 7})
					writer.Flush(&e.Statistics, time.Now(), true)
					second := pgcatalog.StatioSysIndexesOID
					if first == second {
						second = pgcatalog.StatioAllIndexesOID
					}
					in.Keep = pgcatalog.Keep{}
					next := statioUserProduce(t, in, second)
					hit := int64(0)
					readY := int64(1)
					if mode == "none" {
						hit = 2
					}
					if mode == "snapshot" {
						readY = 0
					}
					statioUserWantPair(t, next, "user_reader_x_i", 1, hit)
					statioUserWantPair(t, next, "user_reader_y_i", readY, 0)
					wantInserts := int64(7)
					if mode == "snapshot" {
						wantInserts = 0
					}
					if got := r.TableStatistics(parent.Address).Inserts; got != wantInserts {
						t.Fatal("shared table/index cut", got, wantInserts)
					}
					stamp(true)
					if !stamp(false).IsNull() {
						t.Fatal("clear kept timestamp")
					}
					fresh := statioUserProduce(t, in, first)
					statioUserWantPair(t, fresh, "user_reader_x_i", 1, 2)
					statioUserWantPair(t, fresh, "user_reader_y_i", 1, 0)
					statioUserWantPair(t, old, "user_reader_x_i", 1, 0)
					if stamp(false).IsNull() != (mode != "snapshot") {
						t.Fatal("clear did not reset lazy policy")
					}
				})
			}
		}
	}
	t.Run("authenticated_capture_generation_terminal_peer", func(t *testing.T) {
		e := engine.New()
		enginetest.Run(t, e, "CREATE TABLE information_schema.sys_capture(k integer)")
		enginetest.Run(t, e, "CREATE INDEX sys_capture_i ON information_schema.sys_capture(k)")
		key := statioKey(t, e, "information_schema.sys_capture_i")
		var writer statistics.Writer
		writer.IndexBlocks(&e.Statistics, key, statistics.Policy{Counts: true}, 0, 1)
		writer.Flush(&e.Statistics, time.Now(), true)
		s, peer := enginetest.StartSession(t, e, nil), enginetest.StartSession(t, e, nil)
		configureStats(s, "snapshot")
		tx := enginetest.TransactionBegin(t, s)
		op := enginetest.TransactionOperation(t, s)
		scope, err := e.StartStatement(op)
		if err != nil {
			t.Fatal(err)
		}
		stampType := enginetest.Usage(e, sqltype.Timestamptz).Type
		ctx := &exec.Context{EvalStatement: exec.EvalStatement{Context: t.Context(), Host: core.HostOf(scope)}}
		stamp := func() sqltype.Value {
			v, err := ctx.FunctionHost().(functions.StatisticsRuntime).StatsSnapshotValue(false, stampType)
			if err != nil {
				t.Fatal(err)
			}
			return v
		}
		capture := func(scope *core.StatementScope) [][]sqltype.Value {
			e.Mu.Lock()
			auth, err := e.AuthorizationLocked(scope.Op)
			if err != nil {
				e.Mu.Unlock()
				t.Fatal(err)
			}
			address := ids.ObjectAddress{ClassID: ids.RelationClassID, ObjectID: pgcatalog.StatioSysIndexesOID}
			source := auth.Catalog.MustRelation(address)
			captured, err := core.EngineOpenCatalogSourceAndUnlock(e, scope, auth.Ref(address), source, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer captured.Close()
			return captured.Anonymous
		}
		if !stamp().IsNull() {
			t.Fatal("eager admitted source timestamp")
		}
		old := capture(scope)
		statioUserWantPair(t, old, "sys_capture_i", 1, 0)
		for range 2 {
			writer.IndexBlocks(&e.Statistics, key, statistics.Policy{Counts: true}, 1, 0)
		}
		writer.Flush(&e.Statistics, time.Now(), true)
		statioUserWantPair(t, capture(scope), "sys_capture_i", 1, 0)
		configureStats(s, "none")
		configureStats(s, "snapshot")
		if !stamp().IsNull() {
			t.Fatal("settings generation retained SYS cut")
		}
		statioUserWantPair(t, capture(scope), "sys_capture_i", 1, 2)
		statioUserWantPair(t, old, "sys_capture_i", 1, 0)
		if err := scope.Finish(nil); err != nil {
			t.Fatal(err)
		}
		op.Done()
		terminal := enginetest.TransactionOperation(t, s)
		if _, err := e.Rollback(terminal, tx); err != nil {
			t.Fatal(err)
		}
		terminal.Done()
		writer.IndexBlocks(&e.Statistics, key, statistics.Policy{Counts: true}, 1, 0)
		writer.Flush(&e.Statistics, time.Now(), true)
		for _, actor := range []*session.Session{s, peer} {
			op := enginetest.TransactionOperation(t, actor)
			scope, err := e.StartStatement(op)
			if err != nil {
				t.Fatal(err)
			}
			ctx := &exec.Context{EvalStatement: exec.EvalStatement{Context: t.Context(), Host: core.HostOf(scope)}}
			if v, err := ctx.FunctionHost().(functions.StatisticsRuntime).StatsSnapshotValue(false, stampType); err != nil || !v.IsNull() {
				t.Fatal("terminal/peer inherited SYS Reader", v, err)
			}
			statioUserWantPair(t, capture(scope), "sys_capture_i", 1, 3)
			if err := scope.Finish(nil); err != nil {
				t.Fatal(err)
			}
			op.Done()
		}
	})
}
