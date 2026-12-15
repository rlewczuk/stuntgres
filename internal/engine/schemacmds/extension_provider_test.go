package schemacmds_test

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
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
	"stuntgres/internal/engine/extension"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/engine/schemacmds"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/engine/stored"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqlstate"
	"stuntgres/internal/sqltype"
)

func extensionUnitStage(t *testing.T, e *core.Engine, op *session.Operation) *core.CatalogStage {
	t.Helper()
	e.Mu.Lock()
	stage, err := schemacmds.StageExtensionLocked(&core.StatementScope{Op: op}, &parser.CreateExtension{Name: parser.Identifier{Text: "unaccent"}})
	e.Mu.Unlock()
	t.Cleanup(func() { e.DiscardCatalogStage(stage) })
	if err != nil {
		t.Fatal(err)
	}
	return stage
}

// Failed staging can still transfer an owned candidate. Disposal must occur
// after unlocking, and must make even an unpublished prefix unwritable.
func extensionUnitDiscardFailed(t *testing.T, e *core.Engine, stage *core.CatalogStage) {
	t.Helper()
	if !e.Mu.TryLock() {
		t.Fatal("failed extension candidate disposed with Engine.Mu held")
	}
	e.Mu.Unlock()
	e.DiscardCatalogStage(stage)
	if stage == nil {
		return
	}
	if stage.Lifecycle != core.CatalogDiscarded {
		t.Fatal("failed extension candidate was not discarded", stage.Lifecycle)
	}
	if stage.Create(&catalog.Extension{ObjectAddress: ids.ObjectAddress{ClassID: ids.ExtensionClassID, ObjectID: 999997}, ObjectName: "discarded_extension_probe"}) == nil {
		t.Fatal("discarded failed extension candidate accepted a creation")
	}
	namespace := *stage.Base.MustNamespace(ids.ObjectAddress{ClassID: ids.NamespaceClassID, ObjectID: ids.PublicNamespaceOID})
	namespace.ObjectRevision++
	if stage.Replace(&namespace) == nil {
		t.Fatal("discarded failed extension candidate accepted a replacement")
	}
}
func extensionUnitPublish(t *testing.T, e *core.Engine, op *session.Operation, stage *core.CatalogStage) {
	t.Helper()
	p, err := e.ValidateCatalogStage(context.Background(), stage)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.PublishCatalogOperation(op, nil, p, core.PublishToken{Epoch: stage.Base.Epoch()}); err != nil {
		t.Fatal(err)
	}
}
func extensionUnitInstalled(t *testing.T) (*core.Engine, *session.Operation, *catalog.Extension) {
	t.Helper()
	e := engine.New()
	op, done := enginetest.RoleOperation(t, e, "postgres")
	t.Cleanup(done)
	enginetest.RoleExecute(t, e, op, "CREATE EXTENSION unaccent")
	a := e.Catalog.State.NameAddress(ids.NameKey{ClassID: ids.ExtensionClassID, Name: "unaccent"})
	return e, op, e.Catalog.State.MustExtension(a)
}
func TestExtensionExpressionIdentity(t *testing.T) {
	e, op, ext := extensionUnitInstalled(t)
	b := enginetest.ExpressionBinder(t, context.Background(), e, sqltype.InputEnvironment{}, nil)
	raw := parser.FunctionExpr{Name: parser.ObjectName{Parts: []parser.Identifier{{Text: "unaccent"}}}, Args: []parser.Expr{parser.LiteralExpr{Value: parser.Value{Kind: parser.StringValue, Text: "Hôtel"}}}}
	node, err := b.BindFunctionProvider(raw)
	if err != nil {
		t.Fatal(err)
	}
	n := node.(plan.InstalledTextExpr)
	evaluation, scope := unaccentDictionaryContext(t, e, op)
	defer scope.Finish(context.Canceled)
	value, err := node.Eval(evaluation)
	text, _ := value.Text()
	if err != nil || text != "Hotel" || node.ResultUsage().Type.ID() != sqltype.Text || exec.PlannedVolatility(node) != expr.Stable {
		t.Fatal("typed stable evaluation", text, err)
	}
	if n.Procedure.Address() != ext.Members[1] || n.Ref.Address != ext.Members[1] {
		t.Fatal("captured provider identity")
	}
	refs, err := stored.ExpressionDependRefs(context.Background(), e.CatalogRead(), node)
	if err != nil || !reflect.DeepEqual(refs, []ids.ObjectAddress{n.Ref.Address}) {
		t.Fatal("procedure dependency", refs, err)
	}
	n.Arg = plan.LiteralExpr{Info: expr.Info{Usage: node.ResultUsage()}, Value: sqltype.Null(node.ResultUsage().Type)}
	value, err = n.Eval(evaluation)
	if err != nil || !value.IsNull() || value.Type() != node.ResultUsage().Type {
		t.Fatal("strict typed NULL", value, err)
	}
	retagged, _, err := stored.RetagTypes(e.CatalogRead(), node, func(d *sqltype.Descriptor) *sqltype.Descriptor { return d })
	if err != nil {
		t.Fatal(err)
	}
	value, err = retagged.Eval(evaluation)
	text, _ = value.Text()
	if err != nil || text != "Hotel" || retagged.ResultUsage() != node.ResultUsage() || exec.PlannedVolatility(retagged) != expr.Stable {
		t.Fatal("retagged provider consumer", text, err)
	}
	rendered, err := (stored.ScalarRenderer{}).SQL(context.Background(), e.CatalogRead(), node)
	if err != nil || !strings.Contains(rendered, "unaccent") {
		t.Fatal("stored renderer", rendered, err)
	}
	children := 0
	plan.ExpressionChildren(node, func(expr.Expr) { children++ })
	if children != 1 {
		t.Fatal("child traversal", children)
	}
	if err := scope.Finish(nil); err != nil {
		t.Fatal(err)
	}
	// An already bound call must not retain the original member's rules.
	view := e.CatalogRead()
	renamed := *view.MustTSDictionary(ext.Members[5])
	renamed.ObjectName = "dictionary_member"
	renamed.ObjectRevision++
	stage := e.BeginCatalogStage(view)
	defer e.DiscardCatalogStage(stage)
	if err := stage.Replace(&renamed); err != nil {
		t.Fatal(err)
	}
	extensionUnitPublish(t, e, op, stage)
	missingEvaluation, missingScope := unaccentDictionaryContext(t, e, op)
	defer missingScope.Finish(context.Canceled)
	_, err = node.Eval(missingEvaluation)
	err = missingScope.Finish(err)
	extensionUnitError(t, err, "42704")
	replacement, err := schemacmds.StageDictionaryDetached(e, op, &parser.CreateDictionary{
		Name: parser.ObjectName{Parts: []parser.Identifier{{Text: "unaccent"}}},
		Options: []parser.DictionaryOption{{
			CollationOption: parser.CollationOption{
				Name:   parser.Identifier{Text: "template"},
				Source: &parser.ObjectName{Parts: []parser.Identifier{{Text: "pg_catalog"}, {Text: "simple"}}},
			},
			Supplied: true,
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer e.DiscardCatalogStage(replacement)
	extensionUnitPublish(t, e, op, replacement)
	replacementEvaluation, replacementScope := unaccentDictionaryContext(t, e, op)
	defer replacementScope.Finish(context.Canceled)
	value, err = node.Eval(replacementEvaluation)
	text, _ = value.Text()
	if err != nil || text != "hôtel" || value.Type() != node.ResultUsage().Type {
		t.Fatal("current replacement dictionary provider", text, err)
	}
	if view.MustTSDictionary(ext.Members[5]).Name() != "unaccent" {
		t.Fatal("renaming changed captured catalog state")
	}
	if err := replacementScope.Finish(nil); err != nil {
		t.Fatal(err)
	}
}

func TestExtensionProviderConflicts(t *testing.T) {
	for _, kind := range []string{"procedure", "dictionary_procedure", "init", "lexize", "template", "dictionary"} {
		t.Run(kind, func(t *testing.T) {
			e := engine.New()
			op, done := enginetest.RoleOperation(t, e, "postgres")
			defer done()
			source := extensionUnitStage(t, e, op)
			extensionAddress, _ := source.NameBinding(ids.NameKey{ClassID: ids.ExtensionClassID, Name: "unaccent"})
			ext := source.Get(extensionAddress).(*catalog.Extension)
			if kind == "procedure" {
				enginetest.RoleExecute(t, e, op, "CREATE FUNCTION public.unaccent(text) RETURNS text LANGUAGE SQL AS 'SELECT $1'")
			} else if kind == "dictionary_procedure" {
				enginetest.RoleExecute(t, e, op, "CREATE FUNCTION public.unaccent(regdictionary,text) RETURNS text LANGUAGE SQL AS 'SELECT $2'")
			}
			loose := e.BeginCatalogStage(e.CatalogRead())
			defer e.DiscardCatalogStage(loose)
			var conflict catalog.Descriptor
			if kind == "procedure" || kind == "dictionary_procedure" {
				signature := catalog.ProcedureSignature("25")
				if kind == "dictionary_procedure" {
					signature = "3769,25"
				}
				conflict = e.CatalogRead().MustProcedure(e.CatalogRead().NameAddress(ids.NameKey{ClassID: ids.ProcedureClassID, Namespace: ext.TargetNamespace, Name: "unaccent", Signature: string(signature)}))
			} else if kind == "init" || kind == "lexize" {
				index := map[string]int{"init": 2, "lexize": 3}[kind]
				n := *source.Get(ext.Members[index]).(*catalog.Procedure)
				n.Extension = ids.ObjectAddress{}
				n.Dictionary = ids.ObjectAddress{}
				conflict = &n
				if err := loose.Create(conflict); err != nil {
					t.Fatal(err)
				}
			} else {
				templateSchema := "public"
				if kind == "dictionary" {
					templateSchema = "pg_catalog"
				}
				options := make([]parser.DictionaryOption, 2)
				for i, callback := range []string{"init", "lexize"} {
					name := parser.ObjectName{Parts: []parser.Identifier{{Text: "pg_catalog"}, {Text: "dsimple_" + callback}}}
					options[i] = parser.DictionaryOption{CollationOption: parser.CollationOption{Name: parser.Identifier{Text: callback}, Source: &name}, Supplied: true}
				}
				if err := extensionUnitExecute(t, e, op, &parser.CreateTemplate{Name: parser.ObjectName{Parts: []parser.Identifier{{Text: templateSchema}, {Text: "unaccent"}}}, Options: options}); err != nil {
					t.Fatal(err)
				}
				if kind == "dictionary" {
					template := parser.ObjectName{Parts: []parser.Identifier{{Text: "pg_catalog"}, {Text: "unaccent"}}}
					if err := extensionUnitExecute(t, e, op, &parser.CreateDictionary{Name: parser.ObjectName{Parts: []parser.Identifier{{Text: "public"}, {Text: "unaccent"}}}, Options: []parser.DictionaryOption{{CollationOption: parser.CollationOption{Name: parser.Identifier{Text: "template"}, Source: &template}, Supplied: true}}}); err != nil {
						t.Fatal(err)
					}
					conflict = e.CatalogRead().Get(e.CatalogRead().NameAddress(ids.NameKey{ClassID: ids.TSDictionaryClassID, Namespace: ext.TargetNamespace, Name: "unaccent"}))
				} else {
					conflict = e.CatalogRead().Get(e.CatalogRead().NameAddress(ids.NameKey{ClassID: ids.TSTemplateClassID, Namespace: ext.TargetNamespace, Name: "unaccent"}))
				}
			}
			if kind == "init" || kind == "lexize" {
				extensionUnitPublish(t, e, op, loose)
			}
			before := e.Catalog.State
			e.Mu.Lock()
			failed, err := schemacmds.StageExtensionLocked(&core.StatementScope{Op: op}, &parser.CreateExtension{Name: parser.Identifier{Text: "unaccent"}})
			e.Mu.Unlock()
			extensionUnitDiscardFailed(t, e, failed)
			var diagnostic *sqlstate.Error
			if !errors.As(err, &diagnostic) {
				t.Fatal("collision accepted", err)
			}
			want := "23505"
			if _, ok := conflict.(*catalog.Procedure); ok {
				want = "42723"
			}
			if diagnostic.Code != want || diagnostic.Context == "" {
				t.Fatal(diagnostic)
			}
			if kind == "init" || kind == "lexize" {
				name, args, line := "unaccent_init", "internal", 16
				if kind == "lexize" {
					name, args, line = "unaccent_lexize", "internal,internal,internal,internal", 21
				}
				context := fmt.Sprintf("SQL statement \"CREATE FUNCTION %s(%s)\n\tRETURNS internal\n\tAS '$libdir/unaccent', '%s'\n\tLANGUAGE C PARALLEL SAFE\"\nextension script file \"unaccent--1.1.sql\", near line %d", name, args, name, line)
				if diagnostic.Message != fmt.Sprintf(`function "%s" already exists with same argument types`, name) || diagnostic.Context != context {
					t.Fatal("helper diagnostics", diagnostic)
				}
			}
			if e.Catalog.State != before || e.Catalog.State.Get(conflict.Address()) != conflict || e.Catalog.State.NameAddress(ids.NameKey{ClassID: ids.ExtensionClassID, Name: "unaccent"}) != (ids.ObjectAddress{}) {
				t.Fatal("partial failed installation")
			}
		})
	}
}

func TestExtensionProviderPublication(t *testing.T) {
	for _, reason := range []string{"cancel", "epoch", "roles", "database", "namespace", "competing"} {
		t.Run(reason, func(t *testing.T) {
			e := engine.New()
			op, done := enginetest.RoleOperation(t, e, "postgres")
			defer done()
			scope, err := e.StartStatement(op)
			if err != nil {
				t.Fatal(err)
			}
			_, err = scope.Execute(&parser.CreateExtension{Name: parser.Identifier{Text: "unaccent"}}, 0, nil)
			if err != nil {
				scope.Finish(err)
				t.Fatal(err)
			}
			if e.Catalog.State.NameAddress(ids.NameKey{ClassID: ids.ExtensionClassID, Name: "unaccent"}) != (ids.ObjectAddress{}) {
				t.Fatal("private installation leaked")
			}
			if reason == "competing" {
				peer, peerDone := enginetest.RoleOperation(t, e, "postgres")
				defer peerDone()
				extensionUnitPublish(t, e, peer, extensionUnitStage(t, e, peer))
			}
			if reason == "cancel" {
				ctx, cancel := context.WithCancel(op.Context())
				op.Ctx = ctx
				cancel()
			}
			e.Mu.Lock()
			switch reason {
			case "epoch":
				e.Catalog.PublishLocked(catalog.CloneState(e.Catalog.State))
				e.Catalog.State.SetEpoch(e.Catalog.State.Epoch() + 1)
			case "roles":
				e.RoleStore.PublishLocked(e.RoleStore.Published.Advance())
			case "database":
				next := *e.Catalog.State.MustDatabase(catalog.CurrentDatabaseAddress)
				next.ObjectRevision++
				e.Catalog.PublishLocked(catalog.CloneState(e.Catalog.State))
				e.Catalog.State.SetDescriptor(catalog.CurrentDatabaseAddress, &next)
			case "namespace":
				a := ids.ObjectAddress{ClassID: ids.NamespaceClassID, ObjectID: ids.PublicNamespaceOID}
				next := *e.Catalog.State.MustNamespace(a)
				next.ObjectRevision++
				e.Catalog.PublishLocked(catalog.CloneState(e.Catalog.State))
				e.Catalog.State.SetDescriptor(a, &next)
			}
			e.Mu.Unlock()
			committed := e.Catalog.State
			failure := scope.Finish(nil)
			if failure == nil {
				t.Fatal("stale installation published")
			}
			if reason == "competing" {
				extensionUnitError(t, failure, "23505")
			}
			if e.Catalog.State != committed {
				t.Fatal("failed installation changed the committed catalog")
			}
		})
	}
	extensionLiveAuthorityFences(t)
}

func TestExtensionOwnerMetadata(t *testing.T) {
	e, _, ext := extensionUnitInstalled(t)
	encoded, err := extension.OwnerMetadata(e.CatalogRead(), e.Roles(), ext)
	if err != nil {
		t.Fatal(err)
	}
	record, recognized, err := extension.DecodeOwners(strings.TrimPrefix(strings.TrimSpace(encoded), "-- "))
	record = extensionOwnerRecipeOrder(record)
	if err != nil || !recognized || len(record.Members) != 6 || record.Owner != "postgres" {
		t.Fatal("owner record", record, recognized, err)
	}
	for i, declaration := range []int{0, 1, 2, 3, 4, 5} {
		if record.Members[i].Declaration == nil || *record.Members[i].Declaration != declaration || record.Members[i].Version != "1.1" || record.Members[i].Schema != "public" {
			t.Fatal("owner record lost immutable declaration/current schema", record.Members[i])
		}
	}
	for _, payload := range []string{`{}`, `{"name":null}`, `{"name":"unaccent","name":"unaccent"}`, `[]`} {
		_, recognized, err := extension.DecodeOwners(extension.OwnersMarker + " " + base64.StdEncoding.EncodeToString([]byte(payload)))
		if !recognized || err == nil {
			t.Fatal("invalid ownership metadata accepted", payload)
		}
	}
	for _, comment := range []string{"stuntgres-extension-owners-v1 YQ==", extension.OwnersMarker + " !!!!"} {
		if _, _, err := extension.DecodeOwners(comment); err == nil {
			t.Fatal("invalid marker/base64")
		}
	}
	if _, recognized, err := extension.DecodeOwners("ordinary SQL comment"); err != nil || recognized {
		t.Fatal("ordinary comment interpreted")
	}
	extensionOwnershipImportUnits(t)
}

// The registry holds the stock providers, which stage themselves; installed
// members hold that same stock provider, so member identity never depends on
// engine staging code.
func TestExtensionMembersHoldBareProviders(t *testing.T) {
	e := engine.New()
	op, done := enginetest.RoleOperation(t, e, "postgres")
	t.Cleanup(done)
	for _, tc := range []struct {
		name  string
		stock catalog.ExtensionImplementation
	}{{"tcn", extension.StockTcn}, {"moddatetime", extension.StockModdatetime}, {"tablefunc", extension.StockTablefunc}, {"amcheck", extension.StockAmcheck}, {"hstore", extension.StockHstore}, {"citext", extension.StockCitext}, {"cube", extension.StockCube}, {"earthdistance", extension.StockEarthdistance}, {"lo", extension.StockLo}, {"unaccent", extension.StockUnaccent}, {"intarray", extension.StockIntarray}, {"fuzzystrmatch", extension.StockFuzzystrmatch}, {"pg_trgm", extension.StockPgTrgm}, {"intagg", extension.StockIntagg}, {"pgcrypto", extension.StockPgcrypto}, {"pgrowlocks", extension.StockPgrowlocks}, {"uuid-ossp", extension.StockUUIDOssp}} {
		if registered, ok := e.Catalog.Extensions[tc.name].(extension.Installer); !ok || registered != tc.stock {
			t.Fatal("registered implementation is not the stock installer", tc.name)
		}
		e.Mu.Lock()
		stage, err := schemacmds.StageExtensionLocked(&core.StatementScope{Op: op}, &parser.CreateExtension{Name: parser.Identifier{Text: tc.name}})
		e.Mu.Unlock()
		defer e.DiscardCatalogStage(stage)
		if err != nil {
			t.Fatal(tc.name, err)
		}
		extensionUnitPublish(t, e, op, stage)
		view := e.CatalogRead()
		ext := view.MustExtension(view.NameAddress(ids.NameKey{ClassID: ids.ExtensionClassID, Name: tc.name}))
		if tc.stock == extension.StockLo {
			// The domain and companion retain type authority; lo_manage below
			// holds the same stock provider as its installed extension.
			if err := tc.stock.ValidateExtension(view, ext); err != nil {
				t.Fatal(err)
			}
			if len(ext.Members) != 3 {
				t.Fatal("lo declaration inventory", ext.Members)
			}
			for _, a := range ext.Members[:2] {
				d, ok := view.Get(a).(*catalog.Type)
				if !ok || d.Extension != ext.Address() {
					t.Fatal("invalid domain/companion member", a)
				}
			}
		}
		if tc.stock == extension.StockEarthdistance {
			if err := tc.stock.ValidateExtension(view, ext); err != nil {
				t.Fatal(err)
			}
		}
		members := 0
		for _, a := range ext.Members {
			var implementation catalog.ExtensionImplementation
			switch d := view.Get(a).(type) {
			case *catalog.Procedure:
				implementation = d.Implementation
			case *catalog.TSTemplate:
				implementation = d.Implementation
			case *catalog.TSDictionary:
				implementation = d.Implementation
			default:
				continue
			}
			members++
			if implementation != tc.stock {
				t.Fatal("member does not hold the bare stock provider", tc.name, a)
			}
		}
		if members == 0 {
			t.Fatal("no implementation-bearing members", tc.name)
		}
	}
}

func TestExtensionProviderRelabelIdentity(t *testing.T) {
	e, _, ext := extensionUnitInstalled(t)
	view := e.CatalogRead()
	for slot, want := range []string{"unaccent", "unaccent", "unaccent_init", "unaccent_lexize"} {
		t.Run(fmt.Sprint(slot), func(t *testing.T) {
			original := view.MustProcedure(ext.Members[slot])
			if symbol, err := extension.ProcedureSymbol(view, original); err != nil || symbol != want {
				t.Fatal("invalid relabel baseline", symbol, err)
			}
			renamed := *original
			renamed.ObjectName = "relabeled_" + want
			renamed.ObjectNamespace = ids.ObjectAddress{ClassID: ids.NamespaceClassID, ObjectID: ids.PGCatalogNamespaceOID}
			state := catalog.CloneState(view.State())
			state.UnbindName(catalog.DescriptorNameKey(original))
			state.SetDescriptor(renamed.Address(), &renamed)
			state.BindName(catalog.DescriptorNameKey(&renamed), renamed.Address())
			current := e.Catalog.Read(state)
			if symbol, err := extension.ProcedureSymbol(current, &renamed); err != nil || symbol != want {
				t.Fatal(symbol, err)
			}
			if err := (extension.CatalogProvider{Class: ids.ProcedureClassID}).Validate(current, &renamed); err != nil {
				t.Fatal("relabel rejected", err)
			}
			copy := *ext
			copy.Members = slices.Clone(ext.Members)
			if err := extension.StockUnaccent.ValidateExtension(current, &copy); err != nil {
				t.Fatal("equivalent detached manifest rejected", err)
			}
			forged := *copy.Installation
			forged.Members = slices.Clone(forged.Members)
			forged.Members[0], forged.Members[1] = forged.Members[1], forged.Members[0]
			copy.Installation = &forged
			if err := extension.StockUnaccent.ValidateExtension(current, &copy); err == nil {
				t.Fatal("reordered manifest accepted")
			}
			detached := renamed
			detached.Extension = ids.ObjectAddress{}
			detachedExt := *ext
			detachedExt.Members = slices.Delete(slices.Clone(ext.Members), slot, slot+1)
			state.SetDescriptor(detachedExt.Address(), &detachedExt)
			state.SetDescriptor(detached.Address(), &detached)
			if err := (extension.CatalogProvider{Class: ids.ProcedureClassID}).Validate(current, &detached); err != nil {
				t.Fatal("incumbent detached metadata rejected", err)
			}
			if symbol, err := extension.ProcedureSymbol(current, &detached); err != nil || symbol != want {
				t.Fatal("genuine detached provider lost immutable capability", symbol, err)
			}
			detached.Strict = !detached.Strict
			if err := (extension.CatalogProvider{Class: ids.ProcedureClassID}).Validate(current, &detached); err == nil {
				t.Fatal("forged detached declaration accepted")
			}
			if view.Get(original.Address()) != original || ext.TargetNamespace != original.Namespace() {
				t.Fatal("source installation mutated")
			}
		})
	}
}
