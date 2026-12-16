package extension

import (
	"fmt"
	"stuntgres/internal/engine/expr"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/ids"
)

// autoincProvider owns the released declaration, not PostgreSQL's C loader.
type autoincProvider struct{ control catalog.ExtensionControl }

var StockAutoinc = &autoincProvider{control: catalog.ExtensionControl{
	Version: "1.0", Superuser: true, Relocatable: true,
	Comment: new("functions for autoincrementing fields"),
}}

func (p *autoincProvider) Control() catalog.ExtensionControl { return p.control.Detached() }
func (p *autoincProvider) Versions() catalog.ExtensionVersions {
	return catalog.ExtensionVersions{Bases: []string{"1.0"}}
}
func AutoincProviderOf(p *catalog.Procedure) *autoincProvider {
	if p == nil {
		return nil
	}
	provider, _ := p.Implementation.(*autoincProvider)
	return provider
}
func (p *autoincProvider) validateRecipe(v catalog.Read, ext *catalog.Extension) error {
	if p != StockAutoinc || !currentManifest(v, ext) || ext.Name() != "autoinc" || ext.Version != "1.0" || len(ext.Members) != 1 {
		return fmt.Errorf("stuntgres: invalid autoinc manifest")
	}
	d, ok := v.Procedure(ext.Members[0])
	if !ok {
		return fmt.Errorf("stuntgres: missing autoinc procedure")
	}
	return p.ValidateProcedure(v, d)
}
func (p *autoincProvider) ValidateProcedure(v catalog.Read, d *catalog.Procedure) error {
	return ValidateProcedureOrigin(v, d, p)
}

// SupportsDMLTrigger exposes native body capability after ordinary current
// provider admission. Public spelling and membership never grant capability.
func (p *autoincProvider) SupportsDMLTrigger(d *catalog.Procedure) bool {
	return p == StockAutoinc && d != nil && d.Implementation == p &&
		d.Origin.Valid(d.Address()) && d.Origin.Installation.Implementation == p &&
		d.Origin.Declaration == 0 && d.RoutineKind == catalog.FunctionRoutine &&
		d.Result == 2279 && d.Signature == "" && d.SQL == nil && d.Builtin == nil
}

func (p *autoincProvider) ValidateExtension(v catalog.Read, e *catalog.Extension) error {
	return ValidateCurrentInstallation(v, e, p)
}

func ValidateAutoincIdentity(v catalog.Read, d *catalog.Procedure, ref ids.ObjectRef) error {
	actual, ok := v.Procedure(ref.Address)
	if !ok || v.CatalogOwner() == nil || actual != d || ref.Domain() != v.CatalogOwner().Domain || ref.Epoch != v.Epoch() || AutoincProviderOf(d) != StockAutoinc {
		return fmt.Errorf("stuntgres: invalid stored autoinc identity")
	}
	return StockAutoinc.ValidateProcedure(v, d)
}

func (*autoincProvider) identifyProcedure(in identityInput) (procedureIdentity, bool) {
	id := procedureIdentity{kind: catalog.FunctionRoutine, volatility: expr.Immutable, strict: true}
	id.count = 1
	id.name, id.result, id.volatility, id.strict = "autoinc", 2279, expr.Volatile, false
	if in.ext.Version != "1.0" ||
		in.slot != 0 ||
		in.p.Installed != (catalog.InstalledRoutineDeclaration{Parallel: 'u'}) ||
		in.p.Display != (catalog.RoutineDisplay{Language: catalog.CRoutineLanguage, Source: "autoinc", Binary: "$libdir/autoinc", HasBinary: true}) ||
		in.p.Language != (ids.ObjectAddress{}) ||
		in.p.SQLBody != nil ||
		in.p.SQLDefaults != nil ||
		in.p.LiteralDefaults != nil ||
		in.p.InputNames != nil ||
		len(in.p.Body) != 0 {
		return id, false
	}
	return id, true
}
