package extension

import (
	"fmt"
	"stuntgres/internal/engine/expr"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/ids"
)

type PgrowlocksProvider struct{ control catalog.ExtensionControl }

func (*PgrowlocksProvider) ownsFixedOutputs(*catalog.Procedure) bool { return true }

var StockPgrowlocks = &PgrowlocksProvider{control: catalog.ExtensionControl{
	Version: "1.2", Superuser: true, Relocatable: true,
	Comment: new("show row-level locking information"),
}}

func (p *PgrowlocksProvider) Control() catalog.ExtensionControl { return p.control.Detached() }
func (p *PgrowlocksProvider) Versions() catalog.ExtensionVersions {
	return catalog.ExtensionVersions{Bases: []string{"1.2"}}
}
func PgrowlocksProviderOf(p *catalog.Procedure) *PgrowlocksProvider {
	provider, _ := p.Implementation.(*PgrowlocksProvider)
	return provider
}

func (p *PgrowlocksProvider) validateRecipe(v catalog.Read, ext *catalog.Extension) error {
	invalid := func() error { return fmt.Errorf("stuntgres: invalid pgrowlocks manifest") }
	if !currentManifest(v, ext) {
		return invalid()
	}
	if p != StockPgrowlocks || v.CatalogOwner() == nil || ext.Name() != "pgrowlocks" || ext.Version != "1.2" || len(ext.Members) != 1 {
		return invalid()
	}
	proc, ok := v.Procedure(ext.Members[0])
	if !ok {
		return invalid()
	}
	if _, err := ProcedureSymbol(v, proc); err != nil {
		return err
	}
	return nil
}

func (p *PgrowlocksProvider) ValidateProcedure(v catalog.Read, proc *catalog.Procedure) error {
	return ValidateProcedureOrigin(v, proc, p)
}

func (p *PgrowlocksProvider) ValidateProcedureProjection(view catalog.Read, d *catalog.Procedure) error {
	return catalog.ValidateInstalledProcedureOwner(view, d)
}

func ValidatePgrowlocksIdentity(v catalog.Read, proc *catalog.Procedure, ref ids.ObjectRef) error {
	actual, ok := v.Procedure(ref.Address)
	if v.CatalogOwner() == nil || !ok || proc == nil || actual != proc || ref.Domain() != v.CatalogOwner().Domain ||
		ref.Epoch != v.Epoch() || PgrowlocksProviderOf(proc) != StockPgrowlocks {
		return fmt.Errorf("stuntgres: invalid stored pgrowlocks identity")
	}
	return StockPgrowlocks.ValidateProcedure(v, proc)
}

func (*PgrowlocksProvider) identifyProcedure(in identityInput) (procedureIdentity, bool) {
	id := procedureIdentity{kind: catalog.FunctionRoutine, volatility: expr.Immutable, strict: true}
	id.count = 1
	id.name, id.signature, id.result, id.volatility = "pgrowlocks", "25", 2249, expr.Volatile
	if in.p.Installed != pgrowlocksDeclaration() ||
		in.p.Display != (catalog.RoutineDisplay{Language: catalog.CRoutineLanguage, Source: "pgrowlocks", Binary: "$libdir/pgrowlocks", HasBinary: true}) ||
		in.p.Language != (ids.ObjectAddress{}) ||
		in.p.SQLBody != nil ||
		in.p.SQLDefaults != nil ||
		len(in.p.Body) != 0 {
		return id, false
	}
	return id, true
}
