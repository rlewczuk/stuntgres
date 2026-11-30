package enginetests

import (
	"testing"

	"stuntgres/internal/engine"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/catalogreplace"
	"stuntgres/internal/engine/enginetest"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/extension"
	"stuntgres/internal/engine/ids"
)

func TestPostgresFDWConnectionRoutineIdentity(t *testing.T) {
	e := engine.New()
	enginetest.Run(t, e, "CREATE EXTENSION postgres_fdw")
	view := e.CatalogRead()
	ext := view.MustExtension(view.NameAddress(ids.NameKey{ClassID: ids.ExtensionClassID, Name: "postgres_fdw"}))
	installation := ext.Installation
	if !installation.Valid() || len(installation.Members) != 6 || len(ext.Members) != 6 {
		t.Fatal("missing stock connection procedure installation")
	}
	for i, want := range []struct {
		name, symbol string
		signature    catalog.ProcedureSignature
		result       ids.OID
	}{
		{"postgres_fdw_get_connections", "postgres_fdw_get_connections_1_2", "16", 2249},
		{"postgres_fdw_disconnect", "postgres_fdw_disconnect", "25", 16},
		{"postgres_fdw_disconnect_all", "postgres_fdw_disconnect_all", "", 16},
	} {
		slot := i + 3
		address := installation.Members[slot]
		p := view.MustProcedure(address)
		canonical := installation.Declarations[slot].(*catalog.Procedure)
		if p.Origin.Installation != installation || p.Origin.Declaration != slot || p.Foreign != nil ||
			canonical.Origin != nil || canonical.Name() != want.name || p.Name() != want.name ||
			p.Signature != want.signature || p.Result != want.result || p.Installed.Parallel != 'r' ||
			!p.Strict || p.Volatility != expr.Volatile {
			t.Fatalf("%s lost exact installed authority", want.name)
		}
		if got, err := extension.ProcedureSymbol(view, p); err != nil || got != want.symbol {
			t.Fatalf("%s symbol = %q, %v", want.name, got, err)
		}
	}

	p := view.MustProcedure(installation.Members[3])
	outputs := p.OutputDeclaration()
	if outputs == nil || outputs.Inputs() != 1 || outputs.Len() != 6 || outputs.Name(0) != "check_conn" ||
		p.LiteralDefaults.Len() != 1 || p.LiteralDefaults.At(0) != (catalog.RoutineLiteral{SourceType: 16, Text: "false"}) {
		t.Fatal("listing lost its default or fixed output declaration")
	}
	for i, name := range []string{"server_name", "user_name", "valid", "used_in_xact", "closed", "remote_backend_pid"} {
		if outputs.Name(i+1) != name || outputs.Type(i) != [...]ids.OID{25, 25, 16, 16, 16, 23}[i] {
			t.Fatalf("wrong output declaration at %d", i)
		}
	}
	for _, mutate := range []struct {
		name  string
		apply func(*catalog.Procedure)
	}{
		{"source", func(p *catalog.Procedure) { p.Display.Source = p.Name() }},
		{"default", func(p *catalog.Procedure) {
			p.LiteralDefaults = catalog.NewRoutineLiteralDefaults(catalog.RoutineLiteral{SourceType: 16, Text: "true"})
		}},
		{"output", func(p *catalog.Procedure) { p.Installed.Outputs = nil }},
		{"parallel", func(p *catalog.Procedure) { p.Installed.Parallel = 's' }},
		{"set", func(p *catalog.Procedure) { p.Installed.ReturnsSet = false }},
	} {
		t.Run(mutate.name, func(t *testing.T) {
			state := catalog.CloneState(view.State())
			forged := *p
			mutate.apply(&forged)
			state.SetDescriptor(p.Address(), &forged)
			if _, err := extension.ProcedureSymbol(view.WithState(state), &forged); err == nil {
				t.Fatal("forged stored routine admitted")
			}
		})
	}

	enginetest.Run(t, e, "ALTER FUNCTION postgres_fdw_get_connections(boolean) RENAME TO retained_connections")
	current := e.CatalogRead()
	live := current.MustProcedure(p.Address())
	if live == p || live.Origin.Installation != installation || live.OutputDeclaration() != outputs {
		t.Fatal("relabel did not preserve immutable declaration backing")
	}
	if _, err := extension.ProcedureSymbol(current, p); err == nil {
		t.Fatal("stale visible procedure admitted")
	}
	if got, err := extension.ProcedureSymbol(current, live); err != nil || got != "postgres_fdw_get_connections_1_2" {
		t.Fatalf("relabeled declaration lost its symbol: %q, %v", got, err)
	}
	mapping := make(map[ids.ObjectAddress]ids.ObjectAddress)
	for _, address := range append([]ids.ObjectAddress{ext.Address()}, installation.Members...) {
		moved := address
		moved.ObjectID += 200000
		mapping[address] = moved
	}
	state := catalog.CloneState(current.State())
	if err := catalogreplace.RemapReplacementIdentities(current, state, nil, mapping, nil, nil, nil); err != nil {
		t.Fatal(err)
	}
	destination := current.WithState(state)
	moved := destination.MustProcedure(mapping[live.Address()])
	if moved.Origin.Installation == installation || moved.OutputDeclaration() != outputs || moved.LiteralDefaults != p.LiteralDefaults {
		t.Fatal("remap lost sealed declaration data or retained the source origin")
	}
	if got, err := extension.ProcedureSymbol(destination, moved); err != nil || got != "postgres_fdw_get_connections_1_2" {
		t.Fatalf("remapped declaration lost its symbol: %q, %v", got, err)
	}
}
