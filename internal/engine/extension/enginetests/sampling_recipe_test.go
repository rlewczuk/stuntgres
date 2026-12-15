package enginetests_test

import (
	"testing"

	"stuntgres/internal/engine"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/enginetest"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/extension"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/sqltype"
)

func TestSamplingRecipeOf(t *testing.T) {
	e := engine.New()
	enginetest.Run(t, e, "CREATE EXTENSION tsm_system_rows")
	enginetest.Run(t, e, "CREATE EXTENSION tsm_system_time")
	read := e.CatalogRead()
	builtin := func(oid ids.OID) *catalog.Procedure {
		return read.MustProcedure(ids.ObjectAddress{ClassID: ids.ProcedureClassID, ObjectID: oid})
	}
	bernoulli, system := builtin(3313), builtin(3314)
	for _, want := range []struct {
		name       string
		procedure  *catalog.Procedure
		argument   sqltype.ID
		kind       extension.SamplingKind
		repeatable bool
	}{
		{"bernoulli", bernoulli, sqltype.Float4, extension.SamplingBernoulli, true},
		{"system", system, sqltype.Float4, extension.SamplingSystem, true},
	} {
		recipe, err := extension.SamplingRecipeOf(read, want.procedure)
		if err != nil ||
			recipe.Argument != want.argument ||
			recipe.Kind != want.kind ||
			recipe.Repeatable() != want.repeatable {
			t.Fatalf("%s recipe = %+v, %v", want.name, recipe, err)
		}
	}
	for _, want := range []struct {
		extension, member string
		argument          sqltype.ID
		kind              extension.SamplingKind
	}{
		{"tsm_system_rows", "system_rows", sqltype.Int8, extension.SamplingRows},
		{"tsm_system_time", "system_time", sqltype.Float8, extension.SamplingTime},
	} {
		installation := read.MustExtension(read.NameAddress(ids.NameKey{ClassID: ids.ExtensionClassID, Name: want.extension}))
		recipe, err := extension.SamplingRecipeOf(read, read.MustProcedure(installation.Members[0]))
		if err != nil || recipe.Argument != want.argument || recipe.Kind != want.kind || recipe.Repeatable() {
			t.Fatalf("%s recipe = %+v, %v", want.member, recipe, err)
		}
	}
	rename := *bernoulli
	rename.ObjectName, rename.ObjectRevision = "sample_renamed", rename.ObjectRevision+1
	read.State().UnbindName(catalog.DescriptorNameKey(bernoulli))
	read.State().SetDescriptor(bernoulli.Address(), &rename)
	read.State().BindName(catalog.DescriptorNameKey(&rename), rename.Address())
	if recipe, err := extension.SamplingRecipeOf(read, &rename); err != nil || recipe.Kind != extension.SamplingBernoulli {
		t.Fatal("lawful rename lost the released declaration authority", recipe, err)
	}
	read.State().UnbindName(catalog.DescriptorNameKey(&rename))
	read.State().SetDescriptor(bernoulli.Address(), bernoulli)
	read.State().BindName(catalog.DescriptorNameKey(bernoulli), bernoulli.Address())
	for name, mutate := range map[string]func(*catalog.Procedure){
		"missing_builtin": func(p *catalog.Procedure) { p.Builtin = nil },
		"foreign_identity": func(p *catalog.Procedure) {
			declaration := *p.Builtin
			declaration.Identity.ID = 3315
			p.Builtin = &declaration
		},
		"renamed_identity": func(p *catalog.Procedure) {
			declaration := *p.Builtin
			declaration.Identity.Name = "forged"
			p.Builtin = &declaration
		},
		"other_signature_identity": func(p *catalog.Procedure) {
			declaration := *p.Builtin
			declaration.Identity.Signature = "23"
			p.Builtin = &declaration
		},
		"other_result_identity": func(p *catalog.Procedure) {
			declaration := *p.Builtin
			declaration.Result = 23
			p.Builtin = &declaration
		},
		"swapped_declaration": func(p *catalog.Procedure) {
			declaration := *system.Builtin
			p.Builtin = &declaration
		},
		"declaration_body":      func(p *catalog.Procedure) { p.Implementation = extension.StockSystemRows },
		"descriptor_result":     func(p *catalog.Procedure) { p.Result = 23 },
		"descriptor_signature":  func(p *catalog.Procedure) { p.Signature = "23" },
		"descriptor_strict":     func(p *catalog.Procedure) { p.Strict = false },
		"descriptor_volatility": func(p *catalog.Procedure) { p.Volatility = expr.Immutable },
	} {
		t.Run(name, func(t *testing.T) {
			forged := *bernoulli
			mutate(&forged)
			read.State().SetDescriptor(bernoulli.Address(), &forged)
			_, err := extension.SamplingRecipeOf(read, &forged)
			read.State().SetDescriptor(bernoulli.Address(), bernoulli)
			if err == nil {
				t.Fatalf("forged sampling declaration admitted: %+v", forged)
			}
		})
	}
	if _, err := extension.SamplingRecipeOf(read, nil); err == nil {
		t.Fatal("missing procedure admitted")
	}
	foreign := engine.New().CatalogRead()
	if _, err := extension.SamplingRecipeOf(foreign, bernoulli); err == nil {
		t.Fatal("foreign catalog authority admitted")
	}
}
