package core_test

import (
	"context"
	"reflect"
	"slices"
	"testing"

	"stuntgres/internal/engine"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/core"
	"stuntgres/internal/engine/enginetest"
	"stuntgres/internal/engine/exec"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/engine/routine"
	"stuntgres/internal/engine/stored"
	"stuntgres/internal/engine/view"
	"stuntgres/internal/sqltype"
)

// These are actual current cursor owners, not observations after copyIO detach.
func TestJoinAssociationAuthenticOwners(t *testing.T) {
	for _, mode := range []string{"inactive", "active", "stored_recipe"} {
		t.Run(mode, func(t *testing.T) {
			e := engine.New()
			if mode == "active" {
				e = sepgsqlInitializationEngine(t)
			}
			s := enginetest.StartSession(t, e, nil)
			query := "SELECT 1+2,n0.oid FROM pg_namespace n0,pg_namespace n1,pg_namespace n2 WHERE n0.oid=n2.oid AND n1.oid=n2.oid AND n1.nspname='pg_catalog'"
			if mode == "stored_recipe" {
				enginetest.SessionSQL(t, s, "CREATE VIEW association_recipe AS "+query)
				query = "SELECT * FROM association_recipe"
			}
			enginetest.SessionSQL(t, s, "BEGIN")
			defer enginetest.SessionSQL(t, s, "ROLLBACK")
			cycle := s.NewProtocolCycle()
			command := func(work func(*core.StatementScope) error) {
				enginetest.PreparedFoldProtocolCommand(t, e, s, cycle, work)
			}
			command(func(scope *core.StatementScope) error {
				_, err := scope.ParseProtocol("association_owner", query, nil)
				return err
			})
			command(func(scope *core.StatementScope) error {
				_, err := scope.BindProtocolPortal("association_owner", "association_owner", &enginetest.ProtocolReader{Data: []byte{0, 0, 0, 0, 0, 0}})
				return err
			})
			binding := core.PayloadOf(s).PreparedSQL.Binding("association_owner")
			if binding == nil || binding.Resource == nil || binding.Resource.Root == nil || binding.Folds == nil {
				t.Fatal("missing genuine accepted owner")
			}
			t.Cleanup(func() {
				if err := binding.Close(context.Background()); err != nil {
					t.Error(err)
				}
			})
			definition := core.PayloadOf(s).PreparedSQL.Lookup("association_owner")
			owner := definition.Description.Folds
			accepted := owner.Current()
			root, child := binding.Resource.Root, binding.Resource.Root.Child
			portal := binding.Resource.Closer.(*core.ProtocolPortal)
			cursor := core.PortalProducer(portal)
			state := core.CursorExecutionState(cursor)
			ctx, observed := exec.Observe(context.Background(), false)
			observed.Register(root)
			op, _, err := s.AcquireCommand(ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer op.Done()
			scope, err := e.StartProtocolCommand(op, cycle)
			if err != nil {
				t.Fatal(err)
			}
			defer func() {
				if err := scope.Finish(nil); err != nil {
					t.Error(err)
				}
			}()
			core.ScopeEnterProtocolProducer(scope, cursor)
			attached := true
			defer func() {
				if attached {
					core.ScopeLeaveProtocolProducer(scope, cursor)
				}
			}()
			before := scope.MarkSepgsqlObservations()
			if err := core.ScopeAuthorizeSQLCursor(scope, cursor); err != nil {
				t.Fatal(err)
			}
			header := state.Source.Authority
			if state.Source.LiveHost() != core.HostOf(scope) ||
				header.Host != core.HostOf(scope) ||
				state.RoutineInitialization != header.RoutineInitialization ||
				header.RoutineCatalog.CatalogOwner() == nil ||
				state.RoutineInitialization.Active() != (mode == "active") {
				t.Fatal("fixture lacks exact genuine current carrier")
			}
			recipeReferences := func() []uintptr {
				var references []uintptr
				plan.VisitExecutableQuery(state.Source.Nested.Root, func(plan.Node) {}, func(node expr.Expr) {
					plan.WalkExpression(node, func(leaf expr.Expr) {
						identity := uintptr(0)
						if reference := expr.InfoOf(leaf).RoutineRecipeReference; reference != nil {
							identity = reflect.ValueOf(reference).Pointer()
						}
						references = append(references, identity)
					})
				})
				return references
			}
			nestedRoot, originalReferences := state.Source.Nested.Root, recipeReferences()
			if err := core.CursorOpenProducer(cursor, scope); err != nil {
				t.Fatal(err)
			}
			stage := core.CursorQueryStage(cursor)
			if stage == nil ||
				stage.Evaluation.Query.Source != state.Source ||
				stage.Evaluation.LiveHost() != core.HostOf(scope) ||
				stage.Evaluation.Catalog != header.RoutineCatalog ||
				stage.Evaluation.RoutineInitialization != header.RoutineInitialization {
				t.Fatal("normal opening lost the current host")
			}
			if mode == "stored_recipe" {
				found := false
				var visit func(*exec.Source)
				visit = func(source *exec.Source) {
					if source == nil {
						return
					}
					if source.Nested.Root != nil &&
						source.Nested.Inputs != nil &&
						source.Nested.Inputs.Manifest.Recipe != nil &&
						len(source.Nested.Inputs.Manifest.Checks) != 0 {
						definition := stored.ViewOf(source.Nested.Inputs.Manifest.Recipe)
						found = definition != nil &&
							source.Ref.Address == source.Nested.Inputs.Manifest.Recipe.Address() &&
							source.Ref.Domain() == header.RoutineCatalog.Domain() &&
							reflect.DeepEqual(source.Nested.Inputs.Manifest.Checks, definition.Dependencies()) &&
							reflect.ValueOf(source.Nested.Inputs.Manifest.Checks).Pointer() == reflect.ValueOf(definition.Dependencies()).Pointer()
					}
					visit(source.Nested.Inputs)
					for _, nested := range source.Sources {
						if nested != source {
							visit(nested)
						}
					}
				}
				visit(state.Source)
				if !found {
					t.Fatal("stored owner lacks its genuine source consumer and exact manifest backing")
				}
			}
			if err := stage.Drain(op.Context()); err != nil {
				t.Fatal(err)
			}
			if state.Source.Nested.Root != nestedRoot || !reflect.DeepEqual(originalReferences, recipeReferences()) {
				t.Fatal("normal opening changed original nested recipe references")
			}
			mapped := 0
			records := reflect.ValueOf(observed).Elem().FieldByName("records").MapRange()
			for records.Next() {
				node := records.Key().Elem()
				if node.Type() == reflect.TypeOf((*plan.JoinNode)(nil)) && node.Elem().FieldByName("OutputSlots").Len() != 0 {
					mapped++
				}
			}
			wantMapped := 0
			if mode == "inactive" {
				wantMapped = 1
			}
			if mapped != wantMapped {
				t.Fatal("actual normal owner association", mode, mapped)
			}
			if mode == "active" && scope.MarkSepgsqlObservations() == before {
				t.Fatal("active real owner lacks completed routine initialization")
			}
			core.ScopeLeaveProtocolProducer(scope, cursor)
			attached = false
			if state.Source.LiveHost() != nil ||
				state.RoutineInitialization != (exec.RoutineInitialization{}) ||
				header.RoutineInitialization != (exec.RoutineInitialization{}) ||
				header.RoutineCatalog != (catalog.Read{}) ||
				!reflect.ValueOf(state).Elem().FieldByName("routineSource").IsZero() {
				t.Fatal("genuine leave retained a live host, catalog or initialized borrow")
			}
			if err := binding.Close(op.Context()); err != nil {
				t.Fatal(err)
			}
			current := owner.Current()
			if binding.Folds != nil ||
				definition.Description.Folds != owner ||
				current.Generation != accepted.Generation ||
				reflect.ValueOf(current.Entries).Pointer() != reflect.ValueOf(accepted.Entries).Pointer() ||
				root.Child != child {
				t.Fatal("normal owner observation changed accepted backing/generation")
			}
		})
	}
}

// SQL supplies real stored and executable owners; public write outcomes belong
// to the paired reference scenario. Nested/write barriers, not an isolated
// associationCall conjunct, keep this genuine stamped occurrence nonassociated.
func TestJoinAssociationAuthenticExpressionRecipe(t *testing.T) {
	e := engine.New()
	s := enginetest.StartSession(t, e, nil)
	for _, sql := range []string{
		"CREATE TABLE association_recipe_base(id integer PRIMARY KEY,payload integer)",
		"INSERT INTO association_recipe_base VALUES(1,0)",
		"CREATE VIEW association_recipe_write AS SELECT id,payload,(SELECT n0.oid=n2.oid FROM pg_catalog.pg_namespace n0,pg_catalog.pg_namespace n1,pg_catalog.pg_namespace n2 WHERE n0.oid=n2.oid AND n1.oid=n2.oid AND n1.nspname='pg_catalog') AS proof FROM association_recipe_base",
	} {
		enginetest.SessionSQL(t, s, sql)
	}
	read := e.CatalogRead()
	ref := enginetest.CatalogRef(t, e, read, "association_recipe_write")
	recipe := read.MustRelation(ref.Address)
	definition := stored.ViewOf(recipe)
	if definition == nil || definition.Query() == nil || len(definition.Dependencies()) == 0 {
		t.Fatal("missing genuine stored definition and manifest")
	}
	graph := definition.Query()
	storedProject := graph.Root.(*plan.ProjectNode)
	storedSubquery := storedProject.Expressions[2].(plan.SubqueryExpr)
	storedComparison := storedSubquery.QueryPlan.Root.(*plan.ProjectNode).Expressions[0].(plan.ComparisonExpr)
	procedure, err := routine.ExpressionRoutineDescriptor(storedComparison)
	if err != nil || procedure == nil {
		t.Fatal("stored equality lacks its selected declaration", err)
	}
	currentProcedure, err := routine.ValidateStoredRoutineDescriptor(read, procedure)
	if err != nil || currentProcedure != procedure {
		t.Fatal("stored equality lacks its original current owned declaration", err)
	}
	procedureRef := read.CatalogOwner().Domain.Ref(read.Epoch(), procedure.Address())
	// Expected metadata comes from the original stored occurrence; only the
	// genuine lowering's defining-recipe stamp changes, never the actual Info.
	wantInfo := storedComparison.Info
	wantLeft, wantRight := expr.InfoOf(storedComparison.Left), expr.InfoOf(storedComparison.Right)
	wantInfo.RoutineRecipeReference = recipe
	wantLeft.RoutineRecipeReference, wantRight.RoutineRecipeReference = recipe, recipe
	namespaceRef := enginetest.RoleTableRef(t, e, "pg_catalog.pg_namespace")
	namespace := read.MustRelation(namespaceRef.Address)
	oidSlot, hasOID := namespace.Index["oid"]
	if !hasOID || oidSlot < 0 || oidSlot >= len(namespace.Columns) || oidSlot >= len(namespace.Attributes) {
		t.Fatal("canonical namespace lacks its oid attribute metadata")
	}
	oidColumn := namespace.Columns[oidSlot]
	// Copy the complete original relation ref; only the independently selected
	// stable attribute changes. A dense slot or an observed SubID is not identity.
	oidRef := namespaceRef
	oidRef.Address.SubID = namespace.Attributes[oidSlot]
	if namespaceRef != read.CatalogOwner().Domain.Ref(read.Epoch(), namespace.Address()) ||
		oidRef.Address.SubID <= 0 || oidColumn.Name != "oid" || oidColumn.Usage.Type.ID() != sqltype.Oid ||
		oidColumn.OriginTable != uint32(namespaceRef.Address.ObjectID) || oidColumn.OriginAttribute != int16(oidRef.Address.SubID) {
		t.Fatal("canonical namespace oid metadata lacks its full scoped attribute identity")
	}
	if err := enginetest.ValidateObjectRef(e, read, namespaceRef); err != nil {
		t.Fatal(err)
	}
	if err := enginetest.ValidateObjectRef(e, read, oidRef); err != nil {
		t.Fatal(err)
	}
	storedLeft, storedLeftOK := storedComparison.Left.(plan.ColumnExpr)
	storedRight, storedRightOK := storedComparison.Right.(plan.ColumnExpr)
	if !storedLeftOK || !storedRightOK {
		t.Fatal("stored equality lacks its genuine ordinary columns")
	}
	wantColumns := []plan.ColumnExpr{storedLeft, storedRight}
	for i, offset := range []int{0, 2 * len(namespace.Columns)} {
		column := &wantColumns[i]
		if column.Origin != oidRef || column.Usage != oidColumn.Usage || column.Scope != 1 ||
			column.Frame != storedSubquery.QueryPlan.Root.(*plan.ProjectNode).Frame || column.Slot != offset+oidSlot ||
			column.Virtual != nil || column.VirtualOwner != nil || column.VirtualAttribute != 0 ||
			column.RowStart != 0 || column.RowWidth != 0 || column.QueryOccurrence != 0 || column.MergeSource {
			t.Fatal("stored ordinary oid read lacks its canonical attribute and lexical source coordinates")
		}
		// QueryColumnAt annotates virtual reads only. Plain reads use the
		// lexical frame and concatenated slot, not an alias occurrence token.
		column.RoutineRecipeReference = recipe
	}
	manifest := slices.Clone(definition.Dependencies())
	manifestBacking := &definition.Dependencies()[0]
	leaves := slices.Clone(definition.Sources())
	leafBacking := &definition.Sources()[0]
	revision := definition.DefinitionRevision()
	pointer := func(value any) uintptr {
		if value == nil {
			return 0
		}
		return reflect.ValueOf(value).Pointer()
	}
	leafFacts := func() []any {
		var facts []any
		for _, leaf := range definition.Sources() {
			facts = append(facts, leaf.Ref, leaf.Mark, pointer(leaf.Attributes), slices.Clone(leaf.Attributes),
				pointer(leaf.Reads), slices.Clone(leaf.Reads), pointer(leaf.SystemColumns), slices.Clone(leaf.SystemColumns))
		}
		return facts
	}
	sourceFacts := leafFacts()
	// Snapshot values separately from borrowed graph pointers and slice backing.
	// No replacement graph, binding, source, initialization or authority is made.
	graphFacts := func(root plan.Node) []any {
		var facts []any
		plan.VisitExecutableQuery(root, func(node plan.Node) {
			left, right := plan.QueryInputs(node)
			facts = append(facts, pointer(node), reflect.ValueOf(node).Elem().Interface(),
				slices.Clone(node.Schema()), pointer(node.Schema()), pointer(left), pointer(right))
			switch node := node.(type) {
			case *plan.ProjectNode:
				facts = append(facts, pointer(node.Expressions), slices.Clone(node.Expressions))
			case *plan.JoinNode:
				facts = append(facts, pointer(node.Merges), slices.Clone(node.Merges),
					pointer(node.OutputSlots), slices.Clone(node.OutputSlots))
			}
		}, func(bound expr.Expr) {
			plan.WalkExpression(bound, func(leaf expr.Expr) {
				info := expr.InfoOf(leaf)
				facts = append(facts, leaf, info, pointer(info.RoutineReference), pointer(info.RoutineRecipeReference))
			})
		})
		return facts
	}
	storedFacts := graphFacts(graph.Root)
	assertStored := func() {
		t.Helper()
		current := e.CatalogRead()
		if current.Domain() != procedureRef.Domain() || current.Epoch() != procedureRef.Epoch ||
			current.Get(procedureRef.Address) != procedure || current.MustRelation(ref.Address) != recipe || stored.ViewOf(recipe) != definition ||
			current.MustRelation(namespaceRef.Address) != namespace || namespace.Index["oid"] != oidSlot ||
			namespace.Attributes[oidSlot] != oidRef.Address.SubID || namespace.Columns[oidSlot] != oidColumn ||
			definition.Query() != graph || graph.Root != storedProject || definition.DefinitionRevision() != revision ||
			&definition.Dependencies()[0] != manifestBacking || !reflect.DeepEqual(definition.Dependencies(), manifest) ||
			&definition.Sources()[0] != leafBacking || !reflect.DeepEqual(definition.Sources(), leaves) || !reflect.DeepEqual(leafFacts(), sourceFacts) ||
			!reflect.DeepEqual(graphFacts(graph.Root), storedFacts) {
			t.Fatal("lowering/execution changed original stored graph, metadata, provider, manifest or backing")
		}
	}
	ctx, observed := exec.Observe(context.Background(), false)
	op, err := s.Acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer op.Done()
	statement := enginetest.Statement(t, "UPDATE association_recipe_write SET payload=payload+1 WHERE id=1 RETURNING id,payload,proof")
	scope, err := e.StartStatement(op)
	if err != nil {
		t.Fatal(err)
	}
	scopeFinished := false
	defer func() {
		if !scopeFinished {
			if err := scope.Finish(nil); err != nil {
				t.Error(err)
			}
		}
	}()
	if err := scope.Gate(statement); err != nil {
		t.Fatal(err)
	}
	// Use the real admitted statement's locked literal-input boundary, exactly
	// as the composed initialization owner does; Describe invokes BindViewWrite.
	scope.Input.LockedDomainInput, scope.Input.DomainChecks = scope, scope
	e.Mu.Lock()
	auth, err := e.AuthorizationLocked(op)
	if err != nil {
		e.Mu.Unlock()
		t.Fatal(err)
	}
	binding, err := core.Describe(op.Context(), e.AnalysisHost(op), statement, auth, ref, scope.Input, nil, nil)
	e.Mu.Unlock()
	err = scope.Finish(err)
	scopeFinished = true
	if err != nil {
		t.Fatal(err)
	}
	write := view.ViewWriteOf(binding.ViewWrite)
	if write == nil || write.Logical.Relation != recipe || binding.Update == nil || binding.Returning == nil || !binding.SubqueryDemand {
		t.Fatal("real binding did not automatically lower the current writable view")
	}
	lowered := binding.Returning.Expressions[2].(plan.SubqueryExpr)
	project := lowered.QueryPlan.Root.(*plan.ProjectNode)
	comparison := project.Expressions[0].(plan.ComparisonExpr)
	selected, selectionErr := routine.ExpressionRoutineDescriptor(comparison)
	left, leftOK := comparison.Left.(plan.ColumnExpr)
	right, rightOK := comparison.Right.(plan.ColumnExpr)
	if selectionErr != nil || selected != procedure || comparison.Info != wantInfo ||
		comparison.RoutineRecipeReference != recipe || comparison.RoutineReference != storedComparison.RoutineReference ||
		comparison.RoutineRef != storedComparison.RoutineRef || comparison.Operator != "=" ||
		comparison.Namespace != storedComparison.Namespace || comparison.Named != storedComparison.Named ||
		comparison.Predicate != storedComparison.Predicate || project == storedSubquery.QueryPlan.Root ||
		pointer(project.Expressions) == pointer(storedSubquery.QueryPlan.Root.(*plan.ProjectNode).Expressions) ||
		comparison.Occurrence == 0 || comparison.Source == (expr.FoldSourceOccurrence{}) ||
		comparison.Occurrence != storedComparison.Occurrence || comparison.Source != storedComparison.Source ||
		!leftOK || !rightOK || left.Info != wantLeft || right.Info != wantRight ||
		left.Origin != oidRef || right.Origin != oidRef ||
		!reflect.DeepEqual(left, wantColumns[0]) || !reflect.DeepEqual(right, wantColumns[1]) ||
		left.Usage.Type.ID() != sqltype.Oid || right.Usage.Type != left.Usage.Type || !comparison.Predicate.EqualityFor(left.Usage) {
		t.Fatal("lowered demanded equality lost its actual defining recipe, provider or stored occurrence")
	}
	foundManifest := false
	for _, dependency := range manifest {
		if dependency.Ref == procedureRef && dependency.Revision == procedure.Revision() && dependency.Purpose == catalog.DefinitionDependency {
			foundManifest = true
		}
	}
	aliases := map[string]int{}
	plan.VisitExecutableQuery(project, func(node plan.Node) {
		if source, ok := node.(*plan.SourceNode); ok {
			if source.Occurrence < 0 || source.Occurrence >= len(binding.QuerySources) || source.Ref != namespaceRef ||
				binding.QuerySources[source.Occurrence].Relation != namespace || binding.QuerySources[source.Occurrence].Ref != source.Ref ||
				!reflect.DeepEqual(source.Schema(), namespace.Columns) {
				t.Fatal("grafted nested source lost its actual captured namespace occurrence")
			}
			if _, duplicate := aliases[source.RangeName]; duplicate {
				t.Fatal("duplicate nested source alias")
			}
			aliases[source.RangeName] = source.Occurrence
		}
	}, func(expr.Expr) {})
	_, hasN0 := aliases["n0"]
	_, hasN1 := aliases["n1"]
	_, hasN2 := aliases["n2"]
	if !foundManifest || len(aliases) != 3 || !hasN0 || !hasN1 || !hasN2 ||
		aliases["n0"] == aliases["n1"] || aliases["n0"] == aliases["n2"] || aliases["n1"] == aliases["n2"] ||
		left.Frame != project.Frame || right.Frame != project.Frame {
		t.Fatal("genuine equality lacks original manifest or triple-namespace source association")
	}
	// Plain-column slots name the concatenated frame, so prove the alias
	// windows from this actual scalar's join edges rather than an absent token.
	scalarFilter := project.Child.(*plan.FilterNode)
	scalarOuter := scalarFilter.Child.(*plan.JoinNode)
	scalarInner := scalarOuter.Left.(*plan.JoinNode)
	sourceOrder := []*plan.SourceNode{scalarInner.Left.(*plan.SourceNode), scalarInner.Right.(*plan.SourceNode), scalarOuter.Right.(*plan.SourceNode)}
	for i, alias := range []string{"n0", "n1", "n2"} {
		if sourceOrder[i].RangeName != alias || sourceOrder[i].Occurrence != aliases[alias] {
			t.Fatal("lowered scalar column window lost its actual namespace alias")
		}
	}
	assertStored()
	describedFacts := graphFacts(project)
	returning, returningBacking := slices.Clone(binding.Returning.Expressions), &binding.Returning.Expressions[0]
	dependencies, dependencyBacking := slices.Clone(binding.Dependencies), pointer(binding.Dependencies)
	captures, captureBacking := slices.Clone(binding.QuerySources), pointer(binding.QuerySources)
	assertDescribed := func() {
		t.Helper()
		if lowered.QueryPlan.Root != project || !reflect.DeepEqual(graphFacts(project), describedFacts) ||
			&binding.Returning.Expressions[0] != returningBacking || !reflect.DeepEqual(binding.Returning.Expressions, returning) ||
			pointer(binding.Dependencies) != dependencyBacking || !reflect.DeepEqual(binding.Dependencies, dependencies) ||
			pointer(binding.QuerySources) != captureBacking || !reflect.DeepEqual(binding.QuerySources, captures) {
			t.Fatal("ordinary execution changed separately retained lowered graph/metadata/backing")
		}
	}
	// Execute normally. This rebinds; the separately described graph above is
	// not asserted to be the execution graph or substituted into that operation.
	result, err := enginetest.ExecuteFrame(e, op, statement, nil)
	if result.Rows != nil {
		defer result.Rows.Close()
	}
	if err != nil {
		t.Fatal(err)
	}
	// Existing observation owns actual opened node keys. Read exported plan
	// fields from those keys, using the owner's read-only reflection convention;
	// do not expose a private context, authority or a new inspection API.
	var executedIdentities []uintptr
	assertExecuted := func() {
		t.Helper()
		var executed reflect.Value
		sources := map[string]reflect.Value{}
		joins := map[uintptr]reflect.Value{}
		records := reflect.ValueOf(observed).Elem().FieldByName("records").MapRange()
		for records.Next() {
			node := records.Key().Elem()
			if node.Type() == reflect.TypeOf((*plan.JoinNode)(nil)) {
				if !node.Elem().FieldByName("OutputSlots").IsNil() {
					t.Fatal("nested/write owner acquired associated output slots")
				}
				joins[node.Pointer()] = node
			}
			demanded := false
			for i := 0; i < records.Value().Len(); i++ {
				if records.Value().Index(i).Elem().FieldByName("rows").Int() > 0 {
					demanded = true
				}
			}
			if !demanded {
				continue
			}
			if node.Type() == reflect.TypeOf((*plan.SourceNode)(nil)) && node.Elem().FieldByName("Ref").Equal(reflect.ValueOf(namespaceRef)) {
				schema := node.Elem().FieldByName("QuerySchema")
				if schema.Len() != len(namespace.Columns) {
					t.Fatal("executed namespace source lost its canonical physical width")
				}
				for i, column := range namespace.Columns {
					if !schema.Index(i).Equal(reflect.ValueOf(column)) {
						t.Fatal("executed namespace source lost its canonical column metadata")
					}
				}
				sources[node.Elem().FieldByName("RangeName").String()] = node
			}
			if node.Type() != reflect.TypeOf((*plan.ProjectNode)(nil)) {
				continue
			}
			expressions := node.Elem().FieldByName("Expressions")
			if expressions.Len() == 1 && expressions.Index(0).Elem().Type() == reflect.TypeOf(plan.ComparisonExpr{}) {
				if executed.IsValid() {
					t.Fatal("multiple demanded scalar equality projections")
				}
				executed = node
			}
		}
		if !executed.IsValid() || len(sources) != 3 || !sources["n0"].IsValid() || !sources["n1"].IsValid() || !sources["n2"].IsValid() {
			t.Fatal("ordinary execution did not demand the actual triple-namespace scalar query")
		}
		actual := executed.Elem().FieldByName("Expressions").Index(0).Elem()
		if executed.Pointer() == pointer(project) || executed.Pointer() == pointer(storedSubquery.QueryPlan.Root) ||
			executed.Elem().FieldByName("Expressions").Pointer() == pointer(project.Expressions) ||
			executed.Elem().FieldByName("Expressions").Pointer() == pointer(storedSubquery.QueryPlan.Root.(*plan.ProjectNode).Expressions) {
			t.Fatal("ordinary execution borrowed a stored or separately described graph")
		}
		info := actual.FieldByName("Info")
		stamp, selected := info.FieldByName("RoutineRecipeReference"), info.FieldByName("RoutineReference")
		if stamp.IsNil() || stamp.Elem().Type() != reflect.TypeOf(recipe) || stamp.Elem().Pointer() != pointer(recipe) ||
			selected.IsNil() || selected.Elem().Type() != reflect.TypeOf(procedure) || selected.Elem().Pointer() != pointer(procedure) ||
			!info.Equal(reflect.ValueOf(wantInfo)) ||
			!actual.FieldByName("RoutineRef").Equal(reflect.ValueOf(storedComparison.RoutineRef)) || actual.FieldByName("Operator").String() != "=" ||
			actual.FieldByName("Namespace").String() != storedComparison.Namespace || actual.FieldByName("Named").Bool() != storedComparison.Named ||
			!actual.FieldByName("Predicate").Equal(reflect.ValueOf(storedComparison.Predicate)) ||
			info.FieldByName("Occurrence").Uint() != uint64(storedComparison.Occurrence) || !info.FieldByName("Source").Equal(reflect.ValueOf(storedComparison.Source)) {
			t.Fatal("actually executed equality lost genuine recipe/provider/stored occurrence identity")
		}
		for _, operand := range []struct {
			field, alias string
			expected     plan.ColumnExpr
		}{
			{"Left", "n0", wantColumns[0]},
			{"Right", "n2", wantColumns[1]},
		} {
			column := actual.FieldByName(operand.field).Elem()
			if column.Type() != reflect.TypeOf(plan.ColumnExpr{}) || !column.FieldByName("Origin").Equal(reflect.ValueOf(oidRef)) ||
				!column.Equal(reflect.ValueOf(operand.expected)) ||
				column.FieldByName("Frame").Uint() != executed.Elem().FieldByName("Frame").Uint() {
				t.Fatal("executed equality lost its actual nested source association")
			}
			if !column.FieldByName("Usage").Equal(sources[operand.alias].Elem().FieldByName("QuerySchema").Index(oidSlot).FieldByName("Usage")) {
				t.Fatal("executed equality lost its actual nested source association")
			}
		}
		filter := executed.Elem().FieldByName("Child").Elem()
		if filter.Type() != reflect.TypeOf((*plan.FilterNode)(nil)) {
			t.Fatal("demanded scalar lost its original filtered join shape")
		}
		outer := filter.Elem().FieldByName("Child").Elem()
		if outer.Type() != reflect.TypeOf((*plan.JoinNode)(nil)) || !joins[outer.Pointer()].IsValid() {
			t.Fatal("demanded scalar did not open its actual outer join")
		}
		inner := outer.Elem().FieldByName("Left").Elem()
		if inner.Type() != reflect.TypeOf((*plan.JoinNode)(nil)) || !joins[inner.Pointer()].IsValid() ||
			outer.Elem().FieldByName("Right").Elem().Pointer() != sources["n2"].Pointer() ||
			inner.Elem().FieldByName("Left").Elem().Pointer() != sources["n0"].Pointer() ||
			inner.Elem().FieldByName("Right").Elem().Pointer() != sources["n1"].Pointer() {
			t.Fatal("observed scalar graph did not retain all three genuine joined source identities")
		}
		identities := []uintptr{executed.Pointer(), executed.Elem().FieldByName("Expressions").Pointer(),
			filter.Pointer(), outer.Pointer(), inner.Pointer(), sources["n0"].Pointer(), sources["n1"].Pointer(), sources["n2"].Pointer()}
		if executedIdentities == nil {
			executedIdentities = identities
		} else if !slices.Equal(identities, executedIdentities) {
			t.Fatal("result/operation cleanup changed actual executed node or expression backing identities")
		}
	}
	assertExecuted()
	assertStored()
	assertDescribed()
	if result.Rows != nil {
		if err := result.Rows.Close(); err != nil {
			t.Fatal(err)
		}
	}
	op.Done()
	assertExecuted()
	assertStored()
	assertDescribed()
}
