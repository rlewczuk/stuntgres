package schemacmds_test

import (
	"context"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"

	"stuntgres/internal/engine/analyze"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/core"
	"stuntgres/internal/engine/enginetest"
	"stuntgres/internal/engine/exec"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/extension"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/engine/routine"
	"stuntgres/internal/engine/stored"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqltype"
)

// Codec order is not SQL membership or declaration authority. Units that test
// released roles arrange their detached local copy by immutable declaration;
// ordinary members remain present after those roles.
func extensionOwnerRecipeOrder(record extension.OwnerRecord) extension.OwnerRecord {
	record.Members = slices.Clone(record.Members)
	slices.SortFunc(record.Members, func(a, b extension.MemberOwner) int {
		if a.Declaration == nil {
			if b.Declaration != nil {
				return 1
			}
			return strings.Compare(a.Kind+"\x00"+a.Name+"\x00"+a.Signature, b.Kind+"\x00"+b.Name+"\x00"+b.Signature)
		}
		if b.Declaration == nil {
			return -1
		}
		if version := strings.Compare(a.Version, b.Version); version != 0 {
			return version
		}
		if *a.Declaration < *b.Declaration {
			return -1
		}
		if *a.Declaration > *b.Declaration {
			return 1
		}
		return 0
	})
	return record
}

// Structural decoding and catalog/role admission are separate v3 boundaries;
// either must reject corrupt authority before any candidate is published.
func extensionOwnerAdmissionError(e *core.Engine, comment string) error {
	record, found, err := extension.DecodeOwners(comment)
	if err != nil {
		return err
	}
	if !found {
		return fmt.Errorf("owner metadata marker not recognized")
	}
	view := e.CatalogRead()
	_, err = extension.ImportOwners(context.Background(), view.WithState(catalog.CloneState(view.State())), e.Roles(), []extension.OwnerRecord{record})
	return err
}

func TestPgcryptoOwnerMetadata(t *testing.T) {
	e, ext := pgcryptoUnitInstalled(t)
	metadata, err := extension.OwnerMetadata(e.CatalogRead(), e.Roles(), ext)
	if err != nil {
		t.Fatal(err)
	}
	var records []extension.OwnerRecord
	_, err = parser.ParseWithOptions("CREATE EXTENSION pgcrypto;\n"+metadata, parser.Options{
		Context: context.Background(), StandardConformingStrings: true,
		LineComment: func(comment string, _ parser.Position) error {
			record, found, err := extension.DecodeOwners(comment)
			if err == nil && found {
				records = append(records, record)
			}
			return err
		},
	})
	expected := extension.OwnerRecord{Name: "pgcrypto", Schema: "public", Version: "1.4", Owner: "postgres", Present: true, Members: []extension.MemberOwner{
		{Kind: "procedure", Name: "digest", Signature: "pg_catalog.text, pg_catalog.text", Owner: "postgres"},
		{Kind: "procedure", Name: "digest", Signature: "pg_catalog.bytea, pg_catalog.text", Owner: "postgres"},
		{Kind: "procedure", Name: "hmac", Signature: "pg_catalog.text, pg_catalog.text, pg_catalog.text", Owner: "postgres"},
		{Kind: "procedure", Name: "hmac", Signature: "pg_catalog.bytea, pg_catalog.bytea, pg_catalog.text", Owner: "postgres"},
		{Kind: "procedure", Name: "crypt", Signature: "pg_catalog.text, pg_catalog.text", Owner: "postgres"},
		{Kind: "procedure", Name: "gen_salt", Signature: "pg_catalog.text", Owner: "postgres"},
		{Kind: "procedure", Name: "gen_salt", Signature: "pg_catalog.text, integer", Owner: "postgres"},
		{Kind: "procedure", Name: "encrypt", Signature: "pg_catalog.bytea, pg_catalog.bytea, pg_catalog.text", Owner: "postgres"},
		{Kind: "procedure", Name: "decrypt", Signature: "pg_catalog.bytea, pg_catalog.bytea, pg_catalog.text", Owner: "postgres"},
		{Kind: "procedure", Name: "encrypt_iv", Signature: "pg_catalog.bytea, pg_catalog.bytea, pg_catalog.bytea, pg_catalog.text", Owner: "postgres"},
		{Kind: "procedure", Name: "decrypt_iv", Signature: "pg_catalog.bytea, pg_catalog.bytea, pg_catalog.bytea, pg_catalog.text", Owner: "postgres"},
		{Kind: "procedure", Name: "gen_random_bytes", Signature: "integer", Owner: "postgres"},
		{Kind: "procedure", Name: "gen_random_uuid", Signature: "", Owner: "postgres"},
		{Kind: "procedure", Name: "fips_mode", Signature: "", Owner: "postgres"},
		{Kind: "procedure", Name: "armor", Signature: "pg_catalog.bytea", Owner: "postgres"},
		{Kind: "procedure", Name: "armor", Signature: "pg_catalog.bytea, pg_catalog.text[], pg_catalog.text[]", Owner: "postgres"},
		{Kind: "procedure", Name: "dearmor", Signature: "pg_catalog.text", Owner: "postgres"},
		{Kind: "procedure", Name: "pgp_armor_headers", Signature: "pg_catalog.text", Owner: "postgres"},
		{Kind: "procedure", Name: "pgp_sym_encrypt", Signature: "pg_catalog.text, pg_catalog.text", Owner: "postgres"},
		{Kind: "procedure", Name: "pgp_sym_encrypt", Signature: "pg_catalog.text, pg_catalog.text, pg_catalog.text", Owner: "postgres"},
		{Kind: "procedure", Name: "pgp_sym_decrypt", Signature: "pg_catalog.bytea, pg_catalog.text", Owner: "postgres"},
		{Kind: "procedure", Name: "pgp_sym_decrypt", Signature: "pg_catalog.bytea, pg_catalog.text, pg_catalog.text", Owner: "postgres"},
		{Kind: "procedure", Name: "pgp_sym_encrypt_bytea", Signature: "pg_catalog.bytea, pg_catalog.text", Owner: "postgres"},
		{Kind: "procedure", Name: "pgp_sym_encrypt_bytea", Signature: "pg_catalog.bytea, pg_catalog.text, pg_catalog.text", Owner: "postgres"},
		{Kind: "procedure", Name: "pgp_sym_decrypt_bytea", Signature: "pg_catalog.bytea, pg_catalog.text", Owner: "postgres"},
		{Kind: "procedure", Name: "pgp_sym_decrypt_bytea", Signature: "pg_catalog.bytea, pg_catalog.text, pg_catalog.text", Owner: "postgres"},
		{Kind: "procedure", Name: "pgp_pub_encrypt", Signature: "pg_catalog.text, pg_catalog.bytea", Owner: "postgres"},
		{Kind: "procedure", Name: "pgp_pub_encrypt_bytea", Signature: "pg_catalog.bytea, pg_catalog.bytea", Owner: "postgres"},
		{Kind: "procedure", Name: "pgp_pub_encrypt", Signature: "pg_catalog.text, pg_catalog.bytea, pg_catalog.text", Owner: "postgres"},
		{Kind: "procedure", Name: "pgp_pub_encrypt_bytea", Signature: "pg_catalog.bytea, pg_catalog.bytea, pg_catalog.text", Owner: "postgres"},
		{Kind: "procedure", Name: "pgp_pub_decrypt", Signature: "pg_catalog.bytea, pg_catalog.bytea", Owner: "postgres"},
		{Kind: "procedure", Name: "pgp_pub_decrypt_bytea", Signature: "pg_catalog.bytea, pg_catalog.bytea", Owner: "postgres"},
		{Kind: "procedure", Name: "pgp_pub_decrypt", Signature: "pg_catalog.bytea, pg_catalog.bytea, pg_catalog.text", Owner: "postgres"},
		{Kind: "procedure", Name: "pgp_pub_decrypt_bytea", Signature: "pg_catalog.bytea, pg_catalog.bytea, pg_catalog.text", Owner: "postgres"},
		{Kind: "procedure", Name: "pgp_pub_decrypt", Signature: "pg_catalog.bytea, pg_catalog.bytea, pg_catalog.text, pg_catalog.text", Owner: "postgres"},
		{Kind: "procedure", Name: "pgp_pub_decrypt_bytea", Signature: "pg_catalog.bytea, pg_catalog.bytea, pg_catalog.text, pg_catalog.text", Owner: "postgres"},
		{Kind: "procedure", Name: "pgp_key_id", Signature: "pg_catalog.bytea", Owner: "postgres"},
	}}
	for slot := range expected.Members {
		expected.Members[slot].Declaration = new(slot)
		expected.Members[slot].Version = "1.4"
		expected.Members[slot].Extension = "pgcrypto"
		expected.Members[slot].ACL = &extension.MemberACL{Entries: []extension.MemberGrant{}}
		expected.Members[slot].Schema = "public"
	}
	if len(records) == 1 {
		records[0] = extensionOwnerRecipeOrder(records[0])
	}
	if err != nil || len(records) != 1 || !reflect.DeepEqual(records[0], expected) {
		t.Fatal("owner metadata", records, err)
	}
}

func TestExtensionOwnerManifestAdmission(t *testing.T) {
	unaccent, _, unaccentExt := extensionUnitInstalled(t)
	intarray, intarrayExt, _ := intarrayUnitInstalled(t)
	crypto, cryptoExt := pgcryptoUnitInstalled(t)
	intagg, intaggExt := intaggUnitInstalled(t)
	fuzzyBase, _, fuzzyBaseExt := extensionVersionUnitInstalled(t, "1.1")
	fuzzyUpdated, _, fuzzyUpdatedExt := extensionVersionUnitInstalled(t, "1.2")
	for _, installed := range []struct {
		e   *core.Engine
		ext *catalog.Extension
	}{{unaccent, unaccentExt}, {intarray, intarrayExt}, {crypto, cryptoExt}, {intagg, intaggExt}, {fuzzyBase, fuzzyBaseExt}, {fuzzyUpdated, fuzzyUpdatedExt}} {
		metadata, err := extension.OwnerMetadata(installed.e.CatalogRead(), installed.e.Roles(), installed.ext)
		if err != nil {
			t.Fatal(err)
		}
		record, found, err := extension.DecodeOwners(strings.TrimPrefix(strings.TrimSpace(metadata), "-- "))
		if err != nil || !found {
			t.Fatal("valid manifest rejected", installed.ext.Name(), err)
		}
		record = extensionOwnerRecipeOrder(record)
		for _, kind := range []string{"version", "graph_only", "missing", "extra", "duplicate", "name", "signature", "foreign_procedure", "foreign_dictionary", "foreign_type", "owner", "dm_in_base"} {
			t.Run(record.Name+"/"+record.Version+"/"+kind, func(t *testing.T) {
				bad := record
				bad.Members = slices.Clone(record.Members)
				switch kind {
				case "version":
					bad.Version = "missing"
				case "graph_only":
					bad.Version = "1.0"
				case "dm_in_base":
					if record.Name != "fuzzystrmatch" || record.Version != "1.1" {
						return
					}
					bad.Members[0].Name = "daitch_mokotoff"
					bad.Members[0].Signature = "25"
				case "missing":
					bad.Members = bad.Members[1:]
				case "extra":
					bad.Members = append(bad.Members, bad.Members[0])
				case "duplicate":
					bad.Members[1] = bad.Members[0]
				case "name":
					selected := 0
					if bad.Members[selected].Kind != "procedure" {
						selected++
					}
					bad.Members[selected].Name = "unreplayed_label"
				case "signature":
					bad.Members[0].Signature = "17,25,25"
				case "foreign_procedure":
					bad.Members[0].Name = "unaccent"
					bad.Members[0].Signature = "25"
					if record.Name == "unaccent" {
						bad.Members[0].Name, bad.Members[0].Signature = "digest", "25,25"
					}
				case "foreign_dictionary":
					bad.Members[0].Kind, bad.Members[0].Name = "dictionary", "query_int"
				case "foreign_type":
					bad.Members[0].Kind, bad.Members[0].Name = "type", "unaccent"
				case "owner":
					bad.Members[0].Owner = ""
				}
				data, err := json.Marshal(bad)
				if err != nil {
					t.Fatal(err)
				}
				decoded, found, decodeErr := extension.DecodeOwners(extension.OwnersMarker + " " + base64.StdEncoding.EncodeToString(data))
				if !found {
					t.Fatal("owner marker not recognized")
				}
				if kind == "name" {
					// Labels are mutable; immutable declaration and exact replayed
					// identity are checked together by the controlled importer.
					if decodeErr != nil {
						t.Fatal("mutable label rejected by codec", decodeErr)
					}
					if _, err := extension.ImportOwners(context.Background(), catalog.NewRead(installed.e.CatalogRead().CatalogOwner(), catalog.CloneState(installed.e.CatalogRead().State())), installed.e.Roles(), []extension.OwnerRecord{decoded}); err == nil {
						t.Fatal("unreplayed label accepted by import", bad)
					}
				} else if decodeErr == nil {
					// A structurally valid symbolic identity/version is resolved
					// against the reconstructed cohort before any publication.
					if _, err := extension.ImportOwners(context.Background(), catalog.NewRead(installed.e.CatalogRead().CatalogOwner(), catalog.CloneState(installed.e.CatalogRead().State())), installed.e.Roles(), []extension.OwnerRecord{decoded}); err == nil {
						t.Fatal("foreign label accepted by import", bad)
					}
				}
			})
		}
	}
	extensionVersionOwnerImports(t)
}

func TestPgcryptoControlRemap(t *testing.T) {
	e, ext := pgcryptoUnitInstalled(t)
	before := e.CatalogRead()
	mapping := map[ids.ObjectAddress]ids.ObjectAddress{ext.Address(): {ClassID: ids.ExtensionClassID, ObjectID: 900000}}
	for i, address := range ext.Members {
		mapping[address] = ids.ObjectAddress{ClassID: ids.ProcedureClassID, ObjectID: ids.OID(900001 + i)}
	}
	next := catalog.CloneState(before.State())
	for address := range mapping {
		next.UnbindName(catalog.DescriptorNameKey(before.Get(address)))
		next.RemoveDescriptor(address)
	}
	for address, destination := range mapping {
		descriptor := enginetest.Must(extension.RemapDescriptor(t.Context(), before.Get(address), mapping))
		next.SetDescriptor(destination, descriptor)
		next.BindName(catalog.DescriptorNameKey(descriptor), destination)
	}
	view := e.Catalog.Read(next)
	remapped := next.MustExtension(mapping[ext.Address()])
	if err := (extension.CatalogProvider{Class: ids.ExtensionClassID}).Validate(view, remapped); err != nil {
		t.Fatal("remapped extension", err)
	}
	for i, original := range ext.Members {
		proc := next.MustProcedure(mapping[original])
		if err := (extension.CatalogProvider{Class: ids.ProcedureClassID}).Validate(view, proc); err != nil {
			t.Fatal("remapped procedure", err)
		}
		old := before.MustProcedure(original)
		if remapped.Members[i] != proc.Address() || proc.Extension != remapped.Address() || proc.Namespace() != old.Namespace() || proc.Owner != old.Owner || extension.PgcryptoProviderOf(proc) != extension.PgcryptoProviderOf(old) || proc.Signature != old.Signature || proc.Result != old.Result || proc.Strict != old.Strict || proc.Volatility != old.Volatility {
			t.Fatal("remapped member identity", proc)
		}
		if old.Address() != original || old.Extension != ext.Address() || ext.Members[i] != original {
			t.Fatal("source generation mutated")
		}
	}
	// Force actual provider relocation: source procedure addresses are absent
	// from the destination, so retag-before-reference-remap cannot resolve them.
	binder := enginetest.ExpressionBinder(t, context.Background(), e, sqltype.InputEnvironment{}, nil)
	literal := func(s string) parser.Expr {
		return parser.LiteralExpr{Value: parser.Value{Kind: parser.StringValue, Text: s}}
	}
	bound, err := binder.BindFunctionProvider(parser.FunctionExpr{
		Name: parser.ObjectName{Parts: []parser.Identifier{{Text: "hmac"}}},
		Args: []parser.Expr{literal("what do ya want for nothing?"), literal("Jefe"), literal("sha256")},
	})
	if err != nil {
		t.Fatal(err)
	}
	call := bound.(plan.InstalledCryptoExpr)
	address := ids.ObjectAddress{ClassID: ids.RelationClassID, ObjectID: 900010}
	consumer := &catalog.Relation{
		ObjectAddress: address,
		ColumnMeta: catalog.ColumnMetadata{
			Defaults: map[int32]catalog.ColumnDefault{1: {Expression: call, Dependencies: []ids.ObjectRef{call.Ref}}},
			Generations: map[int32]catalog.ColumnGeneration{2: {
				Kind: catalog.GenerationStored, Expression: call, Planned: call, Dependencies: []ids.ObjectRef{call.Ref},
			}},
		},
		SQLIndex: &catalog.IndexDefinition{Method: catalog.BtreeMethod, MethodOID: 403, Keys: []catalog.IndexKey{{Derived: &catalog.DerivedIndexKey{
			Definition: call, Execution: call, Dependencies: []ids.ObjectRef{call.Ref},
		}}}},
	}
	next.SetDescriptor(address, consumer)
	next.SetEpoch(next.Epoch() + 1)
	if err := stored.ReownExpressions(e.Catalog.Read(next), next, mapping, false, nil); err != nil {
		t.Fatal("relocated consumer", err)
	}
	relocated := next.MustRelation(address)
	assertCall := func(node expr.Expr) {
		t.Helper()
		actual := node.(plan.InstalledCryptoExpr)
		if actual.Ref.Address != mapping[call.Ref.Address] || actual.Ref.Epoch != next.Epoch() || !routine.SameRoutineDeclaration(next.MustProcedure(actual.Ref.Address), actual.Procedure) || actual.Procedure.Revision() != call.Procedure.Revision() {
			t.Fatal("stale relocated provider", actual.Ref)
		}
		if err := stored.ValidateInstalledCrypto(actual, view); err != nil {
			t.Fatal(err)
		}
		value, err := actual.Eval(pgcryptoProviderUnitContext(view))
		raw, _ := value.Binary()
		if err != nil || hex.EncodeToString([]byte(raw)) != "5bdcc146bf60754e6a042426089575c75a003f089d2739839dec58b964ec3843" {
			t.Fatal("relocated HMAC", raw, err)
		}
	}
	assertCall(relocated.ColumnMeta.Defaults[1].Expression)
	assertCall(relocated.ColumnMeta.Generations[2].Expression)
	assertCall(relocated.ColumnMeta.Generations[2].Planned)
	assertCall(relocated.SQLIndex.Keys[0].Derived.Definition)
	assertCall(relocated.SQLIndex.Keys[0].Derived.Execution)
	for _, dependency := range []ids.ObjectRef{
		relocated.ColumnMeta.Defaults[1].Dependencies[0],
		relocated.ColumnMeta.Generations[2].Dependencies[0],
		relocated.SQLIndex.Keys[0].Derived.Dependencies[0],
	} {
		if dependency.Address != mapping[call.Ref.Address] || dependency.Epoch != next.Epoch() {
			t.Fatal("stale consumer dependency", dependency)
		}
	}
	project := &plan.ProjectNode{
		QuerySchema: plan.QuerySchema{{Name: "hmac", Usage: call.ResultUsage()}},
		Child:       &plan.ValuesNode{}, Expressions: []expr.Expr{call},
	}
	ref := func(ref ids.ObjectRef) ids.ObjectRef {
		if target, ok := mapping[ref.Address]; ok {
			ref.Address = target
		}
		ref.Epoch = next.Epoch()
		return ref
	}
	mapper := &stored.ViewQueryRemapper{Catalog: view, Ref: ref, Type: func(typ *sqltype.Descriptor) *sqltype.Descriptor { return typ }, Procedure: extension.ProcedureRemapper(extension.DescriptorRemapper(t.Context(), mapping), nil, nil)}
	query, err := mapper.Nested(project)
	if err != nil {
		t.Fatal("relocated query", err)
	}
	assertCall(query.(*plan.ProjectNode).Expressions[0])
	if consumer.ColumnMeta.Defaults[1].Dependencies[0] != call.Ref || call.Procedure != before.Get(call.Ref.Address) {
		t.Fatal("source consumer mutated")
	}
	for _, name := range []string{"gen_random_bytes", "gen_random_uuid", "fips_mode"} {
		raw := parser.FunctionExpr{Name: parser.ObjectName{Parts: []parser.Identifier{{Text: "public"}, {Text: name}}}}
		if name == "gen_random_bytes" {
			raw.Args = []parser.Expr{parser.LiteralExpr{Value: parser.Value{Kind: parser.IntegerValue, Integer: 16}}}
		}
		node, err := binder.BindFunctionProvider(raw)
		if err != nil {
			t.Fatal(name, err)
		}
		original := node.(plan.InstalledCryptoExpr)
		project := &plan.ProjectNode{QuerySchema: plan.QuerySchema{{Name: "value", Usage: original.ResultUsage()}}, Child: &plan.ValuesNode{}, Expressions: []expr.Expr{original}}
		query, err := mapper.Nested(project)
		if err != nil {
			t.Fatal(name, err)
		}
		actual := query.(*plan.ProjectNode).Expressions[0].(plan.InstalledCryptoExpr)
		if actual.Ref.Address != mapping[original.Ref.Address] || actual.Ref.Epoch != next.Epoch() || !routine.SameRoutineDeclaration(next.MustProcedure(actual.Ref.Address), actual.Procedure) || actual.Procedure.Revision() != original.Procedure.Revision() || len(actual.Args) != len(original.Args) || actual.ResultUsage() != original.ResultUsage() || exec.PlannedVolatility(actual) != expr.Volatile || !analyze.ClosedPgcryptoDefault(actual) {
			t.Fatal("relocated random/FIPS recipe", name, actual)
		}
		if err := stored.ValidateInstalledCrypto(actual, view); err != nil {
			t.Fatal(name, err)
		}
		if original.Procedure != before.Get(original.Ref.Address) || original.Ref.Address == actual.Ref.Address {
			t.Fatal("source random/FIPS identity changed")
		}
	}
}
