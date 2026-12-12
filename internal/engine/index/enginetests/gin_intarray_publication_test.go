package enginetests_test

import (
	"context"
	"errors"
	"slices"
	"testing"

	"stuntgres/internal/engine"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/enginetest"
	"stuntgres/internal/engine/index"
	"stuntgres/internal/engine/storage"
	"stuntgres/internal/sqltype"
)

func TestIntarrayGINPublication(t *testing.T) {
	ctx := context.Background()
	e := engine.New()
	for _, stmt := range []string{
		"CREATE EXTENSION intarray",
		"CREATE EXTENSION amcheck",
		"CREATE TABLE ia_pub(id integer CHECK (id>0), a integer[], b integer[])",
		"INSERT INTO ia_pub VALUES (1,'{1,2,2}','{10}'),(2,'{NULL}','{20}'),(3,NULL,'{30}'),(4,'{}','{40}')",
		"CREATE INDEX ia_pub_i ON ia_pub USING gin((coalesce(a,a)) gin__int_ops,b) WHERE id<90",
	} {
		enginetest.Run(t, e, stmt)
	}
	idx, old := ginInstalledRoot(t, e, "ia_pub_i")
	if len(old.Gin.Pending) != 0 || len(old.Gin.Columns) != 2 || idx.SQLIndex.Keys[0].Derived == nil || !old.Gin.Columns[0].Binding.IsIntarray() || old.Gin.Columns[1].Binding.IsIntarray() {
		t.Fatal("populated partial expression build did not use expected typed classes and placements")
	}
	initial := ginCopyPayload(old.Gin)
	initialEntries := gistCopyEntries(old)
	initialRows := slices.Clone(e.Storage.Relations[idx.SQLIndex.Parent].Versions)
	s := enginetest.StartSession(t, e, nil)
	query := intarrayGINPrepared(t, e, s, "'2'::query_int")
	negated := intarrayGINPrepared(t, e, s, "'!2'::query_int")
	array := intarrayGINPrepared(t, e, s, "'{2}'::integer[]")
	assertProbe := func(root *storage.IndexRoot, versions []storage.RowVersion, strategy int, q sqltype.Value, want ...int64) []storage.GinPosting {
		t.Helper()
		boundary, input := intarrayGINInput(e.CatalogRead(), root.Gin.Columns[0].Binding)
		p, recheck, err := index.GinIntarrayCandidates(ctx, root.Gin, 0, strategy, q, input)
		if err != nil || recheck || !slices.Equal(intarrayGINRows(t, versions, p), want) || boundary.calls[3] != 1 || boundary.calls[4] != 1 || boundary.open != 0 {
			t.Fatal("physical publication probe", strategy, p, want, boundary.calls, recheck, err)
		}
		return p
	}
	assertCurrent := func(root *storage.IndexRoot, want ...int64) []storage.GinPosting {
		t.Helper()
		return assertProbe(root, e.Storage.Relations[idx.SQLIndex.Parent].Versions, 20, query, want...)
	}
	first := assertCurrent(old, 1)
	initialNegated := assertProbe(old, initialRows, 20, negated, 2, 4)
	enginetest.Run(t, e, "SELECT gin_index_check('ia_pub_i')")

	tx := enginetest.TransactionBegin(t, s)
	enginetest.SessionSQL(t, s, "INSERT INTO ia_pub VALUES (5,'{2,NULL}','{50}'),(6,'{9,2}','{60}'),(100,'{2}','{100}')")
	// DML outputs belong to the private writes. Commit transfers their keys to
	// the index root and clears the outputs on the published heap versions.
	writes := slices.Clone(s.Transactions.Writes[idx.SQLIndex.Parent])
	if len(writes) != 3 || e.Storage.IndexRoots[idx.Address()] != old {
		t.Fatal("missing private writes or pending root escaped before commit")
	}
	enginetest.TransactionEnd(t, s, tx, true)
	_, mixed := ginInstalledRoot(t, e, "ia_pub_i")
	if len(mixed.Gin.Pending) != 2 || storage.GinPendingIncidences(mixed.Gin) == 0 || mixed == old {
		t.Fatal("fastupdate did not publish real pending postings alongside the bulk build")
	}
	rows := e.Storage.Relations[idx.SQLIndex.Parent].Versions
	got := assertCurrent(mixed, 1, 5, 6)
	if got[0] != first[0] || !slices.Equal(got, assertProbe(mixed, rows, 3, array, 1, 5, 6)) {
		t.Fatal("probes lost the combined exact identity or the immutable main posting")
	}
	binding := mixed.Gin.Columns[0].Binding
	comparison, lookupInput := intarrayGINInput(e.CatalogRead(), binding)
	token := sqltype.GinToken{Kind: sqltype.GinOrdinary, Element: array.ArrayElement(0)}
	main, err := mixed.Gin.Columns[0].Lookup(ctx, token, lookupInput)
	if err != nil || !slices.Equal(main, got[:1]) {
		t.Fatal("bulk-build posting not owned by main", main, err)
	}
	pending, err := mixed.Gin.Pending[0].Lookup(ctx, token, lookupInput)
	if err != nil || !slices.Equal(pending, got[1:]) || comparison.calls[1] == 0 || comparison.open != 0 {
		t.Fatal("DML postings not owned by pending or comparator scope missing", pending, comparison.calls, err)
	}
	assertPublishedKeys := func(root *storage.IndexRoot, versions []storage.RowVersion, p storage.GinPosting) []sqltype.Value {
		t.Helper()
		j := slices.IndexFunc(root.Entries, func(entry storage.IndexEntry) bool {
			return entry.Row == p.Row && entry.Version == p.Version && entry.Position == p.Position
		})
		row := versions[p.Position]
		if j < 0 || row.Born == 0 || len(row.IndexOutputs) != 0 {
			t.Fatal("posting lacks a matching published entry and heap version", p, row.Born)
		}
		keys := root.Entries[j].Keys
		if !slices.EqualFunc(keys, row.Values[1:], sqltype.SameDatum) {
			t.Fatal("published entry lost the exact heap keys", p, keys)
		}
		return keys
	}
	assertProducedKeys := func(row storage.RowVersion, p storage.GinPosting, keys []sqltype.Value) {
		t.Helper()
		output := row.IndexOutputs[idx.Address()]
		if !index.OutputMatches(output, idx) || !output.Member || !output.GinPending || len(output.Keys) != 2 || &output.Keys[0] != &keys[0] {
			t.Fatal("pending publication did not retain the produced keys", p, output)
		}
	}
	var key sqltype.Value
	for i, p := range got {
		keys := assertPublishedKeys(mixed, rows, p)
		if i == 0 {
			continue // The bulk-built row never had this index's DML output.
		}
		j := slices.IndexFunc(writes, func(row storage.RowVersion) bool {
			return row.Row == p.Row && row.Version == p.Version
		})
		if j < 0 {
			t.Fatal("pending posting not produced by its exact private version", p)
		}
		assertProducedKeys(writes[j], p, keys)
		if i == 1 {
			key = keys[0]
		}
	}
	access, input := intarrayGINInput(e.CatalogRead(), binding)
	var kinds []sqltype.GinTokenKind
	if err := binding.ExtractWithEnvironment(ctx, key, func(token sqltype.GinToken) error {
		if access.open != 0 {
			t.Fatal("token consumption nested in slot-2 scope")
		}
		kinds = append(kinds, token.Kind)
		return nil
	}, input); err != nil || !slices.Equal(kinds, []sqltype.GinTokenKind{sqltype.GinOrdinary, sqltype.GinNullElement}) || !slices.Equal(access.steps, []uint16{2}) {
		t.Fatal("storage NULL-element extraction did not enter only slot 2", kinds, access.steps, err)
	}
	access.steps, kinds = nil, nil
	if err := binding.ExtractWithEnvironment(ctx, sqltype.Null(binding.Usage.Type), func(token sqltype.GinToken) error {
		kinds = append(kinds, token.Kind)
		return nil
	}, input); err != nil || !slices.Equal(kinds, []sqltype.GinTokenKind{sqltype.GinNullItem}) || len(access.steps) != 0 {
		t.Fatal("strict NULL storage entered support body", kinds, access.steps, err)
	}
	for slot := 1; slot <= 4; slot++ {
		selected := binding.Class.Support(slot)
		selected.Authority = &sqltype.IndexAuthority{}
		if _, err := catalog.CaptureIndexRoutineCallback(e.CatalogRead(), selected, uint16(slot)); err == nil {
			t.Fatal("foreign support authority accepted", slot)
		}
		selected = binding.Class.Support(slot)
		if _, err := catalog.CaptureIndexRoutineCallback(e.CatalogRead(), selected, uint16(slot%4+1)); err == nil {
			t.Fatal("support authorized a different role", slot)
		}
	}
	malformed := *mixed.Gin
	malformed.Pending = mixed.Gin.Pending[:1]
	for i := range 2 {
		if p, check, err := index.GinIntarrayCandidates(ctx, &malformed, 0, 20, query, input); err == nil || p != nil || check || len(access.steps) != 0 {
			t.Fatal("malformed pending authority performed a query callback", p, check, err, access.steps)
		}
		if i == 0 {
			malformed.Pending = slices.Clone(mixed.Gin.Pending)
			malformed.Pending[0].Binding = mixed.Gin.Pending[1].Binding
		}
	}
	enginetest.Run(t, e, "SELECT gin_index_check('ia_pub_i')")
	if e.Storage.IndexRoots[idx.Address()] != mixed {
		t.Fatal("amcheck changed or drained pending payload")
	}
	mixedBefore := ginCopyPayload(mixed.Gin)
	mixedRows := slices.Clone(rows)

	tx = enginetest.TransactionBegin(t, s)
	enginetest.SessionSQL(t, s, "UPDATE ia_pub SET a='{NULL}' WHERE id=1")
	updateWrites := s.Transactions.Writes[idx.SQLIndex.Parent]
	if len(updateWrites) != 1 || e.Storage.IndexRoots[idx.Address()] != mixed {
		t.Fatal("missing private replacement or update escaped before commit")
	}
	update := updateWrites[0]
	if update.Row != first[0].Row || update.Base != first[0].Version || update.Version <= update.Base {
		t.Fatal("private update did not replace the exact predecessor", first[0], update.Row, update.Base, update.Version)
	}
	enginetest.TransactionEnd(t, s, tx, true)
	_, updated := ginInstalledRoot(t, e, "ia_pub_i")
	if positive := assertCurrent(updated, 5, 6); !slices.Equal(positive, got[1:]) {
		t.Fatal("update changed unrelated positive postings", positive, got[1:])
	}
	currentRows := e.Storage.Relations[idx.SQLIndex.Parent].Versions
	nullPostings := assertProbe(updated, currentRows, 20, negated, 1, 2, 4)
	// An ordinary UPDATE replaces the physical head in the predecessor's heap
	// slot. Match the exact private successor, not just any newer version of id=1.
	want := storage.GinPosting{Row: update.Row, Version: update.Version, Position: first[0].Position}
	if len(currentRows) != len(mixedRows) || nullPostings[0] != want || !slices.Equal(nullPostings[1:], initialNegated) {
		t.Fatal("update failed to replace the exact version in its heap slot", want, nullPostings)
	}
	assertProducedKeys(update, want, assertPublishedKeys(updated, currentRows, want))
	enginetest.Run(t, e, "DELETE FROM ia_pub WHERE id=5")
	_, deleted := ginInstalledRoot(t, e, "ia_pub_i")
	assertCurrent(deleted, 6)
	tx = enginetest.TransactionBegin(t, s)
	enginetest.SessionSQL(t, s, "INSERT INTO ia_pub VALUES(7,'{2,NULL}','{70}')")
	if e.Storage.IndexRoots[idx.Address()] != deleted {
		t.Fatal("private transaction escaped into the published GIN root")
	}
	enginetest.TransactionEnd(t, s, tx, false)
	if e.Storage.IndexRoots[idx.Address()] != deleted {
		t.Fatal("rollback changed published GIN root")
	}
	ast, plan := enginetest.PreparedDescription(t, e, s, "INSERT INTO ia_pub VALUES(7,'{2,NULL}','{70}')")
	if e.Storage.IndexRoots[idx.Address()] != deleted {
		t.Fatal("prepared admission published a GIN change")
	}
	if _, err := enginetest.PreparedExecute(e, s, ast, &plan); err != nil {
		t.Fatal(err)
	}
	_, committed := ginInstalledRoot(t, e, "ia_pub_i")
	assertCurrent(committed, 6, 7)
	beforeFailure := ginCopyPayload(committed.Gin)
	relation := e.Storage.Relations[idx.SQLIndex.Parent]
	beforeRows := slices.Clone(relation.Versions)
	fail := enginetest.Statement(t, "INSERT INTO ia_pub VALUES(80,'{2}','{80}'),(-1,'{2,NULL}','{81}')")
	_, err = enginetest.Execute(e, ctx, fail, nil)
	intarrayGINState(t, err, "23514")
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	_, err = enginetest.Execute(e, canceled, enginetest.Statement(t, "INSERT INTO ia_pub VALUES(80,'{2}','{80}')"), nil)
	if !errors.Is(err, context.Canceled) {
		t.Fatal("canceled statement unexpectedly completed", err)
	}
	if e.Storage.IndexRoots[idx.Address()] != committed || !scalarSameGin(committed.Gin, beforeFailure) || !slices.EqualFunc(e.Storage.Relations[idx.SQLIndex.Parent].Versions, beforeRows, func(a, b storage.RowVersion) bool {
		return a.Row == b.Row && a.Version == b.Version && slices.EqualFunc(a.Values, b.Values, sqltype.SameDatum)
	}) {
		t.Fatal("failed/canceled statement escaped atomic row and posting publication")
	}

	enginetest.Run(t, e, "SELECT gin_clean_pending_list('ia_pub_i')")
	_, clean := ginInstalledRoot(t, e, "ia_pub_i")
	if len(clean.Gin.Pending) != 0 || clean == committed {
		t.Fatal("cleanup did not drain pending storage")
	}
	assertCurrent(clean, 6, 7)
	enginetest.Run(t, e, "INSERT INTO ia_pub VALUES(8,'{2}','{80}')")
	enginetest.Run(t, e, "DELETE FROM ia_pub WHERE id=3")
	_, beforeVacuum := ginInstalledRoot(t, e, "ia_pub_i")
	if len(beforeVacuum.Gin.Pending) != 2 {
		t.Fatal("no pending postings for vacuum to maintain")
	}
	beforeVacuumPayload := ginCopyPayload(beforeVacuum.Gin)
	beforeVacuumRows := len(e.Storage.Relations[idx.SQLIndex.Parent].Versions)
	pendingIncidences := storage.GinPendingIncidences(beforeVacuum.Gin)
	enginetest.Run(t, e, "VACUUM ia_pub")
	_, vacuumed := ginInstalledRoot(t, e, "ia_pub_i")
	store := e.Storage.Relations[idx.SQLIndex.Parent]
	if vacuumed == beforeVacuum || len(store.Versions) >= beforeVacuumRows ||
		pendingIncidences == 0 || storage.GinPendingIncidences(vacuumed.Gin) != pendingIncidences ||
		!scalarSameGin(beforeVacuum.Gin, beforeVacuumPayload) {
		t.Fatal("VACUUM did not compact row versions while preserving deferred postings and predecessor")
	}
	ginAssertOwners(t, vacuumed, store)
	assertCurrent(vacuumed, 6, 7, 8)
	enginetest.Run(t, e, "REINDEX INDEX ia_pub_i")
	_, rebuilt := ginInstalledRoot(t, e, "ia_pub_i")
	if rebuilt == vacuumed || rebuilt.Construction == vacuumed.Construction || len(rebuilt.Gin.Pending) != 0 {
		t.Fatal("REINDEX did not rebuild typed main storage")
	}
	assertCurrent(rebuilt, 6, 7, 8)
	enginetest.Run(t, e, "SELECT gin_index_check('ia_pub_i')")
	assertProbe(old, initialRows, 20, query, 1)
	assertProbe(mixed, mixedRows, 20, query, 1, 5, 6)
	if !scalarSameGin(old.Gin, initial) || !scalarSameEntries(old.Entries, initialEntries) || !scalarSameGin(mixed.Gin, mixedBefore) {
		t.Fatal("publication or maintenance mutated a predecessor")
	}
}
