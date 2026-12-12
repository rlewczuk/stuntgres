package enginetests_test

import (
	"context"
	"database/sql/driver"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"

	"stuntgres/internal/engine"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/core"
	"stuntgres/internal/engine/enginetest"
	"stuntgres/internal/engine/exec"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/fdw"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/lock"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqltype"
)

type associationForeignProvider struct{ begins int }

func (*associationForeignProvider) GetForeignRelSize(context.Context, catalog.ForeignRequest) (catalog.ForeignRelSize, error) {
	return catalog.ForeignRelSize{Rows: 1}, nil
}
func (*associationForeignProvider) GetForeignPaths(context.Context, catalog.ForeignRequest, catalog.ForeignRelSize) ([]catalog.ForeignPath, error) {
	return []catalog.ForeignPath{{TotalCost: 1, Attributes: []int32{1}}}, nil
}
func (*associationForeignProvider) GetForeignPlan(_ context.Context, _ catalog.ForeignRequest, path catalog.ForeignPath) (catalog.ForeignPlan, error) {
	return catalog.ForeignPlan{Attributes: path.Attributes}, nil
}
func (p *associationForeignProvider) BeginForeignScan(context.Context, catalog.ForeignRequest, catalog.ForeignPlan) (catalog.ForeignScan, error) {
	p.begins++
	return &associationForeignScan{}, nil
}

type associationForeignScan struct{ emitted bool }

func (s *associationForeignScan) IterateForeignScan(context.Context) (catalog.ForeignRow, bool, error) {
	if s.emitted {
		return nil, false, nil
	}
	s.emitted = true
	return catalog.ForeignRow{int64(ids.PGCatalogNamespaceOID)}, true, nil
}
func (s *associationForeignScan) ReScanForeignScan(context.Context, catalog.ForeignScanParameters) error {
	s.emitted = false
	return nil
}
func (s *associationForeignScan) EndForeignScan(context.Context) error {
	s.emitted = true
	return nil
}

func TestJoinAssociationExecution(t *testing.T) {
	e := engine.New()
	integer, _ := e.CatalogRead().LookupType(sqltype.Int4)
	text, _ := e.CatalogRead().LookupType(sqltype.Text)
	boolean, _ := e.CatalogRead().LookupType(sqltype.Bool)
	column := func(slot int) expr.Expr {
		return plan.ColumnExpr{Info: expr.Info{Usage: integer.Usage()}, Scope: 1, Frame: 1, Slot: slot}
	}
	equal := func(a, b int) expr.Expr {
		predicate, err := sqltype.BindComparisonPredicate(sqltype.CompareEqual, integer, integer, boolean, sqltype.CollationRef{}, false)
		if err != nil {
			t.Fatal(err)
		}
		return plan.ComparisonExpr{Info: expr.Info{Usage: boolean.Usage()}, Operator: "=", Left: column(a), Right: column(b), Predicate: predicate}
	}
	for run := range 8 {
		bridges := run % 4
		inputs := [][][]any{
			{{1, "a"}, {1, "a"}, {2, "b"}, {nil, "null"}, {3, "missing"}},
			{{1, "x"}, {1, "x"}, {2, nil}, {nil, "null"}},
			{{10, "keep", "p"}, {20, "drop", "q"}},
			{{10, "u"}, {20, "v"}},
			{{nil, 10}},
			{{1}, {2}, {nil}},
		}
		for range bridges {
			inputs[4] = append(inputs[4], []any{1, 10})
		}
		inputs[4] = append(inputs[4], []any{2, 20})
		types := [][]*sqltype.Descriptor{{integer, text}, {integer, text}, {integer, text, text}, {integer, text}, {integer, integer}, {integer}}
		source := &exec.Source{}
		leaves := make([]*plan.SourceNode, len(inputs))
		for i, rows := range inputs {
			schema := make(plan.QuerySchema, len(types[i]))
			for j, typ := range types[i] {
				schema[j].Usage = typ.Usage()
			}
			leaves[i] = &plan.SourceNode{QuerySchema: schema, Occurrence: i}
			capture := &exec.Source{Kind: exec.SourceAnonymous, Flat: exec.FlatRows{Width: len(schema)}, Identity: exec.SourceIdentity{
				Occurrence: i,
			}, Anonymous: [][]sqltype.Value{}}
			for _, row := range rows {
				values := make([]sqltype.Value, len(row))
				for j, raw := range row {
					switch value := raw.(type) {
					case nil:
						values[j] = sqltype.Null(types[i][j])
					case int:
						values[j], _ = sqltype.Integer(integer, int64(value))
					case string:
						values[j] = sqltype.String(text, value)
					}
				}
				capture.Anonymous = append(capture.Anonymous, values)
			}
			source.Sources = append(source.Sources, capture)
		}
		var tree plan.Node = leaves[2]
		for step, next := range []int{3, 4, 0, 1} {
			width := len(tree.Schema())
			schema := append(append(plan.QuerySchema(nil), tree.Schema()...), leaves[next].Schema()...)
			pairs := [][2]int{{0, 3}, {0, 6}, {5, 7}, {7, 9}}
			tree = &plan.JoinNode{QuerySchema: schema, Kind: parser.JoinInner, Left: tree, Right: leaves[next], LeftWidth: width, RightWidth: len(leaves[next].Schema()), Frame: 1, Predicate: equal(pairs[step][0], pairs[step][1])}
		}
		boundary := tree.(*plan.JoinNode)
		boundary.OutputSlots = []int{7, 8, 9, 10, 0, 1, 2, 3, 4, 5, 6}
		boundary.QuerySchema = nil
		for _, leaf := range leaves[:5] {
			boundary.QuerySchema = append(boundary.QuerySchema, leaf.Schema()...)
		}
		schema := append(append(plan.QuerySchema(nil), tree.Schema()...), leaves[5].Schema()...)
		suffix := &plan.JoinNode{QuerySchema: schema, Kind: parser.JoinInner, Left: tree, Right: leaves[5], LeftWidth: 11, RightWidth: 1, Frame: 1, Predicate: equal(0, 11)}
		state := &exec.State{Source: source, Frame: 1}
		state.Methods.NoHashJoin = run >= 4
		stage, err := exec.OpenJoinNode(context.Background(), state, suffix)
		if err != nil {
			t.Fatal(err)
		}
		if err := stage.Drain(context.Background()); err != nil {
			t.Fatal(err)
		}
		bags := map[int64]int{}
		for i := range stage.Count() {
			row := stage.Source.Row(stage.Index(i))
			id, err := row[0].Integer()
			if err != nil {
				t.Fatal("NULL equality emitted an occurrence", err)
			}
			want := []any{1, "a", 1, "x", 10, "keep", "p", 10, "u", 1, 10, 1}
			if id == 2 {
				want = []any{2, "b", 2, nil, 20, "drop", "q", 20, "v", 2, 20, 2}
			}
			if len(row) != len(want) {
				t.Fatal("physical suffix width", len(row), len(want))
			}
			for j, expected := range want {
				switch value := expected.(type) {
				case nil:
					if !row[j].IsNull() || row[j].Type() != text {
						t.Fatal("typed physical NULL", j, row[j])
					}
				case int:
					got, err := row[j].Integer()
					if err != nil || got != int64(value) {
						t.Fatal(bridges, i, j, got, expected, err)
					}
				case string:
					got, err := row[j].Text()
					if err != nil || got != value {
						t.Fatal(bridges, i, j, got, expected, err)
					}
				}
			}
			bags[id]++
		}
		if bags[1] != bridges*4 || bags[2] != 1 || bags[3] != 0 || stage.Source.Flat.Count != bridges*4+1 {
			t.Fatal(bridges, bags, stage.Source.Flat.Count)
		}
		if !reflect.DeepEqual(boundary.OutputSlots, []int{7, 8, 9, 10, 0, 1, 2, 3, 4, 5, 6}) || boundary.ScanOwner != nil {
			t.Fatal("accepted boundary metadata mutated")
		}
		for range 2 {
			if err := stage.Close(); err != nil {
				t.Fatal(err)
			}
		}
	}
}

type associationCapture struct {
	ordinal, width, count      int
	kind                       uint64
	backing                    uintptr
	exact, bundle, data, empty bool
	alternate                  map[string]bool
}

// All borrowed reflection values die here; callers retain only primitive facts.
func associationCaptures(binding *core.PreparedBinding, leaves map[int]*plan.SourceNode) []associationCapture {
	producer := reflect.ValueOf(binding.Resource.Closer).Elem().FieldByName("producer").Elem()
	root := producer.FieldByName("Source")
	sources := root.Elem().FieldByName("Sources")
	facts := make([]associationCapture, sources.Len())
	for i := range sources.Len() {
		source := sources.Index(i).Elem()
		anonymous := source.FieldByName("Anonymous")
		leaf := leaves[i]
		fact := associationCapture{ordinal: i, kind: source.FieldByName("Kind").Uint(), count: anonymous.Len(), backing: anonymous.Pointer(), empty: !anonymous.IsNil() && anonymous.Len() == 0, alternate: map[string]bool{}}
		fact.bundle = sources.Index(0).Pointer() == root.Pointer() && source.FieldByName("Authority").Pointer() != 0 && source.FieldByName("Authority").Pointer() == root.Elem().FieldByName("Authority").Pointer()
		if leaf != nil {
			fact.width = len(leaf.Schema())
			fact.exact = source.FieldByName("Ref").Equal(reflect.ValueOf(leaf.Ref)) &&
				int(source.FieldByName("Identity").FieldByName("Occurrence").Int()) == leaf.Occurrence &&
				leaf.Occurrence == i && int(source.FieldByName("Planner").FieldByName("Columns").Int()) == fact.width
		}
		fact.data = (fact.kind == uint64(exec.SourceAnonymous) || fact.kind == uint64(exec.SourceMaterialized)) && !anonymous.IsNil() && fact.exact
		if fact.kind == uint64(exec.SourceMaterialized) {
			flat := source.FieldByName("Flat")
			fact.data = fact.data && int(flat.FieldByName("Width").Int()) == fact.width && int(flat.FieldByName("Count").Int()) == anonymous.Len()
		}
		for _, path := range []string{
			"Foreign", "PGSequences", "Input", "Nested.Root", "Nested.Inputs", "Nested.Stage", "Inheritance.Segments",
			"Inheritance.Pruner", "RowSecurity.Program", "RowSecurity.Denied", "Heap.ReadLease", "Heap.PartialMask", "Heap.HashIndexes",
			"Heap.BloomIndexes", "IntarrayGiSTIndexes", "TrigramIndexes", "trigramScan", "LtreeArrayGiSTIndexes", "ltreeArrayGiSTScan", "Locks", "Lineage", "Nested.Inherited", "Manifest.Ref", "Manifest.Recipe", "Manifest.Checks",
			"Identity.Provenance", "Identity.Versions", "Identity.VersionValid", "Join.Left", "Join.Right", "Join.Pairs", "Join.invocationLineage",
			"Identity.PhysicalRefs", "Presence.Slots", "Identity.Occurrences", "Heap.Committed", "Heap.Own", "Heap.Repaired",
			"Heap.Headers", "Identity.RawXmax", "Heap.Visible", "Heap.NeedsBirthFilter", "Flat.Values", "Layout", "Scratch",
			"Inheritance.Ends", "Window.Values", "Window.Indices", "Presence.Count", "Presence.Constant", "Presence.flat",
			"Flat.projectionPending",
		} {
			group, field, nested := strings.Cut(path, ".")
			value := source.FieldByName(group)
			if nested {
				value = value.FieldByName(field)
			}
			fact.alternate[path] = !value.IsZero()
		}
		facts[i] = fact
	}
	return facts
}

func TestJoinAssociationAdmission(t *testing.T) {
	e := engine.New()
	foreign := &associationForeignProvider{}
	definition, err := fdw.ValidateWrapper(fdw.WrapperDefinition{HandlerName: catalog.ForeignFunctionName{Name: "association_foreign_handler"}, Wrapper: foreign})
	if err != nil {
		t.Fatal(err)
	}
	if err := e.InstallForeignDefinitions(nil, []fdw.WrapperDefinition{definition}, nil,
		func(_ context.Context, value driver.Value, usage sqltype.Usage, _ sqltype.InputEnvironment) (sqltype.Value, error) {
			return sqltype.OIDValue(usage.Type, uint32(value.(int64)))
		}, func(_ context.Context, value sqltype.Value, _ sqltype.OutputEnvironment) (driver.Value, error) {
			return enginetest.Export(value), nil
		}); err != nil {
		t.Fatal(err)
	}
	s := enginetest.StartSession(t, e, nil)
	for _, statement := range []string{
		"CREATE FOREIGN DATA WRAPPER association_fdw HANDLER association_foreign_handler",
		"CREATE SERVER association_server FOREIGN DATA WRAPPER association_fdw",
		"CREATE USER MAPPING FOR CURRENT_USER SERVER association_server",
		"CREATE FOREIGN TABLE association_foreign(oid oid) SERVER association_server",
		"CREATE TABLE association_heap(oid oid)",
		"INSERT INTO association_heap SELECT oid FROM pg_namespace WHERE nspname='pg_catalog'",
		"CREATE TABLE association_zero()",
		"INSERT INTO association_zero DEFAULT VALUES",
		"CREATE TABLE association_parent(oid oid)",
		"CREATE TABLE association_child() INHERITS(association_parent)",
		"INSERT INTO association_child SELECT oid FROM pg_namespace WHERE nspname='pg_catalog'",
		"CREATE VIEW association_view AS SELECT oid FROM pg_namespace",
		"CREATE SEQUENCE association_sequence START 11",
		"CREATE TABLE association_rls(oid oid)",
		"INSERT INTO association_rls SELECT oid FROM pg_namespace WHERE nspname='pg_catalog'",
		"ALTER TABLE association_rls ENABLE ROW LEVEL SECURITY",
		"CREATE POLICY association_policy ON association_rls USING(true)",
		"CREATE FUNCTION association_body() RETURNS oid LANGUAGE SQL VOLATILE AS $$SELECT n0.oid FROM pg_namespace n0,pg_namespace n1,pg_namespace n2 WHERE n0.oid=n2.oid AND n1.oid=n2.oid AND n1.nspname='pg_catalog'$$",
		"CREATE ROLE association_reader",
		"GRANT SELECT ON association_rls TO association_reader",
	} {
		enginetest.SessionSQL(t, s, statement)
	}
	enginetest.SessionSQL(t, s, "BEGIN")
	defer enginetest.SessionSQL(t, s, "ROLLBACK")
	ordinary := "pg_namespace n0,pg_namespace n1,pg_namespace n2"
	inner := "SELECT n0.oid FROM " + ordinary + " WHERE n0.oid=n2.oid AND n1.oid=n2.oid AND n1.nspname='pg_catalog'"
	for _, tc := range []struct {
		name, target, from, key, tail, prefix, alternate   string
		associated, empty, captureEmpty, reader, foldEmpty bool
		retained                                           int64
	}{
		{name: "ordinary", target: "n0.oid", from: ordinary, associated: true, retained: 2},
		{name: "reader ordinary", target: "n0.oid", from: ordinary, associated: true, retained: 2, reader: true},
		{name: "whole row", target: "n0", from: ordinary},
		{name: "zero field ROW", target: "ROW()", from: ordinary},
		{name: "zero field whole row", target: "n0", from: "association_zero n0,pg_namespace n1,pg_namespace n2", key: "n2.oid"},
		{name: "whole row ORDER", target: "n0.oid", from: ordinary, tail: " ORDER BY n0"},
		{name: "unknown target", target: "random()", from: ordinary},
		{name: "system column", target: "n0.tableoid", from: ordinary},
		{name: "unsafe ancestor", target: "n0.oid", from: ordinary, tail: " AND n0.oid::bigint+0=n2.oid::bigint"},
		{name: "unmoved WHERE CASE", target: "n0.oid", from: ordinary, tail: " AND CASE WHEN n0.oid=n2.oid THEN n0.oid ELSE n2.oid END=n2.oid"},
		{name: "CASE identity cache", target: "CASE n0.oid WHEN n1.oid THEN current_catalog ELSE current_database() END", from: ordinary, tail: " ORDER BY n0.nspname", associated: true, retained: 2},
		{name: "aggregate", target: "count(*)", from: ordinary, foldEmpty: true},
		{name: "window", target: "row_number() OVER()", from: ordinary},
		{name: "routine invocation", target: "association_body()", from: ordinary},
		{name: "target invocation", target: "generate_series(1,1)", from: ordinary},
		{name: "heap", target: "n0.oid", from: "association_heap n0,pg_namespace n1,pg_namespace n2", alternate: "heap"},
		{name: "hierarchy", target: "n0.oid", from: "association_parent n0,pg_namespace n1,pg_namespace n2", alternate: "Inheritance.Segments"},
		{name: "stored recipe", target: "n0.oid", from: "association_view n0,pg_namespace n1,pg_namespace n2", alternate: "Nested.Root"},
		{name: "RLS", target: "n0.oid", from: "association_rls n0,pg_namespace n1,pg_namespace n2", alternate: "RowSecurity.Program", reader: true},
		{name: "locking", target: "n0.oid", from: "association_heap n0,pg_namespace n1,pg_namespace n2", tail: " FOR UPDATE OF n0", alternate: "Locks"},
		{name: "registered Foreign provider", target: "n0.oid", from: "association_foreign n0,pg_namespace n1,pg_namespace n2", alternate: "Foreign"},
		{name: "sequence capture", target: "n0.last_value", from: "association_sequence n0,pg_namespace n1,pg_namespace n2", key: "n0.last_value::oid"},
		{name: "lazy sequence provider", target: "n0.start_value", from: "pg_sequences n0,pg_namespace n1,pg_namespace n2", key: "n0.start_value::oid", tail: " AND n0.sequencename='association_sequence'", alternate: "PGSequences"},
		{name: "derived forbidden", target: "n0.oid", from: "(" + inner + ") n0,pg_namespace n1,pg_namespace n2"},
		{name: "CTE owner", target: "n0.oid", from: ordinary, prefix: "WITH unused AS (SELECT 1) "},
		{name: "explicit outer", target: "n0.oid", from: "pg_namespace n0 LEFT JOIN pg_namespace n1 ON n0.oid=n1.oid,pg_namespace n2"},
		{name: "opaque function provider", target: "n0.oid", from: ordinary + ",json_each('{\"k\":1}'::json) opaque"},
		{name: "correlated invocation", target: "n0.oid", from: ordinary + ",LATERAL generate_series(n0.oid::int4,n0.oid::int4) pos"},
		{name: "fixed Series suffix", target: "n0.oid", from: ordinary + ",generate_series(1,1) pos", tail: " AND pos=1", associated: true, retained: 2},
		{name: "two keys relabel", target: "n0.oid", from: ordinary, tail: " AND n2.nspname=n0.nspname AND n1.nspname=n2.nspname AND n0.oid::regclass=n2.oid::regclass", associated: true, retained: 2},
		{name: "empty result", target: "n0.oid", from: ordinary, tail: " AND n0.nspname='missing'", associated: true, empty: true},
		{name: "genuine empty capture", target: "n0.oid", from: "pg_trigger n0,pg_namespace n1,pg_namespace n2", associated: true, empty: true, captureEmpty: true, retained: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.reader {
				enginetest.SessionSQL(t, s, "SET ROLE association_reader")
				defer enginetest.SessionSQL(t, s, "RESET ROLE")
			}
			ctx, observation := exec.Observe(context.Background(), false)
			cycle := s.NewProtocolCycle()
			command := func(work func(*core.StatementScope) error) {
				op, _, err := s.AcquireCommand(ctx)
				if err != nil {
					t.Fatal(err)
				}
				defer op.Done()
				scope, err := e.StartProtocolCommand(op, cycle)
				if err != nil {
					t.Fatal(err)
				}
				if err := scope.Finish(work(scope)); err != nil {
					t.Fatal(err)
				}
			}
			key := tc.key
			if key == "" {
				key = "n0.oid"
			}
			command(func(scope *core.StatementScope) error {
				query := tc.prefix + "SELECT 1+2," + tc.target + " FROM " + tc.from + " WHERE " + key + "=n2.oid AND n1.oid=n2.oid AND n1.nspname='pg_catalog'" + tc.tail
				_, err := scope.ParseProtocol(tc.name, query, nil)
				return err
			})
			bind := func(name string) {
				command(func(scope *core.StatementScope) error {
					_, err := scope.BindProtocolPortal(name, tc.name, &enginetest.ProtocolReader{Data: []byte{0, 0, 0, 0, 0, 0}})
					return err
				})
				binding := core.PayloadOf(s).PreparedSQL.Binding(name)
				t.Cleanup(func() {
					if err := binding.Close(context.Background()); err != nil {
						t.Error(err)
					}
				})
			}
			bind(tc.name + "/admitted")
			registry := core.PayloadOf(s).PreparedSQL
			definition, portal := registry.Lookup(tc.name), registry.Binding(tc.name+"/admitted")
			if definition == nil || definition.Description.Folds == nil || portal == nil || portal.Resource == nil || portal.Resource.Root == nil || portal.Folds == nil {
				t.Fatal("missing genuine accepted ownership")
			}
			owner, root, group := definition.Description.Folds, portal.Resource.Root, *portal.Folds
			accepted := owner.Current()
			if (len(accepted.Entries) == 0) != tc.foldEmpty || (len(group.Entries) == 0) != tc.foldEmpty {
				t.Fatal("unexpected genuine fold backing population", len(accepted.Entries), len(group.Entries))
			}
			child, expressions, entries := root.Child, &root.Expressions[0], slices.Clone(accepted.Entries)
			bind(tc.name + "/again")
			second, current := registry.Binding(tc.name+"/again"), owner.Current()
			if second == nil || second.Resource == nil || second.Resource.Root == nil || second.Resource.Root == root || second.Folds == nil || current.Generation != accepted.Generation || reflect.ValueOf(current.Entries).Pointer() != reflect.ValueOf(accepted.Entries).Pointer() || reflect.ValueOf(portal.Folds.Entries).Pointer() != reflect.ValueOf(group.Entries).Pointer() {
				t.Fatal("rebind changed original accepted ownership")
			}
			var prefix *plan.JoinNode
			original := map[uintptr]bool{}
			leaves := map[int]*plan.SourceNode{}
			catalogues := map[int]bool{}
			read := e.CatalogRead()
			seriesBacking := map[*plan.FunctionFromNode]uintptr{}
			plan.VisitExecutableQuery(root, func(node plan.Node) {
				original[reflect.ValueOf(node).Pointer()] = true
				switch n := node.(type) {
				case *plan.JoinNode:
					if _, leftJoin := n.Left.(*plan.JoinNode); !leftJoin {
						prefix = n
					}
				case *plan.SourceNode:
					leaves[n.Occurrence] = n
					relation, exists := read.Relation(n.Ref.Address)
					catalogues[n.Occurrence] = exists && relation.RelationKind == catalog.CatalogRelation
				case *plan.FunctionFromNode:
					if len(n.Calls) == 1 {
						if series, ok := n.Calls[0].(plan.SeriesExpr); ok {
							seriesBacking[n] = reflect.ValueOf(series.Args).Pointer()
						}
					}
				}
			}, func(expr.Expr) {})
			before := associationCaptures(portal, leaves)
			if len(before) == 0 || (catalogues[0] && before[0].empty) != tc.captureEmpty {
				t.Fatal("capture emptiness is not result emptiness", before)
			}
			for _, fact := range before {
				if !fact.exact || !fact.bundle {
					t.Fatal("actual captured ref/occurrence/width/bundle", fact)
				}
				if tc.associated && (!fact.data || !catalogues[fact.ordinal]) {
					t.Fatal("positive capture lacks authentic Anonymous backing", fact)
				}
				if tc.associated {
					for field, present := range fact.alternate {
						if present {
							t.Fatal("positive capture alternate path", fact.ordinal, field)
						}
					}
				}
			}
			if tc.alternate == "heap" {
				if before[0].kind != 0 || before[0].data {
					t.Fatal("negative heap fixture became data-only", before[0])
				}
			} else if tc.alternate != "" && !before[0].alternate[tc.alternate] {
				t.Fatal("negative fixture lacks distinguishing source path", tc.alternate, before[0])
			}
			if tc.name == "sequence capture" && (before[0].kind != uint64(exec.SourceAnonymous) || !before[0].data || catalogues[0]) {
				t.Fatal("anonymous Kind/backing alone certified a non-catalog sequence capture", before[0])
			}
			observation.Register(root)
			seen, admission, ownerRoot := false, uint64(0), uintptr(0)
			var during []associationCapture
			command(func(scope *core.StatementScope) error {
				_, err := scope.ExecuteProtocolPortal(tc.name+"/admitted", 0, func([]session.ProtocolField) error {
					// copyIO releases admission locks and temporarily detaches Host.
					// The root-opening metadata must not survive on the real retained owner.
					producer := reflect.ValueOf(portal.Resource.Closer).Elem().FieldByName("producer").Elem()
					stage := producer.FieldByName("queryStage").Elem()
					state := stage.FieldByName("Evaluation").FieldByName("Query").Elem()
					if state.Addr().Pointer() != producer.FieldByName("state").Addr().Pointer() {
						t.Fatal("retained producer disconnected from its actual caller State")
					}
					admission = state.FieldByName("associationAdmission").Uint()
					ownerRoot = state.FieldByName("associationRoot").Pointer()
					seen = true
					return nil
				}, nil, nil, core.CopyProtocolHooks{})
				return err
			})
			during = associationCaptures(portal, leaves)
			stage := reflect.ValueOf(portal.Resource.Closer).Elem().FieldByName("producer").Elem().FieldByName("queryStage").Elem()
			physical := map[uintptr]int64{}
			for i := range stage.FieldByName("observations").Len() {
				flat := stage.FieldByName("Source").Elem().FieldByName("Flat")
				physical[stage.FieldByName("observations").Index(i).Pointer()] = flat.FieldByName("Count").Int()
			}
			command(func(scope *core.StatementScope) error { return scope.CloseProtocolPortal(tc.name + "/admitted") })
			command(func(scope *core.StatementScope) error { return scope.CloseProtocolPortal(tc.name + "/again") })
			if seen == tc.empty || seen && admission != 0 || prefix == nil || (observation.Actual(prefix).Loops == 0) != tc.associated {
				t.Fatal("runtime admission/disconnected producer", seen, admission, observation.Actual(prefix))
			}
			if seen && ownerRoot != 0 {
				t.Fatal("root-opening metadata retained a borrowed graph", ownerRoot)
			}
			for i, fact := range before {
				immutable := fact.data && catalogues[i]
				for _, alternate := range fact.alternate {
					immutable = immutable && !alternate
				}
				if !during[i].exact || immutable && (during[i].backing != fact.backing || during[i].count != fact.count) {
					t.Fatal("captured catalog publication changed during execution", fact, during[i])
				}
			}
			current = owner.Current()
			if portal.Folds != nil || definition.Description.Folds != owner || current.Generation != accepted.Generation || reflect.ValueOf(current.Entries).Pointer() != reflect.ValueOf(accepted.Entries).Pointer() || !reflect.DeepEqual(accepted.Entries, entries) || root.Child != child || &root.Expressions[0] != expressions {
				t.Fatal("terminal detachment mutated saved accepted artifacts", portal.Folds != nil, definition.Description.Folds != owner, current.Generation != accepted.Generation, reflect.ValueOf(current.Entries).Pointer() != reflect.ValueOf(accepted.Entries).Pointer(), !reflect.DeepEqual(accepted.Entries, entries), root.Child != child, &root.Expressions[0] != expressions)
			}
			for node, backing := range seriesBacking {
				series, ok := node.Calls[0].(plan.SeriesExpr)
				if !ok || reflect.ValueOf(series.Args).Pointer() != backing {
					t.Fatal("fixed function argument backing moved")
				}
			}
			fresh, mapped, retained, prohibited := 0, 0, int64(0), true
			records := reflect.ValueOf(observation).Elem().FieldByName("records").MapRange()
			for records.Next() {
				node := records.Key().Elem()
				if original[node.Pointer()] {
					continue
				}
				if node.Type() == reflect.TypeOf((*plan.FilterNode)(nil)) {
					prohibited = prohibited && node.Elem().FieldByName("NoJoinAssociation").Bool()
				}
				if node.Type() != reflect.TypeOf((*plan.JoinNode)(nil)) || !node.Elem().FieldByName("ScanOwner").IsNil() {
					continue
				}
				fresh++
				if node.Elem().FieldByName("OutputSlots").Len() != 0 {
					mapped++
				}
				for i := range records.Value().Len() {
					record := records.Value().Index(i)
					rows := record.Elem().FieldByName("rows").Int()
					// Protocol ProjectOrdinal fuses the root without an output-counter event.
					if count, fused := physical[record.Pointer()]; fused {
						rows = count
					}
					retained += rows
				}
			}
			if !prohibited || tc.associated && (fresh != 2 || mapped != 1 || retained != tc.retained) || !tc.associated && mapped != 0 {
				t.Fatal("actual associated retained combinations/provenance", fresh, mapped, retained, prohibited)
			}
		})
	}
	if foreign.begins != 1 {
		t.Fatal("genuine foreign source did not execute once outside association", foreign.begins)
	}
}

func TestJoinAssociationUnattachedAndDirectFilter(t *testing.T) {
	e := engine.New()
	integer, _ := e.CatalogRead().LookupType(sqltype.Int4)
	boolean, _ := e.CatalogRead().LookupType(sqltype.Bool)
	value, _ := sqltype.Integer(integer, 7)
	schema := plan.QuerySchema{{Usage: integer.Usage()}}
	read := e.CatalogRead()
	namespace, exists := read.Relation(ids.ObjectAddress{ClassID: ids.RelationClassID, ObjectID: 2615})
	if !exists {
		t.Fatal("missing builtin namespace descriptor")
	}
	capturedSchema := plan.QuerySchema(namespace.Columns)
	ref := read.Domain().Ref(read.Epoch(), namespace.Address())
	calls := 0
	opaque := queryProbe(integer.Usage(), func(*exec.Context) (sqltype.Value, error) {
		calls++
		return sqltype.Value{}, errors.New("admission evaluated provider")
	})
	// This is deliberately inert catalog metadata, never a positive authority.
	for _, target := range []expr.Expr{plan.ColumnExpr{Info: expr.Info{Usage: capturedSchema[0].Usage}, Scope: 1, Frame: 1}, plan.LiteralExpr{Info: expr.Info{Usage: integer.Usage()}, Value: value}, opaque, plan.RowExpr{Info: expr.Info{Usage: integer.Usage()}}} {
		capture := &exec.Source{Ref: ref, Kind: exec.SourceAnonymous, Flat: exec.FlatRows{Width: len(capturedSchema)}, Planner: exec.SourcePlanner{Columns: len(capturedSchema)}, Anonymous: [][]sqltype.Value{}, Authority: &exec.Authority{RoutineCatalog: read}}
		capture.Sources = []*exec.Source{capture}
		root := &plan.ProjectNode{QuerySchema: plan.QuerySchema{{Usage: target.ResultUsage()}}, Child: &plan.SourceNode{QuerySchema: capturedSchema, Ref: ref}, Expressions: []expr.Expr{target}, Frame: 1}
		backing := &root.Expressions[0]
		state := &exec.State{Source: capture}
		stage, err := exec.OpenNode(context.Background(), state, root)
		if err != nil {
			t.Fatal(err)
		}
		local := reflect.ValueOf(stage.Evaluation.Query).Elem()
		if calls != 0 || local.FieldByName("associationAdmission").Uint() != 0 || !local.FieldByName("associationRoot").IsNil() || state.Frame != 1 || stage.Evaluation.Query != state || &root.Expressions[0] != backing {
			t.Fatal("unattached lookalike minted ownership or evaluated provider", calls)
		}
		if err := stage.Close(); err != nil {
			t.Fatal(err)
		}
	}
	flat := &exec.State{Source: &exec.Source{Kind: exec.SourceMaterialized, Flat: exec.FlatRows{Values: []sqltype.Value{value}, Width: 1, Count: 1}}}
	if _, err := exec.OpenNode(context.Background(), flat, &plan.SourceNode{QuerySchema: schema}); err == nil || err.Error() != "stuntgres: missing query source" {
		t.Fatal("detached flat-only capture gained a new opener", err)
	}
	join := &plan.JoinNode{QuerySchema: append(append(plan.QuerySchema(nil), schema...), schema...), Kind: parser.JoinInner, Comma: true, Frame: 1, Left: &plan.SourceNode{QuerySchema: schema}, Right: &plan.SourceNode{QuerySchema: schema, Occurrence: 1}, LeftWidth: 1, RightWidth: 1}
	predicate := plan.LiteralExpr{Info: expr.Info{Usage: boolean.Usage()}, Value: sqltype.Boolean(boolean, true)}
	state := &exec.State{Source: &exec.Source{Sources: []*exec.Source{{Kind: exec.SourceAnonymous, Anonymous: [][]sqltype.Value{{value}}}, {Kind: exec.SourceAnonymous, Anonymous: [][]sqltype.Value{{value}}}}}}
	ctx, observation := exec.Observe(context.Background(), false)
	stage, err := exec.OpenNode(ctx, state, &plan.FilterNode{QuerySchema: join.QuerySchema, Child: join, Predicate: predicate})
	if err != nil {
		t.Fatal(err)
	}
	if err := stage.Drain(ctx); err != nil {
		t.Fatal(err)
	}
	if reflect.ValueOf(state).Elem().FieldByName("associationAdmission").Uint() != 0 || observation.Actual(join).Rows != 1 {
		t.Fatal("direct filter acquired original-root admission")
	}
	if err := stage.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestJoinAssociationOutput(t *testing.T) {
	e := engine.New()
	integer, _ := e.CatalogRead().LookupType(sqltype.Int4)
	boolean, _ := e.CatalogRead().LookupType(sqltype.Bool)
	schema := plan.QuerySchema{{Usage: integer.Usage()}}
	missing := &plan.SourceNode{QuerySchema: schema, Occurrence: 99}
	base := plan.JoinNode{QuerySchema: append(append(plan.QuerySchema(nil), schema...), schema...), Kind: parser.JoinInner, Left: missing, Right: missing, LeftWidth: 1, RightWidth: 1, OutputSlots: []int{1, 0}}
	reject := func(state *exec.State, node *plan.JoinNode) {
		_, err := exec.OpenJoinNode(context.Background(), state, node)
		if err == nil || err.Error() != "stuntgres: invalid join output permutation" {
			t.Fatal("malformed metadata reached child opening", err)
		}
	}
	_, validError := exec.OpenJoinNode(context.Background(), &exec.State{Source: &exec.Source{}}, &base)
	if validError == nil || validError.Error() != "stuntgres: missing query source" {
		t.Fatal("valid metadata did not reach the ordinary child opener", validError)
	}
	for _, slots := range [][]int{{}, {0}, {0, 0}, {-1, 0}, {2, 0}, {0, 1, 2}} {
		n := base
		n.OutputSlots = slots
		reject(&exec.State{Source: &exec.Source{}}, &n)
	}
	for _, alter := range []func(*plan.JoinNode){
		func(n *plan.JoinNode) { n.Kind = parser.JoinLeft },
		func(n *plan.JoinNode) { n.CorrelatedRight = true },
		func(n *plan.JoinNode) { n.CorrelationPrefix = 1 },
		func(n *plan.JoinNode) { n.CorrelationIdentityPrefix = true },
		func(n *plan.JoinNode) { n.Correlations = []plan.FunctionCorrelation{{Frame: 1}} },
		func(n *plan.JoinNode) { n.PresenceSlot = 1 },
		func(n *plan.JoinNode) { n.LeftWidth = 0 },
		func(n *plan.JoinNode) { n.RightWidth = -1 },
		func(n *plan.JoinNode) { n.Left = nil },
		func(n *plan.JoinNode) { n.Right = nil },
		func(n *plan.JoinNode) { n.Merges = []expr.Expr{plan.LiteralExpr{}} },
		func(n *plan.JoinNode) { n.Left = &plan.SourceNode{} },
		func(n *plan.JoinNode) { n.QuerySchema = plan.QuerySchema{{Usage: boolean.Usage()}, schema[0]} },
	} {
		n := base
		alter(&n)
		reject(&exec.State{Source: &exec.Source{}}, &n)
	}
	for _, state := range []*exec.State{
		{Source: &exec.Source{}, IdentityReads: true},
		{Source: &exec.Source{}, Locking: true},
		{Source: &exec.Source{Locks: &exec.LockContext{}}},
		{Source: &exec.Source{}, Outer: &exec.Context{}},
		{Source: &exec.Source{}, Invocation: &exec.Context{}},
		{Source: &exec.Source{}, ClosedEvaluation: &exec.EvaluationCapture{}},
		{Source: &exec.Source{}, ScanRange: true},
	} {
		reject(state, &base)
	}
	frontier := base
	frontier.Left = &plan.SortNode{QuerySchema: schema, Child: &plan.SourceNode{QuerySchema: schema}}
	marked := &exec.Source{Locks: &exec.LockContext{}, Nested: exec.NestedQuery{Inherited: plan.RowMark{Mode: lock.ForUpdate}}}
	reject(&exec.State{Source: &exec.Source{Sources: []*exec.Source{marked, {}}}}, &frontier)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := exec.OpenNode(ctx, &exec.State{Source: &exec.Source{}}, &base)
	if !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}
