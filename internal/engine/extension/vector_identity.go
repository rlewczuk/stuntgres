package extension

import (
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/ids"
)

// identifyProcedure authenticates the released type/input/output triples.
func (*VectorProvider) identifyProcedure(in identityInput) (procedureIdentity, bool) {
	id := procedureIdentity{kind: catalog.FunctionRoutine, volatility: expr.Immutable, strict: true}
	id.count = VectorMemberCount
	if len(in.ext.Members) != id.count || in.slot < 1 || in.slot >= id.count || in.slot%3 == 0 {
		return id, false
	}
	recipe := vectorRecipes[in.slot/3]
	base, ok := in.v.Type(in.ext.Members[recipe.slot])
	if !ok ||
		base.SQLType == nil ||
		!recipe.accept(base.SQLType) ||
		!catalog.SameInstallation(base, in.ext) ||
		base.Namespace() == (ids.ObjectAddress{}) ||
		base.Revision() == 0 {
		return id, false
	}
	if err := ValidateProviderHeader(in.v, base, ids.TypeClassID); err != nil {
		return id, false
	}
	id.name, id.signature, id.result = recipe.name+"_in", "2275", ids.OID(base.SQLType.ID())
	if in.slot%3 == 2 {
		id.name, id.signature, id.result = recipe.name+"_out", VectorSignature(base.SQLType.ID()), 2275
	}
	if in.p.Display != (catalog.RoutineDisplay{Language: catalog.CRoutineLanguage, Source: id.name, Binary: "$libdir/vector", HasBinary: true}) ||
		in.p.Installed != (catalog.InstalledRoutineDeclaration{}) ||
		in.p.Language != (ids.ObjectAddress{}) ||
		in.p.SQLBody != nil ||
		in.p.SQLDefaults != nil ||
		len(in.p.Body) != 0 {
		return id, false
	}
	return id, true
}
