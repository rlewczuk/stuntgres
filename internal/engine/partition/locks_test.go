package partition

import (
	"testing"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/table"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqlstate"
)

func TestConsumerBoundaryCapturedGiSTIdentity(t *testing.T) {
	parent := &catalog.Relation{RelationKind: catalog.PartitionedRelation, Partition: &catalog.PartitionDefinition{}}
	assertBoundary := func(t *testing.T, read catalog.Read, statement parser.Statement, admit bool) {
		t.Helper()
		err := ConsumerBoundary(read, statement, parent, nil)
		if admit {
			if err != nil {
				t.Fatalf("boundary performed ordinary binder validation: %v", err)
			}
			return
		}
		want := sqlstate.Error{
			Severity: "ERROR", SeverityUnlocalized: "ERROR",
			Code: "0A000", Message: "partitioned indexes are unsupported",
		}
		diagnostic, ok := err.(*sqlstate.Error)
		if !ok || *diagnostic != want {
			t.Fatalf("boundary refusal = %#v, want %#v", err, want)
		}
	}
	for _, tc := range []struct {
		name   string
		method *catalog.AccessMethod
		admit  bool
	}{
		{"canonical", &catalog.AccessMethod{ObjectName: "gist", ObjectAddress: ids.ObjectAddress{ClassID: ids.AccessMethodClassID, ObjectID: 783}, Native: catalog.GistAccessMethod}, true},
		{"alias", &catalog.AccessMethod{ObjectName: "gist_alias", ObjectAddress: ids.ObjectAddress{ClassID: ids.AccessMethodClassID, ObjectID: 90001}, Native: catalog.GistAccessMethod}, true},
		{"spgist", &catalog.AccessMethod{ObjectName: "spgist", ObjectAddress: ids.ObjectAddress{ClassID: ids.AccessMethodClassID, ObjectID: 4000}, Native: catalog.SpgistAccessMethod}, true},
		{"spgist_alias", &catalog.AccessMethod{ObjectName: "spgist_alias", ObjectAddress: ids.ObjectAddress{ClassID: ids.AccessMethodClassID, ObjectID: 90002}, Native: catalog.SpgistAccessMethod}, true},
		{"bloom", &catalog.AccessMethod{ObjectName: "bloom", ObjectAddress: ids.ObjectAddress{ClassID: ids.AccessMethodClassID, ObjectID: 90003}, Native: catalog.BloomAccessMethod}, true},
		{"bloom_alias", &catalog.AccessMethod{ObjectName: "bloom_alias", ObjectAddress: ids.ObjectAddress{ClassID: ids.AccessMethodClassID, ObjectID: 90004}, Native: catalog.BloomAccessMethod}, true},
		{"gin", &catalog.AccessMethod{ObjectName: "gin", ObjectAddress: ids.ObjectAddress{ClassID: ids.AccessMethodClassID, ObjectID: 2742}, Native: catalog.GinAccessMethod}, true},
		{"gin_alias", &catalog.AccessMethod{ObjectName: "gin_alias", ObjectAddress: ids.ObjectAddress{ClassID: ids.AccessMethodClassID, ObjectID: 90005}, Native: catalog.GinAccessMethod}, true},
		{"btree", &catalog.AccessMethod{ObjectName: "btree", ObjectAddress: ids.ObjectAddress{ClassID: ids.AccessMethodClassID, ObjectID: 403}, Native: catalog.BtreeAccessMethod}, true},
		{"hash", &catalog.AccessMethod{ObjectName: "hash", ObjectAddress: ids.ObjectAddress{ClassID: ids.AccessMethodClassID, ObjectID: 405}, Native: catalog.HashAccessMethod}, true},
		{"name_and_oid_spoof", &catalog.AccessMethod{ObjectName: "gist", ObjectAddress: ids.ObjectAddress{ClassID: ids.AccessMethodClassID, ObjectID: 783}, Native: catalog.BrinAccessMethod}, false},
		{"brin", &catalog.AccessMethod{ObjectName: "brin", ObjectAddress: ids.ObjectAddress{ClassID: ids.AccessMethodClassID, ObjectID: 3580}, Native: catalog.BrinAccessMethod}, false},
		{"missing", nil, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			state := catalog.NewState(1)
			name := "gist"
			if tc.method != nil {
				state.SetDescriptor(tc.method.Address(), tc.method)
				state.BindName(catalog.DescriptorNameKey(tc.method), tc.method.Address())
				name = tc.method.Name()
			}
			read := catalog.NewRead(nil, state)
			assertBoundary(t, read, &parser.CreateIndex{Method: name}, tc.admit)
			// UNIQUE still reaches the ordinary method binder, not this boundary.
			assertBoundary(t, read, &parser.CreateIndex{Method: name, Unique: true}, true)
			assertBoundary(t, read, &parser.Reindex{}, false)
		})
	}
	for _, tc := range []struct {
		name        string
		captured    catalog.NativeAccessMethod
		replacement catalog.NativeAccessMethod
	}{
		{"retained_gist_later_brin", catalog.GistAccessMethod, catalog.BrinAccessMethod},
		{"retained_brin_later_gist", catalog.BrinAccessMethod, catalog.GistAccessMethod},
	} {
		t.Run(tc.name, func(t *testing.T) {
			method := &catalog.AccessMethod{
				ObjectName: "captured_alias",
				ObjectAddress: ids.ObjectAddress{
					ClassID: ids.AccessMethodClassID, ObjectID: 90001,
				},
				ObjectRevision: 1,
				Native:         tc.captured,
			}
			state := catalog.NewState(1)
			state.SetDescriptor(method.Address(), method)
			state.BindName(catalog.DescriptorNameKey(method), method.Address())
			captured := catalog.NewRead(nil, state)
			admitCaptured := tc.captured == catalog.GistAccessMethod
			statement := &parser.CreateIndex{Method: method.Name()}
			assertBoundary(t, captured, statement, admitCaptured)

			// Rename a copied descriptor in a new state, never the held state.
			renamedState := catalog.CloneState(state)
			renamed := *method
			renamed.ObjectName = "renamed_alias"
			renamed.ObjectRevision++
			renamedState.UnbindName(catalog.DescriptorNameKey(method))
			renamedState.SetDescriptor(renamed.Address(), &renamed)
			renamedState.BindName(catalog.DescriptorNameKey(&renamed), renamed.Address())
			renamedRead := catalog.NewRead(nil, renamedState)
			assertBoundary(t, captured, statement, admitCaptured)
			assertBoundary(t, renamedRead, statement, false)
			assertBoundary(t, captured, &parser.CreateIndex{Method: renamed.Name()}, false)
			assertBoundary(t, renamedRead, &parser.CreateIndex{Method: renamed.Name()}, admitCaptured)

			// Reuse the old spelling with a distinct identity and opposite authority.
			replacedState := catalog.CloneState(renamedState)
			replacement := &catalog.AccessMethod{
				ObjectName: method.Name(),
				ObjectAddress: ids.ObjectAddress{
					ClassID: ids.AccessMethodClassID, ObjectID: 90002,
				},
				ObjectRevision: 1,
				Native:         tc.replacement,
			}
			replacedState.SetDescriptor(replacement.Address(), replacement)
			replacedState.BindName(catalog.DescriptorNameKey(replacement), replacement.Address())
			later := catalog.NewRead(nil, replacedState)
			assertBoundary(t, captured, statement, admitCaptured)
			assertBoundary(t, later, statement, !admitCaptured)
			assertBoundary(t, renamedRead, statement, false)
			assertBoundary(t, later, &parser.CreateIndex{Method: renamed.Name()}, admitCaptured)

			// Even competing catalogs leave UNIQUE and REINDEX in their old phases.
			for _, read := range []catalog.Read{captured, renamedRead, later} {
				assertBoundary(t, read, &parser.CreateIndex{Method: method.Name(), Unique: true}, true)
				assertBoundary(t, read, &parser.Reindex{}, false)
			}
		})
	}
}

func TestConsumerBoundaryGinPartitionedIndex(t *testing.T) {
	state := catalog.NewState(1)
	catalog.InstallBuiltinAccessMethods(state)
	read := catalog.NewRead(nil, state)
	parent := &catalog.Relation{ObjectRevision: 1, RelationKind: catalog.PartitionedRelation, Partition: &catalog.PartitionDefinition{}}
	for _, only := range []bool{false, true} {
		if err := ConsumerBoundary(read, &parser.CreateIndex{Method: "gin", Only: only}, parent, nil); err != nil {
			t.Fatalf("GIN index (ONLY=%v) refused: %v", only, err)
		}
	}
	err := ConsumerBoundary(read, &parser.CreateIndex{Method: "gin", Concurrent: parser.Position{Character: 7}}, parent, nil)
	if diagnostic, ok := err.(*sqlstate.Error); !ok || diagnostic.Code != "0A000" || diagnostic.Message != `cannot create index on partitioned table "" concurrently` {
		t.Fatalf("concurrent GIN boundary = %#v", err)
	}
}

func TestConsumerBoundaryRefusesConcurrentPartitionedIndex(t *testing.T) {
	state := catalog.NewState(1)
	catalog.InstallBuiltinAccessMethods(state)
	read := catalog.NewRead(nil, state)
	parent := &catalog.Relation{ObjectRevision: 1, RelationKind: catalog.PartitionedRelation, Partition: &catalog.PartitionDefinition{}}
	for _, statement := range []*parser.CreateIndex{
		{Method: "btree", Unique: true},
		{Method: "brin"},
		{Method: "nosuch"},
	} {
		statement.Concurrent = parser.Position{Character: 7}
		err := ConsumerBoundary(read, statement, parent, nil)
		if diagnostic, ok := err.(*sqlstate.Error); !ok || diagnostic.Code != "0A000" || diagnostic.Message != `cannot create index on partitioned table "" concurrently` {
			t.Fatalf("concurrent %s (unique=%t) boundary = %#v", statement.Method, statement.Unique, err)
		}
	}
}

func TestConsumerBoundaryLeavesGiSTOptionValidationToBinder(t *testing.T) {
	state := catalog.NewState(1)
	catalog.InstallBuiltinAccessMethods(state)
	parent := &catalog.Relation{RelationKind: catalog.PartitionedRelation, Partition: &catalog.PartitionDefinition{}}
	statement := &parser.CreateIndex{
		Method: "gist",
		Options: []parser.IndexOption{{
			Name:  parser.Identifier{Text: "unknown"},
			Value: parser.Value{Kind: parser.IntegerValue, Integer: 1},
		}},
	}
	if err := ConsumerBoundary(catalog.NewRead(nil, state), statement, parent, nil); err != nil {
		t.Fatalf("admission performed ordinary binder validation: %v", err)
	}
}

func TestPublicationDeleteBoundaryOrdering(t *testing.T) {
	root := &catalog.Relation{ObjectAddress: ids.ObjectAddress{ClassID: ids.RelationClassID, ObjectID: 910101}, ObjectRevision: 1, RelationKind: catalog.PartitionedRelation, Partition: &catalog.PartitionDefinition{}}
	leaf := &catalog.Relation{ObjectAddress: ids.ObjectAddress{ClassID: ids.RelationClassID, ObjectID: 910102}, ObjectRevision: 1, RelationKind: catalog.TableRelation, Membership: &catalog.PartitionMembership{Parent: root.Address(), Strategy: parser.PartitionList}}
	plain := &catalog.Relation{ObjectAddress: ids.ObjectAddress{ClassID: ids.RelationClassID, ObjectID: 910103}, ObjectRevision: 1, RelationKind: catalog.TableRelation}
	root.Partition.Strategy = parser.PartitionList
	root.Partition.Children = []ids.ObjectAddress{leaf.Address()}
	state := catalog.NewState(1)
	for _, r := range []*catalog.Relation{root, leaf, plain} {
		state.SetDescriptor(r.Address(), r)
	}
	read := catalog.NewRead(&catalog.Owner{Domain: &ids.Domain{}}, state)
	where := parser.LiteralExpr{Value: parser.Value{Kind: parser.BooleanValue, Boolean: true}}
	simple := &parser.Delete{Where: where}
	using := &parser.Delete{Where: where, Using: &parser.TableReference{}}
	subquery := &parser.Delete{Where: parser.SubqueryExpr{Query: &parser.Select{}}}
	want := sqlstate.Error{Severity: "ERROR", SeverityUnlocalized: "ERROR", Code: "0A000", Message: "deleting from partition hierarchies is unsupported"}
	assertBlocked := func(statement *parser.Delete, relation *catalog.Relation, nonordinary bool) {
		t.Helper()
		if err := ConsumerBoundary(read, statement, relation, nil); err != nil {
			t.Fatal("pre-bind boundary preempted normal publication admission", err)
		}
		if diagnostic, ok := WriteExtensionBoundary(read, statement, relation, nonordinary).(*sqlstate.Error); !ok || *diagnostic != want {
			t.Fatalf("DELETE boundary for %d returned %v, want %v", relation.Address().ObjectID, diagnostic, &want)
		}
	}
	for _, relation := range []*catalog.Relation{root, leaf} {
		for _, command := range []*parser.Delete{
			simple, using, subquery,
			{Only: true, Where: where, Using: using.Using},
			{Only: true, Where: subquery.Where},
		} {
			if err := WriteExtensionBoundary(read, command, relation, false); err != nil {
				t.Fatalf("LIST DELETE rejected for %d: %v", relation.Address().ObjectID, err)
			}
		}
		for _, statement := range []*parser.Delete{
			{},
			{Where: where, Star: true},
			{Using: using.Using},
			{Where: where, Returning: &parser.Returning{}},
			{CurrentOf: &parser.Identifier{Text: "cursor"}},
			{Where: where, With: []parser.CommonTableExpression{{}}},
		} {
			assertBlocked(statement, relation, false)
		}
		assertBlocked(subquery, relation, true)
	}
	for _, strategy := range []parser.PartitionStrategy{parser.PartitionRange, parser.PartitionHash} {
		root.Partition.Strategy = strategy
		for _, relation := range []*catalog.Relation{root, leaf} {
			for _, command := range []*parser.Delete{simple, using} {
				if err := WriteExtensionBoundary(read, command, relation, false); err != nil {
					t.Fatalf("%v DELETE rejected for %d: %v", strategy, relation.Address().ObjectID, err)
				}
			}
			if err := DeleteSourceBoundary(read, relation); err != nil {
				t.Fatalf("%v DELETE source rejected for %d: %v", strategy, relation.Address().ObjectID, err)
			}
		}
	}
	root.Partition.Strategy = parser.PartitionList
	branch := &catalog.Relation{
		ObjectAddress: ids.ObjectAddress{ClassID: ids.RelationClassID, ObjectID: 910104},
		RelationKind:  catalog.PartitionedRelation,
		Partition:     &catalog.PartitionDefinition{Strategy: parser.PartitionList},
		Membership:    &catalog.PartitionMembership{Parent: root.Address(), Strategy: parser.PartitionList},
	}
	root.Partition.Children = append(root.Partition.Children, branch.Address())
	state.SetDescriptor(branch.Address(), branch)
	for _, relation := range []*catalog.Relation{root, leaf, branch} {
		assertBlocked(simple, relation, false)
		assertBlocked(subquery, relation, false)
		if diagnostic, ok := DeleteSourceBoundary(read, relation).(*sqlstate.Error); !ok || *diagnostic != want {
			t.Fatalf("nested DELETE source boundary for %d returned %v, want %v", relation.Address().ObjectID, diagnostic, &want)
		}
	}
	branch.RelationKind, branch.Partition = catalog.ForeignRelation, nil
	for _, relation := range []*catalog.Relation{root, leaf, branch} {
		assertBlocked(using, relation, false)
		if diagnostic, ok := DeleteSourceBoundary(read, relation).(*sqlstate.Error); !ok || *diagnostic != want {
			t.Fatalf("DELETE source boundary for %d returned %v, want %v", relation.Address().ObjectID, diagnostic, &want)
		}
	}
	if err := WriteExtensionBoundary(read, &parser.Delete{}, plain, false); err != nil {
		t.Fatal("ordinary table delete was changed", err)
	}
}

func TestWriteExtensionBoundaryConflictAndMerge(t *testing.T) {
	root := &catalog.Relation{ObjectAddress: ids.ObjectAddress{ClassID: ids.RelationClassID, ObjectID: 910401}, ObjectRevision: 1, RelationKind: catalog.PartitionedRelation, Partition: &catalog.PartitionDefinition{}}
	leaf := &catalog.Relation{ObjectAddress: ids.ObjectAddress{ClassID: ids.RelationClassID, ObjectID: 910402}, ObjectRevision: 1, RelationKind: catalog.TableRelation, Membership: &catalog.PartitionMembership{Parent: root.Address()}}
	plain := &catalog.Relation{ObjectAddress: ids.ObjectAddress{ClassID: ids.RelationClassID, ObjectID: 910403}, ObjectRevision: 1, RelationKind: catalog.TableRelation}
	read := catalog.Read{}
	for _, relation := range []*catalog.Relation{root, leaf} {
		if err := WriteExtensionBoundary(read, &parser.Insert{Conflict: &parser.InsertConflict{}}, relation, false); err != nil {
			t.Fatalf("INSERT ON CONFLICT refused on %d: %v", relation.Address().ObjectID, err)
		}
		want := sqlstate.Error{Severity: "ERROR", SeverityUnlocalized: "ERROR", Code: "0A000", Message: "merging partition hierarchies is unsupported"}
		if diagnostic, ok := WriteExtensionBoundary(read, &parser.Merge{}, relation, false).(*sqlstate.Error); !ok || *diagnostic != want {
			t.Fatalf("MERGE boundary for %d returned %v, want %v", relation.Address().ObjectID, diagnostic, &want)
		}
	}
	if err := WriteExtensionBoundary(read, &parser.Insert{Conflict: &parser.InsertConflict{}}, plain, false); err != nil {
		t.Fatal("ordinary INSERT ON CONFLICT changed", err)
	}
}

func TestConsumerBoundaryAlterDefaultList(t *testing.T) {
	root := &catalog.Relation{RelationKind: catalog.PartitionedRelation, Partition: &catalog.PartitionDefinition{}}
	leaf := &catalog.Relation{RelationKind: catalog.TableRelation, Membership: &catalog.PartitionMembership{Parent: ids.ObjectAddress{ClassID: ids.RelationClassID, ObjectID: 910201}}}
	foreign := &catalog.Relation{RelationKind: catalog.ForeignRelation, Membership: &catalog.PartitionMembership{Parent: ids.ObjectAddress{ClassID: ids.RelationClassID, ObjectID: 910202}}}
	plain := &catalog.Relation{RelationKind: catalog.TableRelation}
	statement := &parser.AlterTable{Actions: []parser.AlterTableAction{{Action: parser.SetColumnDefault}, {Action: parser.DropColumnDefault}}}
	mixed := &parser.AlterTable{Actions: []parser.AlterTableAction{
		{Action: parser.AddColumn, Definition: &parser.Column{Name: "extra"}},
		{Action: parser.SetColumnDefault, Column: parser.Identifier{Text: "a"}},
	}}
	replay := func(parser.Statement, *catalog.Relation) bool { return false }
	want := sqlstate.Error{Severity: "ERROR", SeverityUnlocalized: "ERROR", Code: "0A000", Message: "altering partition hierarchies is unsupported"}
	for _, d := range []*catalog.Relation{root, leaf, plain} {
		if err := ConsumerBoundary(catalog.Read{}, statement, d, replay); err != nil {
			t.Fatalf("non-foreign default list on %v refused: %v", d.RelationKind, err)
		}
	}
	for _, tc := range []struct {
		name      string
		statement *parser.AlterTable
		relation  *catalog.Relation
	}{
		{"foreign_default", statement, foreign},
		{"mixed_add_column_default", mixed, root},
		{"mixed_leaf_add_column_default", mixed, leaf},
	} {
		diagnostic, ok := ConsumerBoundary(catalog.Read{}, tc.statement, tc.relation, replay).(*sqlstate.Error)
		if !ok || *diagnostic != want {
			t.Fatalf("%s boundary = %#v, want %#v", tc.name, diagnostic, want)
		}
	}
}

func TestConsumerBoundaryLeafUniqueActions(t *testing.T) {
	parent := ids.ObjectAddress{ClassID: ids.RelationClassID, ObjectID: 920201}
	root := &catalog.Relation{RelationKind: catalog.PartitionedRelation, Partition: &catalog.PartitionDefinition{}}
	intermediate := &catalog.Relation{RelationKind: catalog.PartitionedRelation, Partition: &catalog.PartitionDefinition{}, Membership: &catalog.PartitionMembership{Parent: parent}}
	leaf := &catalog.Relation{RelationKind: catalog.TableRelation, Membership: &catalog.PartitionMembership{Parent: parent}}
	plain := &catalog.Relation{RelationKind: catalog.TableRelation}
	foreign := &catalog.Relation{RelationKind: catalog.ForeignRelation, Membership: &catalog.PartitionMembership{Parent: parent}}
	inherited := &catalog.Relation{RelationKind: catalog.TableRelation, Membership: &catalog.PartitionMembership{Parent: parent}, Inheritance: &catalog.TableInheritance{}}
	unique := parser.AlterTableAction{Action: parser.AddUnique, Unique: &parser.UniqueConstraint{Columns: []parser.Identifier{{Text: "payload"}}}}
	primary := parser.AlterTableAction{Action: parser.AddUnique, Unique: &parser.UniqueConstraint{Primary: true, Columns: []parser.Identifier{{Text: "payload"}}}}
	using := parser.AlterTableAction{Action: parser.AddUsingIndex, UsingIndex: &parser.UsingIndexConstraint{Name: parser.Identifier{Text: "plu_idx"}, Index: parser.Identifier{Text: "plu_idx"}}}
	foreignKey := parser.AlterTableAction{Action: parser.AddForeignKey, ForeignKey: &parser.ForeignKeyConstraint{}}
	alter := func(actions ...parser.AlterTableAction) *parser.AlterTable {
		return &parser.AlterTable{Actions: actions}
	}
	replay := func(parser.Statement, *catalog.Relation) bool { return false }
	want := sqlstate.Error{Severity: "ERROR", SeverityUnlocalized: "ERROR", Code: "0A000", Message: "altering partition hierarchies is unsupported"}
	legal := []struct {
		name    string
		actions []parser.AlterTableAction
	}{
		{"unique", []parser.AlterTableAction{unique}},
		{"primary_key", []parser.AlterTableAction{primary}},
		{"using_index", []parser.AlterTableAction{using}},
		{"unique_and_using_index", []parser.AlterTableAction{unique, using}},
		{"two_unique", []parser.AlterTableAction{unique, primary}},
	}
	for _, tc := range legal {
		t.Run("accept_"+tc.name, func(t *testing.T) {
			statement := alter(tc.actions...)
			if !table.LeafUniqueAddActions(leaf, tc.actions) {
				t.Fatal("plain leaf key addition not recognized")
			}
			if err := ConsumerBoundary(catalog.Read{}, statement, leaf, replay); err != nil {
				t.Fatalf("leaf key addition refused: %v", err)
			}
		})
	}
	for _, tc := range []struct {
		name     string
		relation *catalog.Relation
	}{
		{"root", root},
		{"intermediate", intermediate},
		{"foreign_leaf", foreign},
		{"inherited_leaf", inherited},
	} {
		t.Run("relation_"+tc.name, func(t *testing.T) {
			actions := []parser.AlterTableAction{unique}
			if table.LeafUniqueAddActions(tc.relation, actions) {
				t.Fatal("non-plain-leaf relation admitted as local key")
			}
			diagnostic, ok := ConsumerBoundary(catalog.Read{}, alter(actions...), tc.relation, replay).(*sqlstate.Error)
			if !ok || *diagnostic != want {
				t.Fatalf("boundary = %#v, want %#v", diagnostic, want)
			}
		})
	}
	t.Run("plain_table", func(t *testing.T) {
		actions := []parser.AlterTableAction{unique}
		if table.LeafUniqueAddActions(plain, actions) {
			t.Fatal("ordinary table admitted as partition leaf")
		}
		if err := ConsumerBoundary(catalog.Read{}, alter(actions...), plain, replay); err != nil {
			t.Fatalf("ordinary table ALTER changed: %v", err)
		}
	})
	for _, tc := range []struct {
		name    string
		actions []parser.AlterTableAction
	}{
		{"non_key", []parser.AlterTableAction{foreignKey}},
		{"mixed_key_foreign", []parser.AlterTableAction{unique, foreignKey}},
		{"unique_missing_constraint", []parser.AlterTableAction{{Action: parser.AddUnique}}},
		{"using_index_missing_constraint", []parser.AlterTableAction{{Action: parser.AddUsingIndex}}},
		{"empty", nil},
	} {
		t.Run("refuse_"+tc.name, func(t *testing.T) {
			if table.LeafUniqueAddActions(leaf, tc.actions) {
				t.Fatal("non-key action list admitted as local key")
			}
			diagnostic, ok := ConsumerBoundary(catalog.Read{}, alter(tc.actions...), leaf, replay).(*sqlstate.Error)
			if !ok || *diagnostic != want {
				t.Fatalf("boundary = %#v, want %#v", diagnostic, want)
			}
		})
	}
}
