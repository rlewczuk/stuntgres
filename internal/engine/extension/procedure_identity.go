package extension

import (
	"fmt"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/functions"
	"stuntgres/internal/engine/ids"
)

type procedureNameKind uint8

const (
	procedureSymbol procedureNameKind = iota
	procedureInstallationName
	procedureBindingName
)

// ProcedureSymbol resolves immutable released declaration authority. Public
// names, namespaces and current extension membership never select a symbol.
func ProcedureSymbol(v catalog.Read, p *catalog.Procedure) (string, error) {
	return procedureIdentityName(v, p, procedureSymbol)
}

// ProcedureInstallationName returns the immutable released SQL name rather than
// a C symbol or mutable public label.
func ProcedureInstallationName(v catalog.Read, p *catalog.Procedure) (string, error) {
	return procedureIdentityName(v, p, procedureInstallationName)
}

// ProcedureBindingName returns the authenticated internal binding recipe.
// Registry-installed gateways and postgres_fdw bind their released SQL
// declaration; other specialized families dispatch on their executable symbol.
func ProcedureBindingName(v catalog.Read, p *catalog.Procedure) (string, error) {
	return procedureIdentityName(v, p, procedureBindingName)
}

// procedureIdentity is what a stock extension declares for one member routine.
type procedureIdentity struct {
	count         int
	name, sqlName string
	signature     catalog.ProcedureSignature
	result        ids.OID
	kind          catalog.RoutineKind
	volatility    expr.Volatility
	strict        bool
	err           error
}

// identityInput is what an extension's identity rule may read.
type identityInput struct {
	v    catalog.Read
	p    *catalog.Procedure
	ext  *catalog.Installation
	slot int
}

func procedureIdentityName(v catalog.Read, p *catalog.Procedure, selection procedureNameKind) (string, error) {
	if p != nil && p.Implementation == StockFileFDW {
		return fileFDWProcedureName(v, p)
	}
	if p != nil && p.Implementation == StockPostgresFDW {
		return postgresFDWProcedureName(v, p, selection)
	}
	invalid := func() (string, error) { return "", fmt.Errorf("stuntgres: invalid installed procedure identity") }
	if p == nil ||
		v.CatalogOwner() == nil ||
		v.Get(p.Address()) != p ||
		p.Address().ClassID != ids.ProcedureClassID ||
		p.Address().ObjectID == 0 ||
		p.Address().SubID != 0 ||
		p.Revision() == 0 ||
		p.Owner.ID() == 0 ||
		p.Owner != v.CatalogOwner().Principals.Principal(p.Owner.ID()) ||
		p.SQL != nil ||
		p.Builtin != nil ||
		p.Foreign != nil ||
		p.Conversion.Name() != "" ||
		v.NameAddress(catalog.DescriptorNameKey(p)) != p.Address() {
		return invalid()
	}
	if p.GinSupport != 0 {
		return invalid()
	}
	if p.SecurityDefiner && !StockInsertUsername.SupportsDMLTrigger(p) && !StockDblink.SupportsRoutineEnvironment(p) && !StockBtreeGiST.SupportsDistanceRoutine(p) ||
		p.Configuration != nil &&
			!StockInsertUsername.SupportsDMLTrigger(p) &&
			!StockDblink.SupportsRoutineEnvironment(p) &&
			!StockXML2.SupportsRoutineConfiguration(p) &&
			!StockBtreeGiST.SupportsDistanceRoutine(p) {
		return invalid()
	}
	// These providers own fixed OUT declarations. Their exact slot-owned
	// capabilities are checked below; output shape alone never grants authority.
	if p.Installed.Outputs != nil &&
		p.Implementation != StockPgStatStatements &&
		p.Implementation != StockPgcrypto &&
		p.Implementation != StockPgrowlocks &&
		p.Implementation != StockAmcheck &&
		p.Implementation != StockPageinspect &&
		p.Implementation != StockPgstattuple &&
		p.Implementation != StockPgvisibility &&
		p.Implementation != StockPgFreespace &&
		p.Implementation != StockPgBuffercache &&
		p.Implementation != StockHstore &&
		!StockDblink.supportsNotifyRoutine(p) &&
		p.Implementation != StockSSLInfo {
		return invalid()
	}
	if _, ok := v.Namespace(p.Namespace()); !ok {
		return invalid()
	}
	if err := catalog.ValidateExtensionMembership(v, p); err != nil {
		return invalid()
	}
	if !p.Origin.Valid(p.Address()) {
		return invalid()
	}
	ext := p.Origin.Installation
	implementation, registered := v.CatalogOwner().Extensions[ext.Name()]
	if !registered || implementation != p.Implementation || implementation != ext.Implementation || implementation.Versions().InstallPath(ext.Version) == nil {
		return invalid()
	}
	slot := p.Origin.Declaration
	canonical, ok := ext.Declarations[slot].(*catalog.Procedure)
	if !ok ||
		p.Display != canonical.Display ||
		p.Installed != canonical.Installed ||
		p.DeclarationBody != canonical.DeclarationBody ||
		p.Language != canonical.Language ||
		p.SQLBody != canonical.SQLBody ||
		p.SQLDefaults != canonical.SQLDefaults ||
		p.LiteralDefaults != canonical.LiteralDefaults ||
		p.InputNames != canonical.InputNames ||
		p.PLHandler != canonical.PLHandler ||
		p.RangeConstructor != canonical.RangeConstructor ||
		p.AccessMethod != canonical.AccessMethod ||
		p.BrinSupport != canonical.BrinSupport ||
		p.Host != canonical.Host ||
		p.HostHandler != canonical.HostHandler ||
		p.HostConversion != canonical.HostConversion ||
		p.Sepgsql != canonical.Sepgsql ||
		p.SnowballHelper != canonical.SnowballHelper ||
		len(p.Body) != 0 ||
		len(p.DeclarationDependencies) != 0 {
		return invalid()
	}
	name, signature, result := "", catalog.ProcedureSignature(""), ids.OID(0)
	sqlName := ""
	kind, volatility, strict := catalog.FunctionRoutine, expr.Immutable, true
	count := 0
	in := identityInput{v: v, p: p, ext: ext, slot: slot}
	var id procedureIdentity
	switch p.Implementation {
	case StockSystemRows:
		id, ok = systemRowsProcedureIdentity(in)
	case stockSystemTime:
		id, ok = systemTimeProcedureIdentity(in)
	case StockPgStatStatements:
		id, ok = pgStatStatementsProcedureIdentity(in)
	case StockDblink:
		id, ok = dblinkProcedureIdentity(in)
	case StockBtreeGin:
		id, ok = btreeGinProcedureIdentity(in)
	case StockBtreeGiST:
		id, ok = btreeGiSTProcedureIdentity(in)
	case StockBloom:
		id, ok = bloomProcedureIdentity(in)
	case StockPgcrypto:
		id, ok = pgcryptoProcedureIdentity(in)
	case StockXML2:
		id, ok = xml2ProcedureIdentity(in)
	case StockSSLInfo:
		id, ok = sslInfoProcedureIdentity(in)
	case StockUUIDOssp:
		id, ok = uuidOsspProcedureIdentity(in)
	case StockPgTrgm:
		id, ok = pgTrgmProcedureIdentity(in)
	case StockFuzzystrmatch:
		id, ok = fuzzystrmatchProcedureIdentity(in)
	case StockIntagg:
		id, ok = intaggProcedureIdentity(in)
	case StockEarthdistance:
		id, ok = earthdistanceProcedureIdentity(in)
	case StockCube:
		id, ok = cubeProcedureIdentity(in)
	case StockIsn:
		id, ok = isnProcedureIdentity(in)
	case StockLtree:
		id, ok = ltreeProcedureIdentity(in)
	case StockIntarray:
		id, ok = intarrayProcedureIdentity(in)
	case StockHstore, StockSeg, StockCitext:
		id, ok = hstoreSegCitextProcedureIdentity(in)
	case StockVector:
		id, ok = vectorProcedureIdentity(in)
	case StockPgBuffercache:
		id, ok = pgBuffercacheProcedureIdentity(in)
	case StockPgPrewarm:
		id, ok = pgPrewarmProcedureIdentity(in)
	case StockPgFreespace:
		id, ok = pgFreespaceProcedureIdentity(in)
	case StockPgsurgery:
		id, ok = pgsurgeryProcedureIdentity(in)
	case StockPgvisibility:
		id, ok = pgvisibilityProcedureIdentity(in)
	case StockPgstattuple:
		id, ok = pgstattupleProcedureIdentity(in)
	case StockPageinspect:
		id, ok = pageinspectProcedureIdentity(in)
	case StockAmcheck:
		id, ok = amcheckProcedureIdentity(in)
	case StockTablefunc:
		id, ok = tablefuncProcedureIdentity(in)
	case StockTcn:
		id, ok = tcnProcedureIdentity(in)
	case StockRefint:
		id, ok = refintProcedureIdentity(in)
	case StockAutoinc:
		id, ok = autoincProcedureIdentity(in)
	case StockInsertUsername:
		id, ok = insertUsernameProcedureIdentity(in)
	case StockModdatetime:
		id, ok = moddatetimeProcedureIdentity(in)
	case StockLo:
		id, ok = loProcedureIdentity(in)
	case StockPgrowlocks:
		id, ok = pgrowlocksProcedureIdentity(in)
	case StockDictInt:
		id, ok = dictIntProcedureIdentity(in)
	case StockDictXsyn:
		id, ok = dictXsynProcedureIdentity(in)
	case StockUnaccent:
		id, ok = unaccentProcedureIdentity(in)
	default:
		return invalid()
	}
	if !ok {
		return invalid()
	}
	if id.err != nil {
		return "", id.err
	}
	count, name, sqlName, signature = id.count, id.name, id.sqlName, id.signature
	result, kind, volatility, strict = id.result, id.kind, id.volatility, id.strict
	if len(ext.Members) != count ||
		p.Signature != signature ||
		p.Result != result ||
		p.RoutineKind != kind ||
		p.Volatility != volatility ||
		p.Strict != strict ||
		kind != catalog.AggregateRoutine && p.Aggregate != nil ||
		p.Implementation != StockUnaccent && p.Dictionary != (ids.ObjectAddress{}) {
		return invalid()
	}
	if sqlName == "" {
		sqlName = name
	}
	if selection == procedureInstallationName {
		return sqlName, nil
	}
	if selection == procedureBindingName {
		if definition, ok := functions.Lookup(sqlName); ok && definition.Installed != 0 {
			return sqlName, nil
		}
	}
	return name, nil
}

// A supplied manifest may be a detached COW copy, but must describe the exact
// current installation and ordered inventory in the view being validated.
func currentManifest(v catalog.Read, ext *catalog.Extension) bool {
	if ext == nil {
		return false
	}
	current, ok := v.Extension(ext.Address())
	if !ok ||
		current.Name() != ext.Name() ||
		current.Version != ext.Version ||
		current.Revision() != ext.Revision() ||
		current.TargetNamespace != ext.TargetNamespace ||
		current.Owner != ext.Owner ||
		len(current.Members) != len(ext.Members) {
		return false
	}
	for i, a := range ext.Members {
		if a != current.Members[i] {
			return false
		}
		for _, previous := range ext.Members[:i] {
			if previous == a {
				return false
			}
		}
	}
	return true
}
