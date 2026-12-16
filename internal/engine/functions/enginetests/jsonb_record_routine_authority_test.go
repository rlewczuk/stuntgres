package enginetests_test

import (
	"context"
	"errors"
	"reflect"
	"testing"

	"stuntgres/internal/engine"
	"stuntgres/internal/engine/access"
	"stuntgres/internal/engine/analyze"
	"stuntgres/internal/engine/authorization"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/core"
	"stuntgres/internal/engine/enginetest"
	"stuntgres/internal/engine/exec"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/functions"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/engine/role"
	"stuntgres/internal/engine/routine"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/engine/stored"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqltype"
)

func jsonbRecordRoutineUnitFixture(t *testing.T) (*core.Engine, *session.Operation, *core.StatementScope) {
	t.Helper()
	e := engine.New()
	op, done := enginetest.RoleOperation(t, e, "postgres")
	t.Cleanup(done)
	for _, query := range []string{
		"CREATE TABLE strict_null_rows(v integer)",
		"CREATE DOMAIN strict_null_checked AS integer CONSTRAINT strict_null_present CHECK(VALUE IS NOT NULL)",
		"CREATE VIEW jsonb_authority_recipe AS SELECT * FROM jsonb_to_record('{}'::jsonb) AS j(a integer,b text)",
	} {
		enginetest.RoleExecute(t, e, op, query)
	}
	roleAttributeCreate(t, e, op, "jsonb_authority_owner", false, parser.RoleOptions{Present: parser.RoleLogin, Login: true})
	roleAttributeCreate(t, e, op, "jsonb_authority_reader", false, parser.RoleOptions{Present: parser.RoleLogin, Login: true})
	scope, err := e.StartStatement(op)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { scope.Finish(nil) })
	result, err := scope.Execute(enginetest.Statement(t, "SELECT 1"), 0, nil)
	if err != nil {
		t.Fatal(err)
	}
	if result.Rows != nil {
		result.Rows.Close()
	}
	return e, op, scope
}

// Public conversion and ACL answers belong to the shared reference scenario.
// These bind genuine carriers and exercise their original owning lifetimes.
func TestJSONBRecordRoutineOriginalAuthority(t *testing.T) {
	e, op, scope := jsonbRecordRoutineUnitFixture(t)
	other, otherOp, otherScope := jsonbRecordRoutineUnitFixture(t)
	_, _, foreign := strictNullUnitBind(t, other, otherOp, otherScope, "1")
	for _, tc := range []struct {
		name, expression, signature             string
		oid, result                             ids.OID
		strict, set, anonymous, populate, valid bool
	}{
		{"populate", "jsonb_populate_record(NULL::strict_null_rows,'{}'::jsonb)", "2283,3802", 3209, 2283, false, false, false, true, false},
		{"populate_set", "jsonb_populate_recordset(NULL::strict_null_rows,'[]'::jsonb)", "2283,3802", 3475, 2283, false, true, false, true, false},
		{"to_record", "jsonb_to_record(NULL::jsonb)", "3802", 3490, 2249, true, false, true, false, false},
		{"to_recordset", "jsonb_to_recordset('[]'::jsonb)", "3802", 3491, 2249, false, true, true, false, false},
		{"valid", "jsonb_populate_record_valid(NULL::strict_null_rows,NULL::jsonb)", "2283,3802", 6338, 16, false, false, false, true, true},
		{"populate_anonymous", "jsonb_populate_record(NULL::record,'{}'::jsonb)", "2283,3802", 3209, 2283, false, false, true, true, false},
		{"populate_set_anonymous", "jsonb_populate_recordset(NULL::record,'[]'::jsonb)", "2283,3802", 3475, 2283, false, true, true, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			node, binder, evaluation := strictNullUnitBind(t, e, op, scope, tc.expression)
			call, ok := node.(functions.JSONBRecord)
			if !ok {
				t.Fatal("original JSONB carrier", node)
			}
			arity := 1
			if tc.populate {
				arity = 2
			}
			if len(call.Args) != arity || call.Definitions || call.Unresolved != tc.anonymous || call.ReturnsSet() != tc.set || expr.IsSetSource(call) != tc.set || !expr.AllowsSource(call) || binder.Clause.QueryHasTargetSet != tc.set {
				t.Fatal("physical/source/project contract", call)
			}
			if call.Properties().Volatility != expr.Stable || call.Properties().StageDependent != tc.set || !call.Properties().RuntimeDomainConversion || call.Properties().DomainDependent {
				t.Fatal("stable/domain/stage properties", call.Properties())
			}
			if call.Args[arity-1].ResultUsage().Type.ID() != sqltype.JSONB {
				t.Fatal("lost JSONB input")
			}
			if tc.populate && call.RecordUsage() != call.Args[0].ResultUsage() {
				t.Fatal("lost physical base usage")
			}
			if tc.valid {
				if call.ResultUsage().Type.ID() != sqltype.Bool || call.RecordUsage() == call.ResultUsage() {
					t.Fatal("valid must retain real base and BOOL result")
				}
			}
			captured, err := routine.ExpressionRoutineDescriptor(call)
			if err != nil || captured == nil || captured.Builtin == nil {
				t.Fatal("missing original descriptor", captured, err)
			}
			address := ids.ObjectAddress{ClassID: ids.ProcedureClassID, ObjectID: tc.oid, SubID: 0}
			d := captured.Builtin
			if captured.Address() != address || captured.Namespace() != (ids.ObjectAddress{ClassID: ids.NamespaceClassID, ObjectID: 11, SubID: 0}) || captured.Name() != call.Name || string(captured.Signature) != tc.signature || captured.Result != tc.result || captured.RoutineKind != catalog.FunctionRoutine || captured.Strict != tc.strict || captured.Volatility != expr.Stable || captured.Revision() == 0 || len(captured.Body) != 0 {
				t.Fatal("released identity", captured)
			}
			if d.Kind != catalog.FunctionRoutine || d.Result != tc.result || d.Strict != tc.strict || d.Volatility != expr.Stable || d.Parallel != 's' || d.ReturnsSet != tc.set || d.Variadic != 0 || d.Defaults != 0 || d.Providers&functions.JSONRoutineProvider == 0 {
				t.Fatal("released full declaration", d)
			}
			if evaluation.Catalog.Get(address) != captured {
				t.Fatal("not the borrowed owned descriptor")
			}
			original := append([]catalog.ExpressionDependency(nil), binder.Dependencies...)
			selected := 0
			for _, dependency := range original {
				if dependency.Ref.Address == address {
					selected++
					if dependency.Ref.Domain() != e.Catalog.Domain || dependency.Ref.Epoch != evaluation.Catalog.Epoch() || dependency.Revision != captured.Revision() {
						t.Fatal("original ref/epoch/revision", dependency)
					}
				} else if dependency.Ref.Address.ClassID == ids.ProcedureClassID {
					t.Fatal("implicit codec/helper EXECUTE edge", dependency)
				}
			}
			if selected != 1 {
				t.Fatal("original selected manifest cardinality", selected)
			}
			before := call
			before.Args = append([]expr.Expr(nil), call.Args...)
			rebuilt, err := call.Reconstruct(call.Info, call.Args)
			if err != nil || !reflect.DeepEqual(rebuilt, call) {
				t.Fatal("reconstruct lost physical metadata", err)
			}
			if tc.valid {
				raw := enginetest.Statement(t, "SELECT "+tc.expression).(*parser.Select).Targets[0].(parser.FunctionExpr)
				if _, err := binder.CompleteFunctionDefinitions(raw, call, []parser.FunctionColumnDefinition{
					{Name: parser.Identifier{Text: "a"}, Type: parser.TypeName{Name: "integer"}},
				}); err == nil {
					t.Fatal("BOOL validity accepted a fake record definition")
				}
			}
			if tc.anonymous {
				raw := enginetest.Statement(t, "SELECT "+tc.expression).(*parser.Select).Targets[0].(parser.FunctionExpr)
				_, sourceBinder, _ := strictNullUnitBind(t, e, op, scope, tc.expression)
				sourceBinder.Clause.AggregateClause = "FROM"
				sourceBinder.Query.Namespace = &analyze.QueryNamespace{}
				e.Mu.Lock()
				source, sourceErr := sourceBinder.BindFunctionSource(raw)
				e.Mu.Unlock()
				if sourceErr != nil {
					t.Fatal("actual FROM binding", sourceErr)
				}
				completed, err := sourceBinder.CompleteFunctionDefinitions(raw, source, []parser.FunctionColumnDefinition{
					{Name: parser.Identifier{Text: "a"}, Type: parser.TypeName{Name: "strict_null_checked"}},
					{Name: parser.Identifier{Text: "b"}, Type: parser.TypeName{Name: "text"}},
				})
				if err != nil {
					t.Fatal("actual FROM completion", err)
				}
				next := completed.(functions.JSONBRecord)
				sourceCall := source.(functions.JSONBRecord)
				if !reflect.DeepEqual(next.Args, sourceCall.Args) || next.Source != sourceCall.Source || next.Occurrence != sourceCall.Occurrence {
					t.Fatal("completion changed source occurrence or inputs", sourceCall, next)
				}
				if len(next.Args) != len(call.Args) {
					t.Fatal("completion changed input arity", next.Args, call.Args)
				}
				// Separate bindings allocate distinct expansions. Compare every
				// other literal field, including usage, properties and authority.
				for i, argument := range next.Args {
					got, ok := argument.(plan.LiteralExpr)
					want, wantOK := call.Args[i].(plan.LiteralExpr)
					if !ok || !wantOK {
						t.Fatal("expected literal record inputs", argument, call.Args[i])
					}
					if got.Source != want.Source || got.Occurrence == 0 || want.Occurrence == 0 || got.Occurrence == want.Occurrence {
						t.Fatal("separate bindings lost distinct fold provenance", got.Info, want.Info)
					}
					got.Occurrence = want.Occurrence
					if !reflect.DeepEqual(got, want) {
						t.Fatal("completion changed input contract beyond fold occurrence", got, want)
					}
				}
				if !next.Definitions || next.Unresolved || next.Info.RoutineReference != captured || next.SourcePosition() != call.SourcePosition() || next.Name != call.Name || next.RecordUsage() != next.ResultUsage() || next.ResultUsage().Type.CompositeLen() != 2 || !next.Properties().DomainDependent || !next.Properties().RuntimeDomainConversion || next.Properties().Volatility != expr.Stable || next.Properties().StageDependent != tc.set {
					t.Fatal("completion lost authority/layout/properties", next)
				}
				reconstructed, err := next.Reconstruct(next.Info, next.Args)
				if err != nil || !reflect.DeepEqual(reconstructed, next) {
					t.Fatal("completed reconstruction", err)
				}
				if err := exec.AdmitRoutineCall(&evaluation, next, false, false); err != nil {
					t.Fatal("completed occurrence admission", err)
				}
			}
			// false,false is the actual source/project demand stage, not the
			// scalar planner's intentional SETOF skip. RECORD strictness and
			// valid's nonstrict BOOL must not erase even all-NULL calls here.
			if err := exec.AdmitRoutineCall(&evaluation, call, false, false); err != nil {
				t.Fatal("original admission", err)
			}
			missing := make([]catalog.ExpressionDependency, 0, len(original))
			for _, dep := range original {
				if dep.Ref.Address != address {
					missing = append(missing, dep)
				}
			}
			for _, manifest := range [][]catalog.ExpressionDependency{nil, {}, missing} {
				probe := evaluation
				probe.RoutineChecks = manifest
				if err := exec.AdmitRoutineCall(&probe, call, false, false); err == nil {
					t.Fatal("missing owning manifest rescued by OID")
				}
			}
			for _, mutation := range []string{"epoch", "revision", "foreign_ref"} {
				copied := append([]catalog.ExpressionDependency(nil), original...)
				for i := range copied {
					if copied[i].Ref.Address == address {
						switch mutation {
						case "epoch":
							copied[i].Ref.Epoch++
						case "revision":
							copied[i].Revision++
						case "foreign_ref":
							copied[i].Ref = other.Catalog.Domain.Ref(copied[i].Ref.Epoch, copied[i].Ref.Address)
						}
					}
				}
				probe := evaluation
				probe.RoutineChecks = copied
				if err := exec.AdmitRoutineCall(&probe, call, false, false); err == nil {
					t.Fatal("invalid original manifest admitted", mutation)
				}
			}
			probe := evaluation
			probe.RoutineChecks = append([]catalog.ExpressionDependency(nil), original...)
			if err := exec.AdmitRoutineCall(&probe, call, false, false); err != nil {
				t.Fatal("full original ref copy lost authority", err)
			}
			probe.RoutineAuthority = foreign.RoutineAuthority
			if err := exec.AdmitRoutineCall(&probe, call, false, false); err == nil {
				t.Fatal("foreign same-OID authority admitted")
			}
			mapped, _, err := stored.RetagTypes(other.CatalogRead(), call, func(old *sqltype.Descriptor) *sqltype.Descriptor {
				if old == nil || old.IsDeferredRecord() {
					return old
				}
				current, _ := other.CatalogRead().LookupType(old.ID())
				return current
			})
			if err != nil {
				t.Fatal("actual foreign retag", err)
			}
			retagged := mapped.(functions.JSONBRecord)
			if retagged.Name != call.Name || len(retagged.Args) != len(call.Args) || retagged.Definitions != call.Definitions || retagged.Unresolved != call.Unresolved || retagged.SourcePosition() != call.SourcePosition() || retagged.Properties() != call.Properties() {
				t.Fatal("retag changed physical carrier contract", retagged)
			}
			for _, manifest := range [][]catalog.ExpressionDependency{original, nil, {}} {
				probe.RoutineChecks = manifest
				if err := exec.AdmitRoutineCall(&probe, mapped, false, false); err == nil {
					t.Fatal("retag manufactured destination manifest")
				}
			}
			changed := *core.RoutineAuthorityView(&evaluation)
			changed.Catalog = changed.Catalog.WithState(catalog.CloneState(changed.Catalog.State()))
			replacement := *captured
			replacement.Strict = !captured.Strict
			changed.Catalog.State().SetDescriptor(address, &replacement)
			probe = evaluation
			probe.RoutineAuthority = &changed
			if err := exec.AdmitRoutineCall(&probe, call, false, false); err == nil {
				t.Fatal("incompatible declaration admitted")
			}
			invalid := call
			invalid.Info.RoutineReference = (*catalog.Procedure)(nil)
			if err := exec.AdmitRoutineCall(&evaluation, invalid, false, false); err == nil {
				t.Fatal("typed nil carrier admitted")
			}
			if !reflect.DeepEqual(call, before) || !reflect.DeepEqual(binder.Dependencies, original) {
				t.Fatal("probes mutated original graph/manifest")
			}
			if err := exec.AdmitRoutineCall(&evaluation, call, false, false); err != nil {
				t.Fatal("original admission lost", err)
			}
		})
	}
}

func TestJSONBRecordRoutineStoredRecipe(t *testing.T) {
	e, op, scope := jsonbRecordRoutineUnitFixture(t)
	view := e.CatalogRead()
	ref := enginetest.RoleTableRef(t, e, "jsonb_authority_recipe")
	recipe := view.MustRelation(ref.Address)
	node, binder, evaluation := strictNullUnitBind(t, e, op, scope, "jsonb_to_record('{}'::jsonb)")
	original := append([]catalog.ExpressionDependency(nil), binder.Dependencies...)
	call := node.(functions.JSONBRecord)
	captured, err := routine.ExpressionRoutineDescriptor(call)
	if err != nil || captured == nil {
		t.Fatal("original stored-call descriptor", err)
	}
	owner, revision := captured.Owner, captured.Revision()
	identity := func(d *sqltype.Descriptor) *sqltype.Descriptor { return d }
	grafted, _, err := stored.MapExpression(view, call, stored.ScalarRetag{Type: identity, Recipe: recipe}, nil, nil)
	if err != nil {
		t.Fatal("graft actual stored recipe", err)
	}
	raw := enginetest.Statement(t, "SELECT jsonb_to_record('{}'::jsonb)").(*parser.Select).Targets[0].(parser.FunctionExpr)
	completed, err := binder.CompleteFunctionDefinitions(raw, grafted, []parser.FunctionColumnDefinition{
		{Name: parser.Identifier{Text: "a"}, Type: parser.TypeName{Name: "integer"}},
		{Name: parser.Identifier{Text: "b"}, Type: parser.TypeName{Name: "text"}},
	})
	if err != nil {
		t.Fatal("complete grafted occurrence", err)
	}
	finished := completed.(functions.JSONBRecord)
	shape := finished.ResultUsage().Type
	if !shape.IsComposite() || shape.CompositeLen() != 2 || shape.CompositeMember(0).Usage.Type.ID() != sqltype.Int4 || shape.CompositeMember(1).Usage.Type.ID() != sqltype.Text {
		t.Fatal("actual completed layout")
	}
	rebuilt, err := finished.Reconstruct(finished.Info, finished.Args)
	if err != nil {
		t.Fatal(err)
	}
	retagged, _, err := stored.RetagTypes(view, rebuilt, identity)
	if err != nil {
		t.Fatal(err)
	}
	for i, retained := range []expr.Expr{grafted, finished, rebuilt, retagged} {
		next := retained.(functions.JSONBRecord)
		if next.Info.RoutineReference != captured || next.Info.RoutineRecipeReference != recipe || next.SourcePosition() != call.SourcePosition() || next.Definitions != (i != 0) || next.Unresolved != (i == 0) || next.Name != call.Name || len(next.Args) != len(call.Args) || next.Args[0].ResultUsage() != call.Args[0].ResultUsage() {
			t.Fatal("stored chain lost original authority/arguments", next)
		}
		childRecipe, err := routine.ExpressionRecipeDescriptor(next.Args[0])
		if err != nil || childRecipe != recipe {
			t.Fatal("stored child lost owning recipe", err)
		}
		if err := exec.AdmitRoutineCall(&evaluation, retained, false, false); err != nil {
			t.Fatal("stored original manifest admission", err)
		}
		missing := make([]catalog.ExpressionDependency, 0, len(stored.ViewOf(recipe).Dependencies()))
		for _, dependency := range stored.ViewOf(recipe).Dependencies() {
			if dependency.Ref.Address != captured.Address() {
				missing = append(missing, dependency)
			}
		}
		for _, manifest := range [][]catalog.ExpressionDependency{nil, {}, missing} {
			probe := evaluation
			// Select the genuine owning recipe just as normal admission does,
			// then remove its own selected-call authority. Do not allow a
			// recipe reselection to replace the deliberately absent manifest.
			if err := exec.SelectExpressionRecipe(&probe, recipe); err != nil {
				t.Fatal("select stored owning recipe", err)
			}
			probe.RoutineChecks = manifest
			if err := exec.AdmitRoutineCall(&probe, retained, false, false); err == nil {
				t.Fatal("stored chain rescued missing owning manifest")
			}
		}
	}
	if call.Info.RoutineReference != captured || call.Info.RoutineRecipeReference != nil || call.Definitions || !call.Unresolved || captured.Owner != owner || captured.Revision() != revision || view.Get(captured.Address()) != captured || !reflect.DeepEqual(evaluation.RoutineChecks, original) {
		t.Fatal("stored chain mutated original")
	}
	if childRecipe, err := routine.ExpressionRecipeDescriptor(call.Args[0]); err != nil || childRecipe != nil {
		t.Fatal("stored chain mutated original child ancestry", err)
	}
	if err := exec.AdmitRoutineCall(&evaluation, call, false, false); err != nil {
		t.Fatal("original captured manifest lost admission", err)
	}
}

func TestJSONBRecordRoutineEndedScope(t *testing.T) {
	e, op, scope := jsonbRecordRoutineUnitFixture(t)
	var nodes []expr.Expr
	var evaluations []exec.Context
	for _, expression := range []string{
		"jsonb_populate_record(NULL::strict_null_rows,NULL::jsonb)",
		"jsonb_populate_recordset(NULL::strict_null_rows,NULL::jsonb)",
		"jsonb_to_record(NULL::jsonb)",
		"jsonb_to_recordset(NULL::jsonb)",
		"jsonb_populate_record_valid(NULL::strict_null_rows,NULL::jsonb)",
	} {
		node, _, evaluation := strictNullUnitBind(t, e, op, scope, expression)
		scope.RoutineAuth = *core.RoutineAuthorityView(&evaluation)
		evaluation.RoutineAuthority = nil
		if err := exec.AdmitRoutineCall(&evaluation, node, false, false); err != nil {
			t.Fatal("live owning scope", err)
		}
		nodes = append(nodes, node)
		evaluations = append(evaluations, evaluation)
	}
	scope.Finish(nil)
	for i, node := range nodes {
		if err := exec.AdmitRoutineCall(&evaluations[i], node, false, false); err == nil {
			t.Fatal("ended owning scope rescued by descriptor")
		}
	}
}

func eMustJSONBRoutineAuthority(t *testing.T, e *core.Engine, op *session.Operation) *core.AuthorizationView {
	t.Helper()
	e.Mu.Lock()
	defer e.Mu.Unlock()
	auth, err := e.AuthorizationLocked(op)
	if err != nil {
		t.Fatal(err)
	}
	return &auth
}

func TestJSONBRecordRoutineFailedConstructor(t *testing.T) {
	e := engine.New()
	b := enginetest.ExpressionBinder(t, context.Background(), e, sqltype.InputEnvironment{}, nil)
	b.Clause.AggregateClause = "FROM"
	usage := b.Type(sqltype.Int4).Usage()
	usage.Typmod = 0
	column := catalog.Column{Name: "base", Usage: usage}
	b.Query.Namespace = &analyze.QueryNamespace{Columns: []analyze.QueryColumn{{Descriptor: column, Slot: 0, Leaf: -1, Physical: -1}}, Frame: []catalog.Column{column}}
	raw := enginetest.Statement(t, "SELECT jsonb_populate_record(base,'{}'::jsonb)").(*parser.Select).Targets[0].(parser.FunctionExpr)
	_, err := b.BindFunctionSource(raw)
	if err == nil {
		t.Fatal("real constructor failure", err)
	}
	for _, dependency := range b.Dependencies {
		if dependency.Ref.Address == (ids.ObjectAddress{ClassID: ids.ProcedureClassID, ObjectID: 3209, SubID: 0}) {
			t.Fatal("failed constructor captured outer routine", dependency)
		}
	}
}

// Owner transfer changes the definition revision. Original-source admission
// remains fenced; a hard recipe may follow the same immutable declaration only
// through its original full manifest and current privileges.
func TestJSONBRecordRoutineOwnershipCOW(t *testing.T) {
	e, op, scope := jsonbRecordRoutineUnitFixture(t)
	other := engine.New()
	foreignOwner := other.RoleStore.Published.Root.Read(authorization.PrincipalRef{}).LookupRef("postgres")
	readerOp, readerDone := enginetest.RoleOperation(t, e, "jsonb_authority_reader")
	defer readerDone()
	ownerOp, ownerDone := enginetest.RoleOperation(t, e, "jsonb_authority_owner")
	defer ownerDone()
	for _, expression := range []string{
		"jsonb_populate_record(NULL::strict_null_rows,'{}'::jsonb)",
		"jsonb_populate_recordset(NULL::strict_null_rows,'[]'::jsonb)",
		"jsonb_to_record('{}'::jsonb)",
		"jsonb_to_recordset('[]'::jsonb)",
		"jsonb_populate_record_valid(NULL::strict_null_rows,'{}'::jsonb)",
	} {
		node, binder, evaluation := strictNullUnitBind(t, e, op, scope, expression)
		captured, err := routine.ExpressionRoutineDescriptor(node)
		if err != nil {
			t.Fatal(err)
		}
		original := append([]catalog.ExpressionDependency(nil), binder.Dependencies...)
		base := e.CatalogRead()
		// Reusing a live, same-domain principal is a genuine owner-COW.
		target := e.RoleStore.Published.Root.Read(authorization.PrincipalRef{}).LookupRef("jsonb_authority_owner")
		stage := e.BeginCatalogStage(base)
		if err := role.StageOwnership(stage, captured, target); err != nil {
			t.Fatal(err)
		}
		ownershipUnitPublish(t, e, stage)
		e.DiscardCatalogStage(stage)
		current := e.CatalogRead().MustProcedure(captured.Address())
		if current == captured || current.Owner != target || current.Revision() == captured.Revision() || base.Get(captured.Address()) != captured {
			t.Fatal("owner COW/source immutability")
		}
		auth := eMustJSONBRoutineAuthority(t, e, op)
		ownerAuth := eMustJSONBRoutineAuthority(t, e, ownerOp)
		if got, err := routine.ValidateRoutineDescriptor(auth.Catalog, auth.Roles, captured); err != nil || got != current {
			t.Fatal("compatible owner declaration", err)
		}
		for _, dep := range original {
			if dep.Ref.Address == captured.Address() {
				if err := ownerAuth.Check(access.Requirement{Object: dep.Ref, Privileges: authorization.ExecutePrivilege}); err != nil {
					t.Fatal("fresh current-owner permission", err)
				}
			}
		}
		if err := exec.AdmitRoutineCall(&evaluation, node, false, false); err != nil {
			t.Fatal("retained original snapshot admission", err)
		}
		probe := evaluation
		probe.RoutineAuthority = auth
		if err := exec.AdmitRoutineDescriptor(auth.AdmissionAccess(), original, captured, nil); err == nil {
			t.Fatal("owner revision rescued direct original graph")
		}
		if err := exec.AdmitRoutineCall(&probe, node, false, false); err != nil {
			t.Fatal("original hard manifest lost immutable owner-COW identity", err)
		}
		fresh, freshBinder, freshEvaluation := strictNullUnitBind(t, e, op, scope, expression)
		freshDescriptor, err := routine.ExpressionRoutineDescriptor(fresh)
		if err != nil || freshDescriptor != current {
			t.Fatal("fresh analysis did not capture owner/revision", err)
		}
		freshEvaluation.RoutineAuthority = ownerAuth
		if err := exec.AdmitRoutineCall(&freshEvaluation, fresh, false, false); err != nil {
			t.Fatal("fresh current admission", err)
		}
		found := false
		for _, dep := range freshBinder.Dependencies {
			if dep.Ref.Address == current.Address() {
				found = dep.Revision == current.Revision() && dep.Ref.Domain() == e.Catalog.Domain
			}
		}
		if !found {
			t.Fatal("fresh original manifest")
		}
		// The hard lane follows identity, never the old descriptor's ACL.
		for _, dep := range original {
			if dep.Ref.Address != captured.Address() {
				continue
			}
			// An explicit ACL also replaces the owner's implicit EXECUTE.
			// Keep that privilege genuinely granted to the current owner while
			// revoking PUBLIC/the reader, rather than assuming ownership alone
			// supplies execution rights through an explicitly empty ACL.
			acl := authorization.ACLValue{Explicit: true, Entries: []authorization.ACLEntry{
				objectACLUnitEntry(target, target, authorization.ExecutePrivilege, 0),
			}}
			if err := enginetest.SetObjectACL(e, context.Background(), dep.Ref, acl); err != nil {
				t.Fatal(err)
			}
		}
		denied := evaluation
		deniedAuth := eMustJSONBRoutineAuthority(t, e, readerOp)
		denied.RoutineAuthority = deniedAuth
		err = exec.CheckRecipeRoutineDescriptor(&denied, deniedAuth.AdmissionAccess(), original, captured)
		var state interface{ SQLState() string }
		if !errors.As(err, &state) || state.SQLState() != "42501" {
			t.Fatal("hard owner-COW capture did not enforce current EXECUTE", err)
		}
		owned := evaluation
		currentOwnerAuth := eMustJSONBRoutineAuthority(t, e, ownerOp)
		owned.RoutineAuthority = currentOwnerAuth
		if err := exec.CheckRecipeRoutineDescriptor(&owned, currentOwnerAuth.AdmissionAccess(), original, captured); err != nil {
			t.Fatal("hard owner-COW capture lost current owner authority", err)
		}
		if err := exec.AdmitRoutineCall(&evaluation, node, false, false); err != nil {
			t.Fatal("hard owner-COW changed retained original snapshot", err)
		}
		// Foreign and zero owners travel through the same actual COW seam.
		// Validate the staged carrier against genuine authority; never forge a
		// raw descriptor owner or manufacture a destination manifest.
		for _, owner := range []authorization.PrincipalRef{{}, foreignOwner} {
			badStage := e.BeginCatalogStage(e.CatalogRead())
			if err := role.StageOwnership(badStage, current, owner); err != nil {
				t.Fatal(err)
			}
			bad := badStage.Get(current.Address()).(*catalog.Procedure)
			if _, err := routine.ValidateRoutineDescriptor(auth.Catalog, auth.Roles, bad); err == nil {
				t.Fatal("zero/foreign staged owner provenance accepted")
			}
			if _, err := e.ValidateCatalogStage(context.Background(), badStage); err == nil {
				t.Fatal("zero/foreign owner publication accepted")
			}
			e.DiscardCatalogStage(badStage)
		}
		if !reflect.DeepEqual(binder.Dependencies, original) || captured.Owner == target {
			t.Fatal("owner probes mutated original authority")
		}
	}
}

// ACL-only COW keeps the definition revision. The same original graph and
// complete ObjectRef remain admissible, but permissions come from each fresh
// authorization view, never from the borrowed descriptor's old ACL.
func TestJSONBRecordRoutineACLCOW(t *testing.T) {
	e, op, scope := jsonbRecordRoutineUnitFixture(t)
	readerOp, readerDone := enginetest.RoleOperation(t, e, "jsonb_authority_reader")
	defer readerDone()
	reader := e.RoleStore.Published.Root.Read(authorization.PrincipalRef{}).LookupRef("jsonb_authority_reader")
	for _, expression := range []string{
		"jsonb_populate_record(NULL::strict_null_rows,NULL::jsonb)",
		"jsonb_populate_recordset(NULL::strict_null_rows,NULL::jsonb)",
		"jsonb_to_record(NULL::jsonb)",
		"jsonb_to_recordset(NULL::jsonb)",
		"jsonb_populate_record_valid(NULL::strict_null_rows,NULL::jsonb)",
	} {
		node, binder, evaluation := strictNullUnitBind(t, e, op, scope, expression)
		captured, err := routine.ExpressionRoutineDescriptor(node)
		if err != nil {
			t.Fatal(err)
		}
		original := append([]catalog.ExpressionDependency(nil), binder.Dependencies...)
		var ref ids.ObjectRef
		for _, dependency := range original {
			if dependency.Ref.Address == captured.Address() {
				ref = dependency.Ref
			}
		}
		retained := evaluation
		retained.RoutineAuthority = eMustJSONBRoutineAuthority(t, e, readerOp)
		if err := exec.AdmitRoutineCall(&retained, node, false, false); err != nil {
			t.Fatal("original PUBLIC-default authority", err)
		}
		for _, allowed := range []bool{false, true, false} {
			acl := authorization.ACLValue{Explicit: true}
			if allowed {
				acl.Entries = []authorization.ACLEntry{
					objectACLUnitEntry(captured.Owner, reader, authorization.ExecutePrivilege, 0),
				}
			}
			if err := enginetest.SetObjectACL(e, context.Background(), ref, acl); err != nil {
				t.Fatal(err)
			}
			current := e.CatalogRead().MustProcedure(ref.Address)
			auth := eMustJSONBRoutineAuthority(t, e, readerOp)
			if current == captured || current.Revision() != captured.Revision() {
				t.Fatal("ACL COW changed original definition identity")
			}
			if got, err := routine.ValidateRoutineDescriptor(auth.Catalog, auth.Roles, captured); err != nil || got != current {
				t.Fatal("ACL COW declaration compatibility", err)
			}
			probe := evaluation
			probe.RoutineAuthority = auth
			err := exec.AdmitRoutineCall(&probe, node, false, false)
			if (err == nil) != allowed {
				t.Fatal("current ACL not used by original graph", allowed, err)
			}
			if err := exec.AdmitRoutineCall(&retained, node, false, false); err != nil {
				t.Fatal("COW mutated original authority snapshot", err)
			}
		}
		if !reflect.DeepEqual(binder.Dependencies, original) {
			t.Fatal("ACL COW changed original manifest")
		}
		if selected, err := routine.ExpressionRoutineDescriptor(node); err != nil || selected != captured {
			t.Fatal("ACL COW replaced original carrier", err)
		}
	}
}

func roleAttributeCreate(t *testing.T, e *core.Engine, op *session.Operation, name string, login bool, o parser.RoleOptions) authorization.RoleDescriptor {
	t.Helper()
	roleAttributeApply(t, e, op, &parser.CreateRole{Name: parser.Identifier{Text: name}, DefaultLogin: login, Options: o})
	d, ok := e.Roles().Lookup(name)
	if !ok {
		t.Fatal("missing role", name)
	}
	return d
}

func ownershipUnitPublish(t *testing.T, e *core.Engine, stage *core.CatalogStage) {
	t.Helper()
	p, err := e.ValidateCatalogStage(context.Background(), stage)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = enginetest.PublishCatalog(e, p, core.PublishToken{Epoch: stage.Base.Epoch()}); err != nil {
		t.Fatal(err)
	}
}

func objectACLUnitEntry(source, target authorization.PrincipalRef, use, options authorization.Privileges) authorization.ACLEntry {
	return authorization.ACLEntry{Grantor: source, Grantee: authorization.ACLGrantee{Role: target}, Privileges: use, GrantOptions: options}
}

func roleAttributeApply(t *testing.T, e *core.Engine, op *session.Operation, s parser.Statement) {
	t.Helper()
	r, err := e.Execute(op, s, 0, nil)
	if err != nil || r.Count != 0 || r.Rows != nil {
		t.Fatalf("attribute utility: result=%#v error=%v", r, err)
	}
}
