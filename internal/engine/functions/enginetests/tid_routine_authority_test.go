package enginetests_test

import (
	"context"
	"testing"

	"stuntgres/internal/engine"
	"stuntgres/internal/engine/analyze"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/core"
	"stuntgres/internal/engine/enginetest"
	"stuntgres/internal/engine/exec"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/functions"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/routine"
	"stuntgres/internal/engine/stored"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqltype"
)

// The expected identities are independently enumerated REL_18_0 declarations.
// Real row operands preserve the selected operator rather than a folded constant.
func TestTIDRoutineAuthority(t *testing.T) {
	for _, test := range []struct {
		operator, name string
		id             ids.OID
	}{
		{"=", "tideq", 1292},
		{"<>", "tidne", 1265},
		{"<", "tidlt", 2791},
		{"<=", "tidle", 2793},
		{">=", "tidge", 2792},
		{">", "tidgt", 2790},
	} {
		t.Run(test.name, func(t *testing.T) {
			e := engine.New()
			admin, finish := enginetest.RoleOperation(t, e, "postgres")
			enginetest.RoleExecute(t, e, admin, "CREATE ROLE tid_original_reader LOGIN")
			enginetest.RoleExecute(t, e, admin, "CREATE TABLE tid_inputs(lhs tid,rhs tid)")
			finish()
			// Admit the owned reader statement only after its input DDL exists.
			reader, readerDone := enginetest.RoleOperation(t, e, "tid_original_reader")
			defer readerDone()
			ref := enginetest.RoleTableRef(t, e, "public.tid_inputs")
			input, _ := reader.Session.Settings.Presentation()
			raw := enginetest.Statement(t, "SELECT lhs "+test.operator+" rhs").(*parser.Select).Targets[0]
			e.Mu.Lock()
			auth, err := e.AuthorizationLocked(reader)
			if err != nil {
				e.Mu.Unlock()
				t.Fatal(err)
			}
			binder := core.NewExpressionBinder(context.Background(), e, input, reader, nil)
			binder.Query.Auth, binder.Target.Ref = &auth, ref
			binder.Target.Relation = auth.Catalog.MustRelation(ref.Address)
			bindTestTargetNamespace(binder)
			node, err := binder.Bind(raw, analyze.ExpressionPolicy{Context: analyze.ProjectionContext})
			e.Mu.Unlock()
			if err != nil {
				t.Fatal("actual TID operator selection", err)
			}
			outer, err := routine.ExpressionRoutineDescriptor(node)
			if err != nil || outer == nil || outer.Builtin == nil {
				t.Fatal("missing selected declaration", outer, err)
			}
			declaration := outer.Builtin
			wantIdentity := catalog.RoutineIdentity{ID: test.id, Namespace: ids.PGCatalogNamespaceOID, Name: test.name, Signature: "27,27"}
			if declaration.Identity != wantIdentity || declaration.Result != 16 || declaration.Kind != catalog.FunctionRoutine || !declaration.Strict || declaration.Volatility != expr.Immutable || declaration.Parallel != 's' || declaration.ReturnsSet || declaration.Variadic != 0 || declaration.Defaults != 0 || declaration.Providers != functions.OperatorRoutineProvider || node.ResultUsage().Type.ID() != sqltype.Bool {
				t.Fatal("released canonical declaration", declaration, node.ResultUsage())
			}
			address := ids.ObjectAddress{ClassID: ids.ProcedureClassID, ObjectID: test.id}
			if auth.Catalog.Get(address) != outer || outer.Address() != address || outer.Namespace() != (ids.ObjectAddress{ClassID: ids.NamespaceClassID, ObjectID: ids.PGCatalogNamespaceOID}) || outer.Name() != test.name || outer.Signature != "27,27" || outer.Result != 16 || outer.RoutineKind != catalog.FunctionRoutine || !outer.Strict || outer.Volatility != expr.Immutable {
				t.Fatal("selected original owned descriptor", outer)
			}
			if len(outer.Body) != 0 {
				t.Fatal("INTERNAL TID operator acquired SQL helper edges", outer.Body)
			}
			wantRef := e.Catalog.Domain.Ref(auth.Catalog.Epoch(), address)
			procedures := 0
			for _, dependency := range binder.Dependencies {
				if dependency.Ref.Address.ClassID != ids.ProcedureClassID {
					continue
				}
				procedures++
				if dependency.Ref != wantRef || dependency.Revision != outer.Revision() {
					t.Fatal("original selected reference and revision", dependency, wantRef, outer.Revision())
				}
			}
			if procedures != 1 {
				t.Fatal("exact original routine manifest", binder.Dependencies)
			}
			evaluation := exec.Context{EvalStatement: exec.EvalStatement{Context: context.Background()}, EvalAdmission: exec.EvalAdmission{RoutineAuthority: &auth, RoutineRecipe: true, RoutineChecks: binder.Dependencies}}
			if err := exec.AdmitRoutineCall(&evaluation, node, true, false); err != nil {
				t.Fatal("original authority", err)
			}
			foreign := engine.New()
			for _, mode := range []string{"missing", "foreign", "stale epoch", "stale revision"} {
				var checks []catalog.ExpressionDependency
				for _, dependency := range binder.Dependencies {
					if dependency.Ref.Address == address {
						switch mode {
						case "missing":
							continue
						case "foreign":
							dependency.Ref = foreign.Catalog.Domain.Ref(dependency.Ref.Epoch, dependency.Ref.Address)
						case "stale epoch":
							dependency.Ref.Epoch++
						case "stale revision":
							dependency.Revision++
						}
					}
					checks = append(checks, dependency)
				}
				evaluation.RoutineChecks = checks
				if err := exec.AdmitRoutineCall(&evaluation, node, true, false); err == nil {
					t.Fatal("accepted invalid original routine lifetime", mode)
				}
			}
			remapped, _, err := stored.RetagTypes(foreign.CatalogRead(), node, func(old *sqltype.Descriptor) *sqltype.Descriptor {
				current, _ := foreign.CatalogRead().LookupType(old.ID())
				return current
			})
			if err != nil {
				t.Fatal(err)
			}
			evaluation.RoutineChecks = []catalog.ExpressionDependency{}
			if err := exec.AdmitRoutineCall(&evaluation, remapped, true, false); err == nil {
				t.Fatal("foreign retag manufactured original lifetime")
			}
			evaluation.RoutineChecks = binder.Dependencies
			if err := exec.AdmitRoutineCall(&evaluation, node, true, false); err != nil {
				t.Fatal("negative probes changed source authority", err)
			}
		})
	}
}
