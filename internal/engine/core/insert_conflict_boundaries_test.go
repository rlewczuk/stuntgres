package core_test

import (
	"context"
	"errors"
	"reflect"
	"testing"

	"stuntgres/internal/engine/analyze"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/core"
	"stuntgres/internal/engine/dml"
	"stuntgres/internal/engine/exec"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/index"
	"stuntgres/internal/engine/lock"
	"stuntgres/internal/engine/partition"
	"stuntgres/internal/engine/storage"
	"stuntgres/internal/engine/stored"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqltype"
)

type insertConflictInputCursor struct {
	schema                      []catalog.Column
	rows                        [][]sqltype.Value
	position, nextCalls, closes int
	nextError, closeError       error
}

func (c *insertConflictInputCursor) Schema() []catalog.Column { return c.schema }
func (c *insertConflictInputCursor) Next(ctx context.Context, out []sqltype.Value) (bool, error) {
	c.nextCalls++
	if err := ctx.Err(); err != nil {
		return false, err
	}
	if c.nextError != nil && c.position == 1 {
		return false, c.nextError
	}
	if c.position == len(c.rows) {
		return false, nil
	}
	copy(out, c.rows[c.position])
	c.position++
	return true, nil
}
func (c *insertConflictInputCursor) Close() error { c.closes++; return c.closeError }
func TestInsertConflictProducerConsumedCountAndClose(t *testing.T) {
	for _, count := range []int{3, -1} {
		for _, failure := range []string{"none", "next", "close"} {
			f := insertConflictUniqueFixture(t)
			scope, ref := insertConflictUnitScope(t, f)
			b := dml.BindingForConflict(ref, f.parent, scope.InsertConflict)
			cursor := &insertConflictInputCursor{schema: f.parent.Columns, rows: [][]sqltype.Value{insertConflictUnitRow(t, f, 10), insertConflictUnitRow(t, f, 20), insertConflictUnitRow(t, f, 30)}}
			injected := errors.New("owned cursor failure")
			if failure == "next" {
				cursor.nextError = injected
			}
			if failure == "close" {
				cursor.closeError = injected
			}
			rows, err := dml.AssembleInsertRows(scope.Op.Context(), dml.AssembleInsertRowsInput{
				Binding:    b,
				Cursor:     cursor,
				Count:      count,
				Schema:     "public",
				Input:      scope.Input,
				Output:     scope.Output,
				Host:       scope.WriteHost(),
				Unique:     true,
				Parameters: nil,
				Query:      nil,
				Occurrence: exec.DefaultOccurrence{},
			})
			if failure == "none" {
				if err != nil || len(rows.Values) != 2 || cursor.position != 3 {
					t.Fatal("consumed vs admitted", count, len(rows.Values), cursor.position, err)
				}
			} else if !errors.Is(err, injected) || rows.Values != nil {
				t.Fatal("failure did not veto batch", rows, err)
			}
			if cursor.closes != 1 {
				t.Fatal("cursor close count", cursor.closes)
			}
			if len(scope.Stage.Rows) != 0 {
				t.Fatal("assembly published a partial batch")
			}
		}
	}
}
func TestInsertConflictOmissionPreservesNonKeyGrants(t *testing.T) {
	f := insertConflictUniqueFixture(t)
	scope, ref := insertConflictUnitScope(t, f)
	resource := lock.Resource{ObjectRef: ref, Row: 5}
	if err := f.e.Locks.Acquire(scope.Op.Context(), scope.LockTicket, resource, lock.ForUpdate); err != nil {
		t.Fatal(err)
	}
	// The mark is deliberately unique-only. Real row/relation/completion ownership
	// must survive even though a new unique-key reservation is discarded.
	admissionContext := scope.ActivateRuntime(scope.Op.Context())
	admitted, err := dml.AdmitInsertRow(admissionContext, scope.WriteHost(), ref, &index.WriteCandidate{Values: insertConflictUnitRow(t, f, 10)}, index.WriteBatch{}, nil)
	if err != nil || admitted {
		t.Fatal(admitted, err)
	}
	if len(f.e.Locks.CheckpointUnique(scope.LockTicket, nil)) != 0 {
		t.Fatal("skipped key retained")
	}
	if f.e.Locks.Checkpoint(scope.LockTicket)[resource].Mode&lock.ForUpdate == 0 {
		t.Fatal("row witness lock was lost")
	}
}

func TestInsertConflictStaleDoNothingBatchRevalidation(t *testing.T) {
	f := insertConflictUniqueFixture(t)
	scope, ref := insertConflictUnitScope(t, f)
	admissionContext := scope.ActivateRuntime(scope.Op.Context())
	candidate := index.WriteCandidate{Values: insertConflictUnitRow(t, f, 40)}
	admitted, err := dml.AdmitInsertRow(admissionContext, scope.WriteHost(), ref, &candidate, index.WriteBatch{}, nil)
	if err != nil || !admitted {
		t.Fatal(admitted, err)
	}
	// Publish a new catalog state with the same epoch between admission and the
	// stage window, as a concurrent DDL publication does.
	f.e.Mu.Lock()
	f.e.Catalog.PublishLocked(catalog.CloneState(f.e.Catalog.State))
	f.e.Mu.Unlock()
	batch := index.WriteBatch{}
	batch.Append(candidate)
	if err := dml.ApplyValidated(admissionContext, scope.WriteHost(), ref, batch); err != nil {
		t.Fatal(err)
	}
	if scope.InsertConflict.Catalog != f.e.Catalog.State {
		t.Fatal("stale DO NOTHING batch did not reselect arbiters against the published catalog")
	}
	rows := scope.Stage.Rows[ref.Address]
	if len(rows) != 1 || !reflect.DeepEqual(rows[0].Values, candidate.Values) {
		t.Fatal("revalidated row was not staged", rows)
	}
}

// staleConflictLeafKey publishes a unique btree index on leaf's id column
// (at physical slot) and installs its built root, like CREATE UNIQUE INDEX.
func staleConflictLeafKey(t *testing.T, e *core.Engine, leaf *catalog.Relation, oid ids.OID, slot int) *catalog.Relation {
	t.Helper()
	integer, _ := e.CatalogRead().LookupType(sqltype.Int4)
	class, _ := sqltype.DefaultIndexClass(integer)
	keyIndex := &catalog.Relation{
		ObjectAddress:   ids.ObjectAddress{ClassID: ids.RelationClassID, ObjectID: oid},
		ObjectNamespace: leaf.Namespace(),
		ObjectName:      leaf.Name() + "_key",
		ObjectRevision:  1,
		RelationKind:    catalog.IndexRelation,
		Columns:         []catalog.Column{leaf.Columns[slot]},
		Attributes:      []int32{1},
		ColumnMeta:      catalog.ColumnMetadata{HighWater: 1},
		Index:           map[string]int{"id": 0},
		SQLIndex: &catalog.IndexDefinition{
			Parent: leaf.Address(), Method: catalog.BtreeMethod, MethodOID: 403,
			Ready: true, Valid: true, Live: true, Unique: true,
			Keys: []catalog.IndexKey{{Attribute: leaf.Attributes[slot], Class: class}},
		},
	}
	e.Mu.Lock()
	next := catalog.CloneState(e.Catalog.State)
	next.SetDescriptor(leaf.Address(), leaf)
	next.SetDescriptor(keyIndex.Address(), keyIndex)
	next.BindName(catalog.DescriptorNameKey(keyIndex), keyIndex.Address())
	e.Catalog.PublishLocked(next)
	store := e.Storage.Relations[leaf.Address()]
	e.Mu.Unlock()
	indexRoot, err := index.BuildIndexRoot(
		&exec.Context{EvalStatement: exec.EvalStatement{Catalog: operatorFamilyTestRead(), Context: context.Background()}, EvalFrame: exec.EvalFrame{Scope: 1, Frame: 1}},
		leaf, keyIndex.SQLIndex, store, nil,
	)
	if err != nil {
		t.Fatal(err)
	}
	e.Mu.Lock()
	defer e.Mu.Unlock()
	if e.Storage.IndexRoots == nil {
		e.Storage.IndexRoots = make(map[ids.ObjectAddress]*storage.IndexRoot)
	}
	e.Storage.InstallIndexRootLocked(keyIndex.Address(), indexRoot)
	return keyIndex
}

// A catalog publication between DO NOTHING admission and stage revalidates
// every leaf group: the reordered low group drops its same-key row, and the
// count, transition rows, stored rows and unique claims of both groups follow
// the batches actually staged.
func TestInsertConflictStaleDoNothingPartitionBatchRevalidation(t *testing.T) {
	e, scope, _, model, function := triggerUnitFixture(t, "BEGIN RETURN NULL; END")
	root, low, high := triggerPartitionUnitTree(t, e, model)
	// Reorder the low leaf's physical columns so transition projection runs
	// through the routing layout for the accepted batch.
	reordered := *low
	reordered.Columns = []catalog.Column{low.Columns[1], low.Columns[0]}
	reordered.Attributes = []int32{2, 1}
	reordered.Index = map[string]int{"v": 0, "id": 1}
	triggerParts := triggerUnitDefinition(t, e.CatalogRead(), root, function, "root_new", stored.TriggerInsert).Parts()
	triggerParts.Timing, triggerParts.Level, triggerParts.NewTable = stored.TriggerAfter, stored.TriggerStatement, "new_rows"
	trigger, err := stored.NewTrigger(triggerParts)
	if err != nil {
		t.Fatal(err)
	}
	updatedRoot := *root
	updatedRoot.Triggers = stored.TriggersPayload([]stored.Trigger{trigger})
	e.Mu.Lock()
	next := catalog.CloneState(e.Catalog.State)
	next.SetDescriptor(updatedRoot.Address(), &updatedRoot)
	e.Catalog.PublishLocked(next)
	e.Mu.Unlock()
	staleConflictLeafKey(t, e, &reordered, 9500199, 1)
	staleConflictLeafKey(t, e, high, 9500198, 0)
	syntax := &parser.Insert{Name: parser.ObjectName{Parts: []parser.Identifier{{Text: "public"}, {Text: root.Name()}}}}
	if err := scope.Gate(syntax); err != nil {
		t.Fatal(err)
	}
	scope.Statement = syntax
	if err := core.ScopeAcquireRelationTarget(scope, syntax, syntax, true, false); err != nil {
		t.Fatal(err)
	}
	e.Mu.Lock()
	auth, err := e.AuthorizationLocked(scope.Op)
	if err == nil {
		scope.RoutineAuth = auth
		err = core.ScopeCapturePartitionInsertLocked(scope, e, auth, &updatedRoot)
	}
	e.Mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	host := scope.WriteHost()
	evaluation := exec.Context{
		EvalStatement: exec.EvalStatement{Context: scope.ActivateRuntime(scope.Op.Context()), Host: host, Catalog: e.CatalogRead(), Input: scope.Input, Output: scope.Output},
		EvalFrame:     exec.EvalFrame{Scope: 1, Frame: 1},
	}
	action := dml.NewInsertConflictState(&analyze.InsertConflict{}, 0)
	if err := action.SelectArbiters(&evaluation, &updatedRoot, e.CatalogRead()); err != nil {
		t.Fatal(err)
	}
	scope.InsertConflict = action
	rootRef := scope.LockedRef
	if err := dml.RegisterAfterStatement(host, analyze.Binding{Ref: rootRef, Relation: &updatedRoot}, stored.TriggerInsert); err != nil {
		t.Fatal(err)
	}
	integer, _ := e.CatalogRead().LookupType(sqltype.Int4)
	state := scope.PartitionInsert
	if state.Groups == nil {
		state.Groups = make(map[ids.ObjectAddress]*partition.InsertGroup)
	}
	group := func(leaf *catalog.Relation, rows ...[]sqltype.Value) {
		ref := rootRef.Domain().Ref(rootRef.Epoch, leaf.Address())
		binding, err := dml.BindUniqueWrite(host, ref)
		if err != nil {
			t.Fatal(err)
		}
		if len(binding.Keys) != 1 || !binding.Keys[0].Index.SQLIndex.Unique {
			t.Fatal("leaf unique arbiter was not bound", leaf.Name(), binding.Keys)
		}
		g := &partition.InsertGroup{Ref: ref, Unique: binding}
		for _, row := range rows {
			g.Rows.Append(index.WriteCandidate{Values: row})
		}
		state.Groups[leaf.Address()] = g
		state.Order = append(state.Order, g)
	}
	// The high group stages first and keeps its row and claim while the low
	// group's revalidation restores the statement's unique-key journal.
	highRow := []sqltype.Value{triggerUnitInt(t, integer, 20), triggerUnitInt(t, integer, 2)}
	first := []sqltype.Value{triggerUnitInt(t, integer, 5), triggerUnitInt(t, integer, 1)}
	second := []sqltype.Value{triggerUnitInt(t, integer, 6), triggerUnitInt(t, integer, 1)}
	group(high, highRow)
	group(&reordered, first, second)
	// Publish a new catalog state between admission and stage so the stale
	// DO NOTHING groups are revalidated against their leaf arbiters.
	e.Mu.Lock()
	e.Catalog.PublishLocked(catalog.CloneState(e.Catalog.State))
	e.Mu.Unlock()
	count, err := dml.ApplyInsertValidated(evaluation.Context, host, rootRef, index.WriteBatch{})
	if err != nil {
		t.Fatal(err)
	}
	if count != 2 || scope.InsertConflict.Affected != 2 {
		t.Fatal("stale partition DO NOTHING count used pre-revalidation batch", count, scope.InsertConflict.Affected)
	}
	if claims := len(e.Locks.CheckpointUnique(scope.LockTicket, nil)); claims != 2 {
		t.Fatal("stale partition DO NOTHING revalidation lost another group's unique claim", claims)
	}
	var transitions [][][]sqltype.Value
	for _, frame := range core.ScopeAfterTestFrames(scope) {
		for _, segment := range frame.Segments {
			if segment.Event == stored.TriggerInsert {
				transitions = append(transitions, segment.New)
			}
		}
	}
	want := [][]sqltype.Value{highRow, {triggerUnitInt(t, integer, 1), triggerUnitInt(t, integer, 5)}}
	if len(transitions) != 1 || !reflect.DeepEqual(transitions[0], want) {
		t.Fatal("stale partition DO NOTHING transition rows", transitions)
	}
	if err := scope.Finish(nil); err != nil {
		t.Fatal(err)
	}
	rows := e.Storage.Relations[low.Address()].Versions
	if len(rows) != 1 || !reflect.DeepEqual(rows[0].Values, first) {
		t.Fatal("staged rows retained a revalidation-dropped candidate", rows)
	}
	if rows := e.Storage.Relations[high.Address()].Versions; len(rows) != 1 || !reflect.DeepEqual(rows[0].Values, highRow) {
		t.Fatal("stale revalidation lost the other leaf group's row", rows)
	}
}

func TestInsertConflictClaimsPreserveAdvisoryCountsAndFinish(t *testing.T) {
	f := insertConflictUniqueFixture(t)
	scope, ref := insertConflictUnitScope(t, f)
	session := scope.Op.Session
	key := lock.Resource{Database: scope.Engine().Catalog.Domain, Kind: lock.AdvisoryBigintResource, Low: 42}
	for range 2 {
		advisoryUnitGrant(t, session, scope.TxRef, key, lock.AdvisoryShare)
		advisoryUnitGrant(t, session, scope.TxRef, key, lock.AdvisoryExclusive)
	}
	want := lock.Hold{Mode: lock.AdvisoryShare | lock.AdvisoryExclusive, Shared: 2, Exclusive: 2}
	manager := f.e.Locks
	// A session ticket has no candidate unique-key contribution. The mark must
	// not capture or later restore the persistent counted ownership.
	mark := manager.CheckpointUnique(session.Advisory.Ticket, nil)
	if len(mark) != 0 {
		t.Fatal("persistent ticket entered candidate checkpoint", mark)
	}
	manager.RestoreUnique(session.Advisory.Ticket, mark)
	row := insertConflictUnitRow(t, f, 20)
	admissionContext := scope.ActivateRuntime(scope.Op.Context())
	if admitted, err := dml.AdmitInsertRow(admissionContext, scope.WriteHost(), ref, &index.WriteCandidate{Values: row}, index.WriteBatch{}, nil); err != nil || !admitted {
		t.Fatal(admitted, err)
	}
	if admitted, err := dml.AdmitInsertRow(admissionContext, scope.WriteHost(), ref, &index.WriteCandidate{Values: insertConflictUnitRow(t, f, 10)}, index.WriteBatch{Values: [][]sqltype.Value{row}}, nil); err != nil || admitted {
		t.Fatal(admitted, err)
	}
	if got := advisoryUnitHold(session, key); got != want {
		t.Fatal("candidate omission altered counted grants", got, want)
	}
	if len(manager.CheckpointUnique(scope.LockTicket, nil)) != 1 {
		t.Fatal("accepted unique claim was lost or skipped claim leaked")
	}
	failure := errors.New("candidate statement rollback")
	if err := scope.Finish(failure); !errors.Is(err, failure) {
		t.Fatal(err)
	}
	if got := advisoryUnitHold(session, key); got != want {
		t.Fatal("statement Finish altered session ownership", got, want)
	}
	if len(manager.CheckpointUnique(scope.LockTicket, nil)) != 0 {
		t.Fatal("finished statement retained unique claims")
	}
	for range 2 {
		advisoryUnitUnlock(t, session, key, lock.AdvisoryExclusive, true)
		advisoryUnitUnlock(t, session, key, lock.AdvisoryShare, true)
	}
	if got := advisoryUnitHold(session, key); got != (lock.Hold{}) {
		t.Fatal("explicit advisory cleanup retained counts", got)
	}
}
