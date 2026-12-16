package extension

import (
	"fmt"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/functions"
	"stuntgres/internal/engine/ids"
)

type pgStatStatementsProvider struct{ control catalog.ExtensionControl }

func (*pgStatStatementsProvider) ownsFixedOutputs(*catalog.Procedure) bool { return true }

var StockPgStatStatements = &pgStatStatementsProvider{control: catalog.ExtensionControl{Version: "1.12", Superuser: true, Relocatable: true, Comment: new("track planning and execution statistics of all SQL statements executed")}}

func (p *pgStatStatementsProvider) Control() catalog.ExtensionControl { return p.control.Detached() }
func (*pgStatStatementsProvider) Versions() catalog.ExtensionVersions {
	return catalog.ExtensionVersions{Bases: []string{"1.12"}}
}
func PgStatStatementsProviderOf(p *catalog.Procedure) *pgStatStatementsProvider {
	provider, _ := p.Implementation.(*pgStatStatementsProvider)
	return provider
}
func (p *pgStatStatementsProvider) ValidateProcedure(v catalog.Read, r *catalog.Procedure) error {
	return ValidateProcedureOrigin(v, r, p)
}
func (p *pgStatStatementsProvider) ValidateExtension(v catalog.Read, e *catalog.Extension) error {
	return ValidateCurrentInstallation(v, e, p)
}
func (p *pgStatStatementsProvider) validateRecipe(v catalog.Read, e *catalog.Extension) error {
	if p != StockPgStatStatements || !currentManifest(v, e) || e.Name() != "pg_stat_statements" || e.Version != "1.12" || len(e.Members) != 3 {
		return fmt.Errorf("stuntgres: invalid pg_stat_statements manifest")
	}
	for _, a := range e.Members {
		proc, ok := v.Procedure(a)
		if !ok {
			return InvalidProviderDescriptor()
		}
		if _, err := ProcedureSymbol(v, proc); err != nil {
			return err
		}
	}
	return nil
}

var pgStatStatementsOutputs = func() *catalog.RoutineOutputs {
	types := make([]ids.OID, len(functions.PgStatStatementsColumns))
	names := make([]string, len(types)+1)
	names[0] = "showtext"
	for i, c := range functions.PgStatStatementsColumns {
		types[i] = ids.OID(c.Type)
		names[i+1] = c.Name
	}
	return catalog.NewRoutineOutputs(types, names...)
}()
var pgStatStatementsInfoOutputs = catalog.NewRoutineOutputs([]ids.OID{20, 1184}, "dealloc", "stats_reset")

var pgStatStatementsResetDefaults = catalog.NewRoutineLiteralDefaults(
	catalog.RoutineLiteral{SourceType: 23, Text: "0"},
	catalog.RoutineLiteral{SourceType: 23, Text: "0"},
	catalog.RoutineLiteral{SourceType: 23, Text: "0"},
	catalog.RoutineLiteral{SourceType: 16, Text: "false"},
)

func pgStatStatementsDeclaration(slot int) catalog.InstalledRoutineDeclaration {
	if slot == 0 {
		return catalog.InstalledRoutineDeclaration{Parallel: 's', ReturnsSet: true, Rows: 1000, Outputs: pgStatStatementsOutputs}
	}
	if slot == 2 {
		return catalog.InstalledRoutineDeclaration{Parallel: 's', Defaults: 4, ArgumentNames: [4]string{"userid", "dbid", "queryid", "minmax_only"}}
	}
	return catalog.InstalledRoutineDeclaration{Parallel: 's', Outputs: pgStatStatementsInfoOutputs}
}

func (*pgStatStatementsProvider) identifyProcedure(in identityInput) (procedureIdentity, bool) {
	id := procedureIdentity{kind: catalog.FunctionRoutine, volatility: expr.Immutable, strict: true}
	id.count = 3
	if in.ext.Version != "1.12" || in.slot >= id.count {
		return id, false
	}
	id.name, id.signature, id.result, id.volatility = "pg_stat_statements_1_12", "16", 2249, expr.Volatile
	id.sqlName = "pg_stat_statements"
	if in.slot == 1 {
		id.name, id.sqlName, id.signature = "pg_stat_statements_info", "pg_stat_statements_info", ""
	}
	if in.slot == 2 {
		id.name, id.sqlName, id.signature, id.result = "pg_stat_statements_reset_1_11", "pg_stat_statements_reset", "26,26,20,16", 1184
	}
	defaults := (*catalog.RoutineLiteralDefaults)(nil)
	if in.slot == 2 {
		defaults = pgStatStatementsResetDefaults
	}
	if in.p.LiteralDefaults != defaults ||
		in.p.Installed != pgStatStatementsDeclaration(in.slot) ||
		in.p.Display != (catalog.RoutineDisplay{Language: catalog.CRoutineLanguage, Source: id.name, Binary: "$libdir/pg_stat_statements", HasBinary: true}) {
		return id, false
	}
	return id, true
}
