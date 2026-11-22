package binder_test

import (
	"context"
	"errors"
	"testing"

	"stuntgres/internal/engine"
	"stuntgres/internal/engine/core"
	"stuntgres/internal/engine/enginetest"
	"stuntgres/internal/engine/exec"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/sqltype"
)

// Public outcomes are covered in reference/types. These assertions retain the
// actual protocol definition, accepted folds and private portal graphs.
func TestCatalogVectorCompanionPreparedOwnership(t *testing.T) {
	for _, family := range []struct {
		name                   string
		outer, vector, numeric sqltype.ID
	}{
		{"int2vector", 1006, 22, 21},
		{"oidvector", 1013, 30, 26},
	} {
		for _, cause := range []string{"cancellation", "generation", "retirement"} {
			t.Run(family.name+"/"+cause, func(t *testing.T) {
				e := engine.New()
				s := enginetest.StartSession(t, e, nil)
				enginetest.SessionSQL(t, s, "BEGIN")
				cycle := s.NewProtocolCycle()
				command := func(fn func(*core.StatementScope) error) { enginetest.PreparedFoldProtocolCommand(t, e, s, cycle, fn) }
				// Existing immutable array concatenation supplies a real fold of
				// companion text values, without ARRAY[vector] classification.
				query := `SELECT array_cat('[-2:-1][3:4]={{"7 8",NULL},{"",9}}'::` + family.name + `[], '{}'::` + family.name + `[]) AS v`
				command(func(scope *core.StatementScope) error {
					_, err := scope.ParseProtocol("vector_owned", query, nil)
					return err
				})
				registry := core.PayloadOf(s).PreparedSQL
				definition := registry.Lookup("vector_owned")
				if definition == nil || definition.Description.Analysis == nil || definition.Description.Folds == nil || len(definition.Description.Results) != 1 {
					t.Fatal("missing actual prepared definition/description")
				}
				owner := definition.Description.Folds
				if owner.Current().Generation != 0 || len(owner.Current().Entries) != 0 {
					t.Fatal("Parse published evaluated values")
				}
				view := e.CatalogRead()
				lookup := func(id sqltype.ID) *sqltype.Descriptor {
					return view.MustType(ids.ObjectAddress{ClassID: ids.TypeClassID, ObjectID: ids.OID(id)}).SQLType
				}
				outer, vector, numeric := lookup(family.outer), lookup(family.vector), lookup(family.numeric)
				concat := view.MustProcedure(ids.ObjectAddress{ClassID: ids.ProcedureClassID, ObjectID: 383})
				if definition.Description.Results[0].Usage.Type != outer || outer.Element() != vector || vector.Element() != numeric {
					t.Fatal("description lost exact catalog type graph")
				}
				bind := func(name string) {
					command(func(scope *core.StatementScope) error {
						_, err := scope.BindProtocolPortal(name, "vector_owned", &enginetest.ProtocolReader{Data: []byte{0, 0, 0, 0, 0, 0}})
						return err
					})
				}
				bind("vector_first")
				first := registry.Binding("vector_first")
				// This is the actual immutable AcceptedFolds snapshot, not a copy
				// of a description pointing at the mutable definition owner.
				accepted := owner.Current()
				if first == nil || first.Folds == nil || first.Entry.Description.Folds != owner || len(accepted.Entries) == 0 || first.Folds.Generation != accepted.Generation || &first.Folds.Entries[0] != &accepted.Entries[0] {
					t.Fatal("binding did not retain actual accepted definition owner")
				}
				index := -1
				for i, entry := range accepted.Entries {
					if entry.Result.Type == outer && entry.Value.Type() == outer && entry.Callable == concat {
						if index >= 0 {
							t.Fatal("ambiguous companion capture")
						}
						index = i
					}
				}
				if index < 0 {
					t.Fatal("text input has no actual accepted companion fold")
				}
				retained := accepted.Entries[index]
				value := retained.Value
				if retained.Result != definition.Description.Results[0].Usage || retained.Occurrence == 0 || len(retained.Inputs) != 2 || retained.Inputs[0].Usage.Type != outer || retained.Inputs[1].Usage.Type != outer || retained.Callable != concat || retained.Operator != (ids.ObjectRef{}) {
					t.Fatal("array fold lost result/input/provenance authority")
				}
				if value.IsNull() || value.ArrayRank() != 2 || value.ArrayLen() != 4 || value.ArrayDimension(0) != (sqltype.ArrayDimension{Lower: -2, Length: 2}) || value.ArrayDimension(1) != (sqltype.ArrayDimension{Lower: 3, Length: 2}) {
					t.Fatal("retained outer shape/bounds changed")
				}
				children := []sqltype.Value{value.ArrayElement(0), value.ArrayElement(1), value.ArrayElement(2), value.ArrayElement(3)}
				for slot, child := range children {
					if child.Type() != vector || child.IsNull() != (slot == 1) {
						t.Fatal("retained vector generation/NULL changed", slot)
					}
					if slot == 1 {
						continue
					}
					length := []int{2, 0, 0, 1}[slot]
					if child.ArrayRank() != 1 || child.ArrayDimension(0) != (sqltype.ArrayDimension{Lower: 0, Length: int32(length)}) || child.ArrayLen() != length {
						t.Fatal("retained vector header changed", slot)
					}
					for leaf := range child.ArrayLen() {
						number := child.ArrayElement(leaf)
						want := int64(7 + leaf)
						if slot == 3 {
							want = 9
						}
						var n int64
						var err error
						if family.numeric == sqltype.Oid {
							var oid uint32
							oid, err = number.OID()
							n = int64(oid)
						} else {
							n, err = number.Integer()
						}
						if err != nil || n != want || number.Type() != numeric {
							t.Fatal("retained numeric generation/value changed", slot, leaf, n, err)
						}
					}
				}
				dimensions := value.ArrayDimensions()
				dimensions[0].Lower = 99
				if value.ArrayDimension(0).Lower != -2 {
					t.Fatal("retained outer dimensions alias caller storage")
				}
				assertGraph := func(binding *core.PreparedBinding) {
					t.Helper()
					if binding.Resource == nil || binding.Resource.Root == nil || len(binding.Resource.Root.Expressions) != 1 {
						t.Fatal("binding lost actual private execution graph")
					}
					literal, ok := binding.Resource.Root.Expressions[0].(plan.LiteralExpr)
					if !ok || literal.Value != value || literal.ResultUsage() != retained.Result || literal.Source != retained.Source || literal.Occurrence != retained.Occurrence || literal.RoutineReference != nil {
						t.Fatal("accepted graph lost exact immutable fold backing/provenance")
					}
					entry := binding.Folds.Entries[index]
					same, err := entry.Value.SamePayload(context.Background(), value)
					if err != nil || !same || entry.Value != value || !enginetest.SamePublishedFold(entry, retained) || &entry.Inputs[0] != &retained.Inputs[0] {
						t.Fatal("accepted capture/input backing or provenance changed", err)
					}
					for slot, child := range children {
						if entry.Value.ArrayElement(slot) != child {
							t.Fatal("accepted immutable vector backing changed", slot)
						}
					}
				}
				assertGraph(first)
				firstRoot := first.Resource.Root
				bind("vector_second")
				second := registry.Binding("vector_second")
				current := owner.Current()
				if second == nil || second == first || second.Folds == nil || second.Entry.Description.Folds != owner || second.Folds.Generation != accepted.Generation || current.Generation != accepted.Generation || &second.Folds.Entries[0] != &accepted.Entries[0] || &current.Entries[0] != &accepted.Entries[0] {
					t.Fatal("second Bind replaced immutable accepted owner/generation/backing")
				}
				assertGraph(first)
				assertGraph(second)
				secondRoot := second.Resource.Root
				if firstRoot == secondRoot {
					t.Fatal("accepted bindings shared mutable resource graphs")
				}

				// Fence a private attempt on this exact real definition owner. No
				// replacement definition, clone owner or fabricated accepted group.
				ctx, cancel := context.WithCancel(context.Background())
				op, err := s.Acquire(ctx)
				if err != nil {
					cancel()
					t.Fatal(err)
				}
				scope, err := e.StartStatement(op)
				if err != nil {
					op.Done()
					cancel()
					t.Fatal(err)
				}
				scope.Expected = &definition.Description
				e.Mu.Lock()
				auth, err := e.AuthorizationLocked(op)
				if err != nil {
					e.Mu.Unlock()
					_ = scope.Finish(err)
					op.Done()
					cancel()
					t.Fatal(err)
				}
				environment, err := e.PreparedEnvironmentLocked(auth, true)
				if err != nil {
					e.Mu.Unlock()
					_ = scope.Finish(err)
					op.Done()
					cancel()
					t.Fatal(err)
				}
				publication, err := core.BeginFoldPublish(&definition.Description, definition.Body, environment, auth.Catalog, nil)
				if err != nil || publication == nil {
					e.Mu.Unlock()
					_ = scope.Finish(err)
					op.Done()
					cancel()
					t.Fatal("missing actual publication attempt", err)
				}
				publication.Group.Entries = append([]exec.FoldConstant(nil), publication.Group.Entries...)
				publication.Group.Private = true
				publication.Group.Entries[index].Value = sqltype.Null(outer)
				switch cause {
				case "cancellation":
					cancel()
				case "generation":
					owner.Invalidate(true)
				case "retirement":
					definition.Description.Retire()
				}
				fenced := owner.Current()
				err = publication.Accept(op.Ctx, auth.Catalog, environment, e.Catalog.State.Epoch())
				e.Mu.Unlock()
				_ = scope.Finish(err)
				op.Done()
				cancel()
				if cause == "cancellation" && !errors.Is(err, context.Canceled) || cause != "cancellation" && !errors.Is(err, ids.ErrCatalogReplaced) || publication.Group.Sealed {
					t.Fatal("fence accepted private companion replacement", cause, err)
				}
				rejected := owner.Current()
				if definition.Description.Folds != owner || rejected.Generation != fenced.Generation || &rejected.Entries[0] != &accepted.Entries[0] || rejected.Entries[index].Value != value || !enginetest.SamePublishedFold(rejected.Entries[index], retained) || first.Folds.Generation != accepted.Generation || second.Folds.Generation != accepted.Generation || &first.Folds.Entries[0] != &accepted.Entries[0] || &second.Folds.Entries[0] != &accepted.Entries[0] {
					t.Fatal("rejection changed accepted owner/generation/backing/provenance")
				}
				if first.Resource.Root != firstRoot || second.Resource.Root != secondRoot {
					t.Fatal("rejection replaced accepted private portal graphs")
				}
				assertGraph(first)
				assertGraph(second)
				command(func(scope *core.StatementScope) error { return scope.CloseProtocolStatement("vector_owned") })
				if owner.Live() || first.Retired || second.Retired || accepted.Entries[index].Value != value {
					t.Fatal("definition retirement mutated retained accepted artifacts")
				}
				assertGraph(first)
				assertGraph(second)
				for _, name := range []string{"vector_first", "vector_second"} {
					command(func(scope *core.StatementScope) error { return scope.CloseProtocolPortal(name) })
				}
				if !first.Retired || !second.Retired || accepted.Entries[index].Value != value || !enginetest.SamePublishedFold(accepted.Entries[index], retained) {
					t.Fatal("portal cleanup mutated detached immutable accepted snapshot")
				}
				syncOp, _, err := s.AcquireCommand(context.Background())
				if err != nil {
					t.Fatal(err)
				}
				err = e.SyncProtocolCycle(syncOp, cycle)
				syncOp.Done()
				if err != nil {
					t.Fatal(err)
				}
				enginetest.SessionSQL(t, s, "ROLLBACK")
			})
		}
	}
}
