package extension

import (
	"fmt"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/functions"
	"stuntgres/internal/engine/ids"
)

type PgcryptoProvider struct{ control catalog.ExtensionControl }

func (*PgcryptoProvider) ownsFixedOutputs(*catalog.Procedure) bool { return true }

// Control implements catalog.ExtensionImplementation.
func (p *PgcryptoProvider) Control() catalog.ExtensionControl { return p.control.Detached() }
func (p *PgcryptoProvider) Versions() catalog.ExtensionVersions {
	return catalog.ExtensionVersions{Bases: []string{"1.4"}}
}

var StockPgcrypto = &PgcryptoProvider{control: catalog.ExtensionControl{Version: "1.4", Trusted: true, Superuser: true, Relocatable: true, Comment: new("cryptographic functions")}}

func (p *PgcryptoProvider) validateRecipe(v catalog.Read, ext *catalog.Extension) error {
	invalid := func() error { return fmt.Errorf("stuntgres: invalid pgcrypto manifest") }
	if !currentManifest(v, ext) {
		return invalid()
	}
	if v.CatalogOwner() == nil ||
		p != StockPgcrypto ||
		ext.Name() != "pgcrypto" ||
		ext.Version != p.control.Version ||
		len(ext.Members) != len(functions.PgcryptoMembers) {
		return invalid()
	}
	for _, address := range ext.Members {
		proc, ok := v.Procedure(address)
		if !ok {
			return invalid()
		}
		if _, err := ProcedureSymbol(v, proc); err != nil {
			return err
		}
	}
	return nil
}

func (p *PgcryptoProvider) ValidateProcedure(v catalog.Read, proc *catalog.Procedure) error {
	return ValidateProcedureOrigin(v, proc, p)
}

func ValidatePgpArmorHeadersIdentity(v catalog.Read, proc *catalog.Procedure, ref ids.ObjectRef) error {
	actual, ok := v.Procedure(ref.Address)
	if v.CatalogOwner() == nil ||
		!ok ||
		proc == nil ||
		actual != proc ||
		ref.Domain() != v.CatalogOwner().Domain ||
		ref.Epoch != v.Epoch() ||
		PgcryptoProviderOf(proc) != StockPgcrypto {
		return fmt.Errorf("stuntgres: invalid stored pgp_armor_headers identity")
	}
	symbol, err := ProcedureSymbol(v, proc)
	if err != nil {
		return err
	}
	if symbol != "pgp_armor_headers" {
		return fmt.Errorf("stuntgres: invalid pgp_armor_headers declaration")
	}
	return StockPgcrypto.ValidateProcedure(v, proc)
}

func (*PgcryptoProvider) identifyProcedure(in identityInput) (procedureIdentity, bool) {
	id := procedureIdentity{kind: catalog.FunctionRoutine, volatility: expr.Immutable, strict: true}
	id.count = len(functions.PgcryptoMembers)
	if in.slot >= id.count {
		return id, false
	}
	m := functions.PgcryptoMembers[in.slot]
	id.name, id.signature, id.result, id.volatility, id.strict = m.Name, catalog.ProcedureSignature(m.Signature), m.Result, m.Volatility, m.Strict
	if in.ext.Version != "1.4" ||
		in.p.Host != nil ||
		in.p.HostHandler != nil ||
		in.p.HostConversion != nil ||
		in.p.Installed != pgcryptoDeclaration(in.slot) ||
		in.p.Display != (catalog.RoutineDisplay{Language: catalog.CRoutineLanguage, Source: pgcryptoSources[in.slot], Binary: "$libdir/pgcrypto", HasBinary: true}) {
		return id, false
	}
	if in.slot >= 14 {
		id.sqlName, id.name = id.name, pgcryptoSources[in.slot]
	}
	return id, true
}
