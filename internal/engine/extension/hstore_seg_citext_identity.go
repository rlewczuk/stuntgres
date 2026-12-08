package extension

import (
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/proc"
	"stuntgres/internal/sqltype"
)

func hstoreSegCitextProcedureIdentity(in identityInput) (procedureIdentity, bool) {
	id := procedureIdentity{kind: catalog.FunctionRoutine, volatility: expr.Immutable, strict: true}
	id.count = 3
	if in.p.Implementation == StockCitext {
		id.count = CitextMemberCount
	}
	if in.p.Implementation == StockHstore {
		id.count = HstoreMemberCount
	}
	if in.p.Implementation == StockSeg {
		id.count = SegMemberCount
	}
	if in.slot < 1 ||
		in.slot >= id.count ||
		in.p.Implementation == StockSeg && in.slot >= segIntervalOperatorStart ||
		in.p.Implementation == StockCitext && citextOperatorSlot(in.slot) ||
		in.p.Implementation == StockHstore && hstoreMemberClass(in.slot) != ids.ProcedureClassID {
		return id, false
	}
	base, ok := in.v.Type(in.ext.Members[0])
	if !ok || base.SQLType == nil {
		return id, false
	}
	if base.Address() != in.ext.Members[0] ||
		!catalog.SameInstallation(base, in.ext) ||
		base.Namespace() == (ids.ObjectAddress{}) ||
		base.Revision() == 0 ||
		in.p.Implementation == StockHstore && !base.SQLType.IsHstore() ||
		in.p.Implementation == StockSeg && !base.SQLType.IsSeg() ||
		in.p.Implementation == StockCitext && !base.SQLType.IsCitext() {
		return id, false
	}
	if err := ValidateProviderHeader(in.v, base, ids.TypeClassID); err != nil {
		return id, false
	}
	id.signature, id.result = "2275", ids.OID(base.SQLType.ID())
	switch in.p.Implementation {
	case StockHstore:
		recipe, ok := hstoreRoutineAt(in.slot)
		if !ok {
			return id, false
		}
		id.name = recipe.symbol
		id.sqlName = recipe.name
		id.strict = recipe.strict
		if in.p.Display != (catalog.RoutineDisplay{Language: catalog.CRoutineLanguage, Source: id.name, Binary: "$libdir/hstore", HasBinary: true}) ||
			in.p.Installed != hstoreRoutineDeclaration(in.slot) ||
			in.p.Language != (ids.ObjectAddress{}) ||
			in.p.SQLBody != nil ||
			in.p.SQLDefaults != nil ||
			len(in.p.Body) != 0 {
			return id, false
		}
	case StockSeg:
		id.name = "seg_in"
		if in.slot == 2 {
			id.name = "seg_out"
		}
		if in.slot >= segIntervalProcedureStart {
			id.name = segIntervalMembers[in.slot-segIntervalProcedureStart].operation.Routine()
		}
		if in.p.Display != (catalog.RoutineDisplay{Language: catalog.CRoutineLanguage, Source: id.name, Binary: "$libdir/seg", HasBinary: true}) ||
			in.p.Installed != (catalog.InstalledRoutineDeclaration{}) ||
			in.p.Language != (ids.ObjectAddress{}) ||
			in.p.SQLBody != nil ||
			in.p.SQLDefaults != nil ||
			len(in.p.Body) != 0 {
			return id, false
		}
	case StockCitext:
		id.name = "citextin"
		if in.slot == 2 {
			id.name = "citextout"
		}
	}
	if in.slot == 2 {
		id.signature, id.result = QueryIntSignature(base.SQLType.ID()), 2275
	} else if in.p.Implementation == StockSeg && in.slot >= segIntervalProcedureStart {
		id.signature, id.result = SegBinarySignature(base.SQLType.ID()), ids.OID(sqltype.Bool)
	} else if in.p.Implementation == StockCitext && in.slot >= CitextComparisonProcedureStart && in.slot < CitextComparisonOperatorStart {
		id.name = CitextComparisonNames[in.slot-CitextComparisonProcedureStart]
		id.signature, id.result = CitextComparisonSignature(base.SQLType.ID()), ids.OID(sqltype.Bool)
	}
	if in.p.Implementation == StockHstore {
		recipe, ok := hstoreRoutineAt(in.slot)
		if !ok {
			return id, false
		}
		id.signature, id.result = recipe.declaration(base.SQLType.ID())
	}
	if in.p.Implementation == StockCitext && in.slot >= CitextConversionProcedureStart && in.slot < CitextPatternProcedureStart {
		id.name, id.signature, id.result = "citext", []catalog.ProcedureSignature{"1042", "16", "869"}[in.slot-CitextConversionProcedureStart], ids.OID(
			base.SQLType.ID(),
		)
	}
	if in.p.Implementation == StockCitext && in.slot >= CitextPatternProcedureStart && in.slot < citextPatternOperatorStart {
		index := in.slot - CitextPatternProcedureStart
		id.name = CitextPatternNames[index/2]
		id.signature, id.result = CitextPatternSignature(base.SQLType.ID(), citextPatternRight(base.SQLType.ID(), index%2)), ids.OID(sqltype.Bool)
		if in.p.Display.Language != catalog.InternalRoutineLanguage || in.p.Display.Source != id.name {
			return id, false
		}
		if err := ValidateProviderHeader(in.v, in.p, ids.ProcedureClassID); err != nil {
			return id, false
		}
	}
	if in.p.Implementation == StockCitext && in.slot >= CitextRegexpProcedureStart && in.slot < CitextRegexpProcedureEnd {
		m := CitextRegexpMembers[in.slot-CitextRegexpProcedureStart]
		id.name, id.signature, id.result = m.Name, m.Signature(base.SQLType.ID()), m.Result
		if !proc.IsRoutineDeclarationCapture(in.p.DeclarationBody, citextRegexpDeclarationBodies[in.slot-CitextRegexpProcedureStart]) {
			return id, false
		}
		if in.p.Installed != m.Declaration ||
			in.p.Language != (ids.ObjectAddress{}) ||
			in.p.Display != (catalog.RoutineDisplay{Language: catalog.SQLRoutineLanguage}) {
			return id, false
		}
		if err := ValidateProviderHeader(in.v, in.p, ids.ProcedureClassID); err != nil {
			return id, false
		}
	}
	if in.p.Implementation == StockCitext && in.slot >= CitextStringProcedureStart {
		m := CitextStringMembers[in.slot-CitextStringProcedureStart]
		id.name, id.signature, id.result = m.Name, m.Signature(base.SQLType.ID()), m.Result
		if !proc.IsRoutineDeclarationCapture(in.p.DeclarationBody, citextStringDeclarationBodies[in.slot-CitextStringProcedureStart]) {
			return id, false
		}
		if in.p.Installed != m.Declaration() ||
			in.p.Language != (ids.ObjectAddress{}) ||
			in.p.Display != (catalog.RoutineDisplay{Language: catalog.SQLRoutineLanguage}) ||
			in.p.SQLBody != nil ||
			in.p.SQLDefaults != nil ||
			len(in.p.Body) != 0 {
			return id, false
		}
		if err := ValidateProviderHeader(in.v, in.p, ids.ProcedureClassID); err != nil {
			return id, false
		}
	}
	return id, true
}
