package extension

import (
	"fmt"
	"stuntgres/internal/engine/expr"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/functions"
)

type uuidOsspProvider struct{ control catalog.ExtensionControl }

// Control implements catalog.ExtensionImplementation.
func (p *uuidOsspProvider) Control() catalog.ExtensionControl { return p.control.Detached() }
func (p *uuidOsspProvider) Versions() catalog.ExtensionVersions {
	return catalog.ExtensionVersions{Bases: []string{"1.1"}}
}

var StockUUIDOssp = &uuidOsspProvider{control: catalog.ExtensionControl{Version: "1.1", Trusted: true, Superuser: true, Relocatable: true, Comment: new("generate universally unique identifiers (UUIDs)")}}

func (p *uuidOsspProvider) validateRecipe(v catalog.Read, ext *catalog.Extension) error {
	invalid := func() error { return fmt.Errorf("stuntgres: invalid uuid-ossp manifest") }
	if !currentManifest(v, ext) {
		return invalid()
	}
	if p != StockUUIDOssp || ext.Name() != "uuid-ossp" || ext.Version != p.control.Version || len(ext.Members) != len(functions.UUIDOsspMembers) {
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

func (p *uuidOsspProvider) ValidateProcedure(v catalog.Read, proc *catalog.Procedure) error {
	return ValidateProcedureOrigin(v, proc, p)
}

func (*uuidOsspProvider) identifyProcedure(in identityInput) (procedureIdentity, bool) {
	id := procedureIdentity{kind: catalog.FunctionRoutine, volatility: expr.Immutable, strict: true}
	id.count = len(functions.UUIDOsspMembers)
	if in.slot >= id.count {
		return id, false
	}
	m := functions.UUIDOsspMembers[in.slot]
	id.name, id.signature, id.result, id.volatility = m.Name, catalog.ProcedureSignature(m.Signature), 2950, m.Volatility
	declaration := catalog.InstalledRoutineDeclaration{Parallel: 's'}
	copy(declaration.ArgumentNames[:], m.ArgumentNames[:])
	if in.p.Installed != declaration {
		return id, false
	}
	return id, true
}
