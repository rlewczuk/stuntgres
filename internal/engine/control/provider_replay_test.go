package control

import (
	"bytes"
	"context"
	"slices"
	"strings"
	"testing"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/catalogreplace"
	"stuntgres/internal/engine/dump"
	"stuntgres/internal/engine/extension"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/routine"
	"stuntgres/internal/engine/stored"
	"stuntgres/internal/sqltype"
)

func replayProvider(schema, name, destinationSchema, destinationName string) providerReplay {
	return providerReplay{original: providerKey{schema, name, "23"}, current: providerKey{destinationSchema, destinationName, "23"}, arguments: "integer"}
}

func TestProviderReplayVacatedDestination(t *testing.T) {
	a := replayProvider("public", "a", "public", "b")
	b := replayProvider("public", "b", "other", "b")
	statements, err := planProviderReplay([]providerReplay{a, b})
	want := []string{
		"ALTER FUNCTION \"public\".\"b\"(integer) SET SCHEMA \"other\";\n",
		"ALTER FUNCTION \"public\".\"a\"(integer) RENAME TO \"b\";\n",
	}
	if err != nil || !slices.Equal(statements, want) {
		t.Fatalf("replay=%q, %v; want %q", statements, err, want)
	}
	reversed, err := planProviderReplay([]providerReplay{b, a})
	if err != nil || !slices.Equal(statements, reversed) {
		t.Fatalf("input order changed replay: %q, %v", reversed, err)
	}
}

func TestProviderReplayCycleAndOwnerLast(t *testing.T) {
	encrypt := replayProvider("public", "encrypt", "public", "decrypt")
	decrypt := replayProvider("public", "decrypt", "public", "encrypt")
	decrypt.ownerChanged = true
	decrypt.owner = "recipient"
	reserved := replayProvider("public", "__stuntgres_routine_1", "public", "__stuntgres_routine_1")
	got, err := planProviderReplay([]providerReplay{encrypt, reserved, decrypt})
	want := []string{
		"ALTER FUNCTION \"public\".\"decrypt\"(integer) RENAME TO \"__stuntgres_routine_2\";\n",
		"ALTER FUNCTION \"public\".\"encrypt\"(integer) RENAME TO \"decrypt\";\n",
		"ALTER FUNCTION \"public\".\"__stuntgres_routine_2\"(integer) RENAME TO \"encrypt\";\n",
		"ALTER FUNCTION \"public\".\"encrypt\"(integer) OWNER TO \"recipient\";\n",
	}
	if err != nil || !slices.Equal(got, want) {
		t.Fatalf("replay=%q, %v; want %q", got, err, want)
	}
}

func TestProviderReplayMoveBeforeRename(t *testing.T) {
	mover := replayProvider("source", "old", "target", "new")
	stationary := replayProvider("source", "new", "source", "new")
	got, err := planProviderReplay([]providerReplay{mover, stationary})
	want := []string{
		"ALTER FUNCTION \"source\".\"old\"(integer) SET SCHEMA \"target\";\n",
		"ALTER FUNCTION \"target\".\"old\"(integer) RENAME TO \"new\";\n",
	}
	if err != nil || !slices.Equal(got, want) {
		t.Fatalf("replay=%q, %v; want %q", got, err, want)
	}
}

func TestProviderReplayRejectsCorruptKeys(t *testing.T) {
	a := replayProvider("public", "a", "public", "b")
	b := replayProvider("public", "b", "public", "b")
	duplicateSource := replayProvider("public", "a", "public", "c")
	for _, providers := range [][]providerReplay{{a, a}, {a, b}, {a, duplicateSource}} {
		if _, err := planProviderReplay(providers); err == nil {
			t.Fatal("corrupt provider keys accepted")
		}
	}
}

func TestProviderReplayUnchangedAndOwnerOnly(t *testing.T) {
	p := replayProvider("pg_catalog", "abs", "pg_catalog", "abs")
	got, err := planProviderReplay([]providerReplay{p})
	if err != nil || len(got) != 0 {
		t.Fatalf("unchanged replay=%q, %v", got, err)
	}
	p.ownerChanged = true
	p.owner = "quoted\"recipient"
	got, err = planProviderReplay([]providerReplay{p})
	if err != nil || len(got) != 1 || got[0] != "ALTER FUNCTION \"pg_catalog\".\"abs\"(integer) OWNER TO \"quoted\"\"recipient\";\n" {
		t.Fatalf("owner replay=%q, %v", got, err)
	}
	// Overloads occupy different keys and cannot force unnecessary temporary SQL.
	other := p
	other.ownerChanged = false
	other.original.signature = catalog.ProcedureSignature("20")
	other.current = other.original
	got, err = planProviderReplay([]providerReplay{other, p})
	if err != nil || len(got) != 1 {
		t.Fatalf("overload replay=%q, %v", got, err)
	}
}

func TestProviderReplaySymbolicOverloadOrdering(t *testing.T) {
	for _, tc := range []struct {
		name       string
		signatures [2]catalog.ProcedureSignature
	}{
		{"source", [2]catalog.ProcedureSignature{"30000", "30001"}},
		{"remapped", [2]catalog.ProcedureSignature{"90001", "30000"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			providers := []providerReplay{
				{original: providerKey{"source", "overloaded", tc.signatures[0]}, current: providerKey{"target", "overloaded", tc.signatures[0]}, arguments: `"source"."alpha"`},
				{original: providerKey{"source", "overloaded", tc.signatures[1]}, current: providerKey{"target", "overloaded", tc.signatures[1]}, arguments: `"source"."beta"`},
			}
			want := []string{
				"ALTER FUNCTION \"source\".\"overloaded\"(\"source\".\"alpha\") SET SCHEMA \"target\";\n",
				"ALTER FUNCTION \"source\".\"overloaded\"(\"source\".\"beta\") SET SCHEMA \"target\";\n",
			}
			for range 2 {
				got, err := planProviderReplay(providers)
				if err != nil || !slices.Equal(got, want) {
					t.Fatalf("symbolic overload replay=%q, %v; want %q", got, err, want)
				}
				for _, provider := range providers {
					if provider.original.schema != "source" || provider.current.schema != "target" {
						t.Fatal("planning mutated captured provider identities")
					}
				}
				slices.Reverse(providers)
			}
		})
	}
}

func TestProviderReplayEmissionPrerequisites(t *testing.T) {
	var out bytes.Buffer
	ctx := context.Background()
	source, _, _, _ := fdwUnitSource()
	s := &dumpScript{Capture: &Capture{
		captureReads:     captureReads{catalog: source.Catalog, originalCatalog: source.OriginalCatalog},
		captureObjects:   captureObjects{views: []ownedStatement{{"postgres", "CREATE EXTENSION dependency;\n"}, {"postgres", "CREATE EXTENSION dependent;\n"}}},
		capturePositions: capturePositions{viewIndices: map[ids.OID]int{10: 0, 20: 1}},
	}, events: dumpEvents{order: []dump.Event{{OID: 10}, {OID: 20}, {OID: 30}}}, installation: dumpInstallation{extensionMetadata: map[ids.OID]string{10: "", 20: ""}, statements: []string{"CREATE EXTENSION dependency;\n", "CREATE EXTENSION dependent;\n", "ALTER FUNCTION public.digest(text,text) RENAME TO digest_new;\n"}, metadata: []string{"-- dependency owners\n", "-- dependent owners\n"}}}
	w := &dumpWriter{ctx: ctx, dst: &out}
	if err := emitDumpProviderReplay(ctx, s, w); err != nil {
		t.Fatal(err)
	}
	if err := emitDumpDeclaration(ctx, s, w, dump.Event{OID: 10}); err != nil {
		t.Fatal(err)
	}
	if err := emitDumpInstallationCompletion(ctx, s, w); err != nil {
		t.Fatal(err)
	}
	text := out.String()
	dependency := strings.Index(text, "CREATE EXTENSION dependency;")
	dependent := strings.Index(text, "CREATE EXTENSION dependent;")
	alter := strings.Index(text, "ALTER FUNCTION")
	owners := strings.Index(text, "-- dependency owners")
	if dependency < 0 || dependent <= dependency || alter <= dependent || owners <= alter || strings.Count(text, "CREATE EXTENSION dependency;") != 1 {
		t.Fatalf("wrong provider prerequisite/metadata ordering: %s", text)
	}
	// No provider changes means this section writes no bytes at all.
	s.installation.statements = nil
	out.Reset()
	if err := emitDumpProviderReplay(ctx, s, w); err != nil || out.Len() != 0 {
		t.Fatalf("unchanged stream affected: %q, %v", out.String(), err)
	}
}

func TestProviderReplayInstalledTypeOrdering(t *testing.T) {
	for _, cycle := range []bool{false, true} {
		name := "independent_moves"
		schedule := "ALTER TYPE isbn_src.ean13 SET SCHEMA isbn_dst;\n" +
			"ALTER TYPE isbn_dst.ean13 RENAME TO moved_e;\n" +
			"ALTER TYPE isbn_src.isbn SET SCHEMA isbn_dst;\n" +
			"ALTER TYPE isbn_dst.isbn RENAME TO moved_v;\n"
		argument := "isbn_dst.moved_v"
		if cycle {
			name = "canonical_name_cycle"
			schedule = "ALTER TYPE isbn_src.ean13 RENAME TO parked;\n" +
				"ALTER TYPE isbn_src.isbn RENAME TO ean13;\n" +
				"ALTER TYPE isbn_src.parked RENAME TO isbn;\n"
			argument = "isbn_src.ean13"
		}
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			var out bytes.Buffer
			alter := "ALTER FUNCTION isbn_src.isn_out(" + argument + ") RENAME TO moved_output;\n"
			source, _, _, _ := fdwUnitSource()
			s := &dumpScript{Capture: &Capture{
				captureReads:     captureReads{catalog: source.Catalog, originalCatalog: source.OriginalCatalog},
				captureObjects:   captureObjects{views: []ownedStatement{{"postgres", "CREATE EXTENSION isn SCHEMA isbn_src;\n"}}},
				capturePositions: capturePositions{viewIndices: map[ids.OID]int{10: 0}},
			}, events: dumpEvents{order: []dump.Event{{OID: 10}}}, installation: dumpInstallation{extensionMetadata: map[ids.OID]string{10: ""}, statements: []string{"CREATE EXTENSION isn SCHEMA isbn_src;\n", schedule, alter}, metadata: []string{"-- member owners\n"}}}
			w := &dumpWriter{ctx: ctx, dst: &out}
			if err := emitDumpProviderReplay(ctx, s, w); err != nil {
				t.Fatal(err)
			}
			if err := emitDumpDeclaration(ctx, s, w, dump.Event{OID: 10}); err != nil {
				t.Fatal(err)
			}
			if err := emitDumpInstallationCompletion(ctx, s, w); err != nil {
				t.Fatal(err)
			}
			text := out.String()
			want := "CREATE EXTENSION isn SCHEMA isbn_src;\n" + schedule + alter + "-- member owners\n"
			if !strings.HasSuffix(text, want) || strings.Count(text, schedule) != 1 || strings.Count(text, "CREATE EXTENSION") != 1 {
				t.Fatalf("early replay must install, relocate both scalars, alter codecs, then apply metadata exactly once: %q", text)
			}
			// The unified installation phase is the sole declaration/type owner.
			// Ordinary events cannot reconstruct a second baseline or replay the
			// identity schedule again.
			out.Reset()
			if err := emitDumpDeclaration(ctx, s, w, dump.Event{OID: 10}); err != nil {
				t.Fatal(err)
			}
			if out.Len() != 0 {
				t.Fatalf("ordinary event duplicated installed identities: %q", out.String())
			}
			s.installation.statements = nil
			if err := emitDumpProviderReplay(ctx, s, w); err != nil || out.Len() != 0 {
				t.Fatal("unexpected idle replay emission", err)
			}
		})
	}
}

func TestProviderReplayRejectsExplicitACL(t *testing.T) {
	source, _, _, _ := fdwUnitSource()
	var p *catalog.Procedure
	for _, seed := range routine.BuiltinProcedures(source.Bootstrap) {
		if seed.Name() == "abs" && seed.Signature == "23" {
			copy := seed
			p = &copy
			break
		}
	}
	if p == nil {
		t.Fatal("released abs(integer) missing")
	}
	p.ACL.Explicit = true
	source.State.SetDescriptor(p.Address(), p)
	source.State.BindName(catalog.DescriptorNameKey(p), p.Address())
	c := &dumpCollection{Capture: &Capture{captureReads: captureReads{catalog: source.Catalog, domainRoles: source.DomainRoles}}, source: source}
	if err := c.collectProvider(p); err != nil || len(c.providerReplays) != 1 {
		t.Fatalf("valid explicit ACL provider capture=%v", err)
	}
	if c.providerReplays[0].current.name != "abs" {
		t.Fatal("ACL capture changed provider identity")
	}
	broken := *p
	broken.ObjectNamespace = ids.ObjectAddress{ClassID: ids.NamespaceClassID, ObjectID: 999999}
	if err := c.collectProvider(&broken); err == nil || err.Error() != "stuntgres: missing provider namespace" {
		t.Fatalf("provider validation lost: %v", err)
	}
}

func TestProviderReplayBlockedIntermediateKeys(t *testing.T) {
	mover := replayProvider("source", "old", "target", "new")
	sourceBlocker := replayProvider("source", "new", "source", "new")
	targetBlocker := replayProvider("target", "old", "target", "old")
	got, err := planProviderReplay([]providerReplay{targetBlocker, mover, sourceBlocker})
	want := []string{
		"ALTER FUNCTION \"source\".\"old\"(integer) RENAME TO \"__stuntgres_routine_1\";\n",
		"ALTER FUNCTION \"source\".\"__stuntgres_routine_1\"(integer) SET SCHEMA \"target\";\n",
		"ALTER FUNCTION \"target\".\"__stuntgres_routine_1\"(integer) RENAME TO \"new\";\n",
	}
	if err != nil || !slices.Equal(got, want) {
		t.Fatalf("blocked intermediate replay=%q, %v; want %q", got, err, want)
	}
}

func TestProviderReplayRemapKeepsVacatedNames(t *testing.T) {
	source, _, _, _ := fdwUnitSource()
	var original *catalog.Procedure
	for _, seed := range routine.BuiltinProcedures(source.Bootstrap) {
		if seed.Name() == "abs" && seed.Signature == "23" {
			p := seed
			original = &p
			break
		}
	}
	if original == nil {
		t.Fatal("released abs(integer) missing")
	}
	source.State.SetDescriptor(original.Address(), original)
	source.State.BindName(catalog.DescriptorNameKey(original), original.Address())
	source.State.SetProcedureNames(catalog.RebuildProcedureNames(source.State.Descriptors()))
	next := catalog.CloneState(source.State)
	renamed := *original
	renamed.ObjectName = "current_abs"
	renamed.ObjectNamespace = ids.ObjectAddress{ClassID: ids.NamespaceClassID, ObjectID: ids.PublicNamespaceOID}
	next.UnbindName(catalog.DescriptorNameKey(original))
	next.SetDescriptor(renamed.Address(), &renamed)
	next.BindName(catalog.DescriptorNameKey(&renamed), renamed.Address())
	edit := catalog.ProcedureIndexEdit{Index: next.ProcedureNames()}
	edit.Replace(original, &renamed)
	next.SetProcedureNames(edit.Index)
	movedNamespace := ids.ObjectAddress{ClassID: ids.NamespaceClassID, ObjectID: 940000}
	mapping := map[ids.ObjectAddress]ids.ObjectAddress{renamed.Namespace(): movedNamespace}
	if err := catalogreplace.RemapReplacementIdentities(source.Catalog, next, nil, mapping, nil, nil, nil); err != nil {
		t.Fatal(err)
	}
	if !next.HasProviderProcedureOverride("abs") || !next.HasProviderProcedureOverride("current_abs") {
		t.Fatal("remap reopened released-name registry fallback")
	}
	selected := next.ProceduresNamed(movedNamespace, "current_abs")
	if len(selected) != 1 || selected[0] != renamed.Address() {
		t.Fatal("remapped provider is not discoverable", selected)
	}
	if len(next.ProceduresNamed(original.Namespace(), "abs")) != 0 {
		t.Fatal("vacated provider spelling was resurrected")
	}
	if source.State.HasProviderProcedureOverride("abs") {
		t.Fatal("replacement changed retained source discovery")
	}
}

func TestProviderReplayInternalIdentityArguments(t *testing.T) {
	source, _, _, _ := fdwUnitSource()
	var internal *catalog.Type
	for _, typ := range sqltype.Builtins() {
		if typ.ID() == 2281 {
			internal = &catalog.Type{SQLType: typ, ObjectNamespace: fdwUnitAddress(ids.NamespaceClassID, ids.PGCatalogNamespaceOID), ObjectRevision: 1, Owner: source.Bootstrap}
			break
		}
	}
	if internal == nil {
		t.Fatal("released internal type missing")
	}
	source.State.SetDescriptor(internal.Address(), internal)
	source.State.BindName(catalog.DescriptorNameKey(internal), internal.Address())
	var handler *catalog.Procedure
	for _, seed := range routine.NativeAccessMethodProcedures(source.Bootstrap) {
		if seed.Name() == "bthandler" {
			copy := seed
			handler = &copy
			break
		}
	}
	if handler == nil {
		t.Fatal("native bthandler declaration missing")
	}
	recipient, ok := source.DomainRoles.Lookup("pg_monitor")
	if !ok {
		t.Fatal("predefined owner fixture missing")
	}
	handler.Owner = recipient.Ref
	source.State.SetDescriptor(handler.Address(), handler)
	source.State.BindName(catalog.DescriptorNameKey(handler), handler.Address())
	collection := &dumpCollection{Capture: &Capture{captureReads: captureReads{catalog: source.Catalog, domainRoles: source.DomainRoles}}, source: source}
	if err := collectProcedureDump(context.Background(), collection, handler.Address(), handler); err != nil {
		t.Fatal(err)
	}
	statements, err := planProviderReplay(collection.providerReplays)
	want := []string{"ALTER FUNCTION \"pg_catalog\".\"bthandler\"(pg_catalog.internal) OWNER TO \"pg_monitor\";\n"}
	if err != nil || !slices.Equal(statements, want) {
		t.Fatalf("internal identity replay=%q, %v; want %q", statements, err, want)
	}
	// Identity spelling is symbolic, but cannot fall back to an unverified
	// numeric type OID when its catalog descriptor is absent.
	missing := catalog.CloneState(source.State)
	missing.RemoveDescriptor(internal.Address())
	missingSource := source
	missingSource.State = missing
	missingSource.Catalog = source.Catalog.WithState(missing)
	broken := &dumpCollection{Capture: &Capture{captureReads: captureReads{catalog: missingSource.Catalog, domainRoles: source.DomainRoles}}, source: missingSource}
	if err := collectProcedureDump(context.Background(), broken, handler.Address(), handler); err == nil || err.Error() != "stuntgres: missing provider argument type" {
		t.Fatalf("missing internal identity accepted: %v", err)
	}
	if len(broken.providerReplays) != 0 {
		t.Fatal("missing identity entered replay")
	}
}

func TestProviderReplayMetadataFinalIdentityAndOwner(t *testing.T) {
	a := replayProvider("public", "a", "public", "b")
	b := replayProvider("public", "b", "public", "a")
	a.parallel, a.cost, a.rows = 'r', 9.25, 23
	a.ownerChanged, a.owner = true, "recipient"
	got, err := planProviderReplay([]providerReplay{a, b})
	if err != nil {
		t.Fatal(err)
	}
	wantSuffix := []string{
		"ALTER FUNCTION \"public\".\"b\"(integer) PARALLEL RESTRICTED;\n",
		"ALTER FUNCTION \"public\".\"b\"(integer) COST 9.25;\n",
		"ALTER FUNCTION \"public\".\"b\"(integer) ROWS 23;\n",
		"ALTER FUNCTION \"public\".\"b\"(integer) OWNER TO \"recipient\";\n",
	}
	if len(got) != 7 || !slices.Equal(got[3:], wantSuffix) {
		t.Fatalf("metadata did not follow complete collision replay before owner transfer: %q", got)
	}
	if a.original.name != "a" || a.current.name != "b" {
		t.Fatal("planner mutated captured provider")
	}
}

func TestProviderReplayCanonicalMetadataCapture(t *testing.T) {
	source, _, _, _ := fdwUnitSource()
	for _, seed := range routine.BuiltinProcedures(source.Bootstrap) {
		if seed.Name() != "abs" || seed.Signature != "23" {
			continue
		}
		original := seed
		source.State.SetDescriptor(original.Address(), &original)
		source.State.BindName(catalog.DescriptorNameKey(&original), original.Address())
		c := &dumpCollection{Capture: &Capture{captureReads: captureReads{catalog: source.Catalog, domainRoles: source.DomainRoles}}, source: source}
		if err := collectProcedureDump(context.Background(), c, original.Address(), &original); err != nil {
			t.Fatal(err)
		}
		unchanged, err := planProviderReplay(c.providerReplays)
		if err != nil || len(unchanged) != 0 {
			t.Fatalf("seed cost became a patch: %q, %v", unchanged, err)
		}
		patched := original
		patched.Parallel, patched.Cost = 'r', 9
		source.State.SetDescriptor(patched.Address(), &patched)
		c.providerReplays = nil
		if err := collectProcedureDump(context.Background(), c, patched.Address(), &patched); err != nil {
			t.Fatal(err)
		}
		got, err := planProviderReplay(c.providerReplays)
		want := []string{
			"ALTER FUNCTION \"pg_catalog\".\"abs\"(integer) PARALLEL RESTRICTED;\n",
			"ALTER FUNCTION \"pg_catalog\".\"abs\"(integer) COST 9;\n",
		}
		if err != nil || !slices.Equal(got, want) {
			t.Fatalf("canonical capture=%q, %v", got, err)
		}
		if original.Parallel != 0 || original.Cost != routine.BuiltinRoutineCost(original.Builtin) {
			t.Fatal("capture changed original declaration")
		}
		return
	}
	t.Fatal("released abs(integer) missing")
}

func TestProviderReplayNativeIndexCanonicalMetadata(t *testing.T) {
	source, _, _, _ := fdwUnitSource()
	catalog.InstallBuiltinTypes(source.State, sqltype.Builtins(), source.Bootstrap)
	seeds := routine.NativeAccessMethodProcedures(source.Bootstrap)
	if len(seeds) != 30 { // Seven handlers, four BRIN and nineteen GIN operations.
		t.Fatal("incomplete native index declarations", len(seeds))
	}
	for _, seed := range seeds {
		t.Run(seed.Name(), func(t *testing.T) {
			original := seed
			if original.Parallel != 0 {
				t.Fatal("intrinsic SAFE default became an explicit override", original.Name())
			}
			capture := func(p *catalog.Procedure) []string {
				t.Helper()
				source.State.SetDescriptor(p.Address(), p)
				source.State.BindName(catalog.DescriptorNameKey(p), p.Address())
				c := &dumpCollection{Capture: &Capture{captureReads: captureReads{catalog: source.Catalog, domainRoles: source.DomainRoles}}, source: source}
				if err := collectProcedureDump(context.Background(), c, p.Address(), p); err != nil {
					t.Fatal(err)
				}
				statements, err := planProviderReplay(c.providerReplays)
				if err != nil {
					t.Fatal(err)
				}
				return statements
			}
			if got := capture(&original); len(got) != 0 {
				t.Fatal("canonical native metadata emitted repairs", got)
			}
			for _, change := range []struct {
				parallel byte
				keyword  string
			}{{'r', "RESTRICTED"}, {'u', "UNSAFE"}, {'s', "SAFE"}} {
				patched := original
				patched.Parallel = change.parallel
				got := capture(&patched)
				if len(got) != 1 || !strings.HasPrefix(got[0], "ALTER FUNCTION \"pg_catalog\"."+catalog.QuoteIdentifier(original.Name())+"(") || !strings.HasSuffix(got[0], ") PARALLEL "+change.keyword+";\n") {
					t.Fatal("genuine native parallel override lost", change, got)
				}
				if original.Parallel != 0 {
					t.Fatal("override mutated intrinsic seed metadata")
				}
			}
			if got := capture(&original); len(got) != 0 {
				t.Fatal("restored canonical seed retained overrides", got)
			}
		})
	}
}

func TestProviderReplayPLHandlerMetadata(t *testing.T) {
	source, _, _, _ := fdwUnitSource()
	catalog.InstallBuiltinTypes(source.State, sqltype.Builtins(), source.Bootstrap)
	owner := *source.Catalog.CatalogOwner()
	owner.Extensions = map[string]catalog.ExtensionImplementation{"plpgsql": extension.StockPLpgSQL}
	owner.Providers = map[ids.OID]catalog.Provider{
		ids.ProcedureClassID: stored.ProcedureProvider{},
		ids.LanguageClassID:  catalog.LanguageProvider{},
	}
	store := catalog.NewStore(owner, 100000, 2)
	store.PublishLocked(source.State)
	if err := store.InstallBuiltinLanguagesLocked(source.Bootstrap); err != nil {
		t.Fatal(err)
	}
	source.Catalog = store.Current()
	state := catalog.CloneState(source.Catalog.State())
	for _, kind := range []catalog.PLHandler{catalog.PLCallHandler, catalog.PLInlineHandler, catalog.PLValidator} {
		name, signature, _ := kind.Declaration()
		address := source.Catalog.NameAddress(ids.NameKey{ClassID: ids.ProcedureClassID, Namespace: fdwUnitAddress(ids.NamespaceClassID, ids.PGCatalogNamespaceOID), Name: name, Signature: string(signature)})
		original := source.Catalog.MustProcedure(address)
		patched := *original
		patched.Parallel, patched.Cost = 'r', 9
		state.SetDescriptor(address, &patched)
	}
	current := source.Catalog.WithState(state)
	c := &dumpCollection{Capture: &Capture{captureReads: captureReads{catalog: current, domainRoles: source.DomainRoles}}, source: source}
	for _, kind := range []catalog.PLHandler{catalog.PLCallHandler, catalog.PLInlineHandler, catalog.PLValidator} {
		name, signature, _ := kind.Declaration()
		address := current.NameAddress(ids.NameKey{ClassID: ids.ProcedureClassID, Namespace: fdwUnitAddress(ids.NamespaceClassID, ids.PGCatalogNamespaceOID), Name: name, Signature: string(signature)})
		if err := collectProcedureDump(context.Background(), c, address, current.MustProcedure(address)); err != nil {
			t.Fatal(err)
		}
	}
	if len(c.providerReplays) != 0 {
		t.Fatal("installed handlers entered builtin provider replay")
	}
	script := &dumpScript{Capture: &Capture{captureReads: captureReads{catalog: current, originalCatalog: source.Catalog, domainRoles: source.DomainRoles, originalRoles: source.OriginalRoles}}}
	if err := script.prepareInstallationReplay(context.Background()); err != nil {
		t.Fatal(err)
	}
	text := strings.Join(script.installation.statements, "")
	for _, kind := range []catalog.PLHandler{catalog.PLCallHandler, catalog.PLInlineHandler, catalog.PLValidator} {
		name, signature, _ := kind.Declaration()
		address := current.NameAddress(ids.NameKey{ClassID: ids.ProcedureClassID, Namespace: fdwUnitAddress(ids.NamespaceClassID, ids.PGCatalogNamespaceOID), Name: name, Signature: string(signature)})
		identity, err := extension.MemberSQL(current, current.MustProcedure(address))
		if err != nil {
			t.Fatal(err)
		}
		parallel, cost := "ALTER "+identity+" PARALLEL RESTRICTED;\n", "ALTER "+identity+" COST 9;\n"
		if strings.Count(text, parallel) != 1 || strings.Count(text, cost) != 1 || strings.Index(text, parallel) >= strings.Index(text, cost) {
			t.Fatalf("handler metadata lost actual seeded identity or ordering: %s", text)
		}
		original := source.Catalog.MustProcedure(address)
		if original.Parallel != 0 || original.Cost != 0 {
			t.Fatal("replay mutated genuine handler declaration")
		}
	}
}

func TestProviderReplayConstructorDeclarationBoundary(t *testing.T) {
	// Use the genuine initialized inventory: an intentionally empty Snowball
	// catalog legitimately emits seed retirements before ordinary providers.
	// This witness isolates constructor metadata's declaration boundary.
	source := snowballUnitSource(t)
	p := replayProvider("public", "custom_range", "public", "custom_range")
	p.cost, p.parallel, p.readyAfter = 9, 'r', 99000
	s := &dumpScript{Capture: &Capture{
		captureReads:   captureReads{catalog: source.Catalog, originalCatalog: source.OriginalCatalog, domainRoles: source.DomainRoles},
		captureObjects: captureObjects{providerReplays: []providerReplay{p}},
		captureOrder:   captureOrder{graph: dump.Graph{dump.Event{OID: 99000}: nil}},
	}, events: dumpEvents{order: []dump.Event{{OID: 99000}}}}
	if err := s.prepareProviderReplay(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(s.providers.statements) != 0 || len(s.providers.eventStatements[99000]) != 2 {
		t.Fatal("constructor entered pre-install provider phase")
	}
	// Planning happens before declarations are rendered. The graph's actual
	// creator event, not a render-time side effect, is the readiness proof.
	s.events.declarations = map[ids.OID]dump.Statement{99000: {Owner: "postgres", SQL: "CREATE TYPE public.custom_range AS RANGE (subtype=integer);\n"}}
	s.types.replayEpilogues = map[ids.OID]string{99000: "ALTER FUNCTION public.custom_range(integer,integer) OWNER TO recipient;\n"}
	var out bytes.Buffer
	w := &dumpWriter{ctx: context.Background(), dst: &out}
	if err := emitDumpEvents(context.Background(), s, w); err != nil {
		t.Fatal(err)
	}
	text := out.String()
	created, owned, metadata := strings.Index(text, "CREATE TYPE"), strings.Index(text, "OWNER TO recipient"), strings.Index(text, "PARALLEL RESTRICTED")
	if created < 0 || owned <= created || metadata <= owned {
		t.Fatalf("constructor metadata did not follow real creation and current owner finalization: %q", text)
	}
	delete(s.graph, dump.Event{OID: 99000})
	if err := s.prepareProviderReplay(context.Background()); err == nil {
		t.Fatal("constructor with missing installation event accepted")
	}
}

func TestProviderReplayForeignMetadata(t *testing.T) {
	source, wrapper, _, _ := fdwUnitSource()
	catalog.InstallBuiltinTypes(source.State, sqltype.Builtins(), source.Bootstrap)
	original := fdwUnitValidator(&source, wrapper)
	patched := *original
	patched.Parallel, patched.Cost = 'r', 9
	source.State.SetDescriptor(patched.Address(), &patched)
	c := &dumpCollection{Capture: &Capture{captureReads: captureReads{catalog: source.Catalog, domainRoles: source.DomainRoles}}, source: source}
	if err := collectProcedureDump(context.Background(), c, patched.Address(), &patched); err != nil {
		t.Fatal(err)
	}
	got, err := planProviderReplay(c.providerReplays)
	want := []string{
		"ALTER FUNCTION \"cap\"\"schema\".\"actual\"\"validator\"(pg_catalog.text[], pg_catalog.oid) PARALLEL RESTRICTED;\n",
		"ALTER FUNCTION \"cap\"\"schema\".\"actual\"\"validator\"(pg_catalog.text[], pg_catalog.oid) COST 9;\n",
	}
	if err != nil || !slices.Equal(got, want) {
		t.Fatalf("foreign canonical identity metadata=%q, %v", got, err)
	}
	if original.Cost != 0 || original.Parallel != 0 {
		t.Fatal("capture mutated foreign registration descriptor")
	}
}
