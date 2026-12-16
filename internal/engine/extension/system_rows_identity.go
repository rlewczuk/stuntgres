package extension

import (
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/ids"
)

func (*systemRowsProvider) identifyProcedure(in identityInput) (procedureIdentity, bool) {
	id := procedureIdentity{kind: catalog.FunctionRoutine, volatility: expr.Immutable, strict: true}
	id.count = 1
	id.name, id.sqlName, id.signature, id.result, id.volatility = "tsm_system_rows_handler", "system_rows", "2281", 3310, expr.Volatile
	if in.ext.Provider != "tsm_system_rows" ||
		in.ext.Version != "1.0" ||
		in.slot != 0 ||
		in.p.Host != nil ||
		in.p.HostHandler != nil ||
		in.p.HostConversion != nil ||
		in.p.AccessMethod != catalog.NoAccessMethod ||
		in.p.BrinSupport != 0 ||
		in.p.PLHandler != catalog.NoPLHandler ||
		in.p.Language != (ids.ObjectAddress{}) ||
		in.p.Installed != (catalog.InstalledRoutineDeclaration{Parallel: 'u'}) ||
		in.p.Display != (catalog.RoutineDisplay{Language: catalog.CRoutineLanguage, Source: id.name, Binary: "$libdir/tsm_system_rows", HasBinary: true}) {
		return id, false
	}
	return id, true
}
