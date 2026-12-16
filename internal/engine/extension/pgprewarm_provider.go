package extension

import (
	"fmt"
	"slices"

	"stuntgres/internal/engine/authorization"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/functions"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/sqlstate"
	"stuntgres/internal/sqltype"
)

type PgPrewarmProvider struct{ control catalog.ExtensionControl }

var StockPgPrewarm = &PgPrewarmProvider{control: catalog.ExtensionControl{Version: "1.2", Superuser: true, Relocatable: true, Comment: new("prewarm relation data")}}

const PgPrewarmSignature catalog.ProcedureSignature = "2205,25,25,20,20"

var pgPrewarmInputNames = catalog.NewRoutineInputNames("", "mode", "fork", "first_block", "last_block")
var pgPrewarmDefaults = catalog.NewRoutineLiteralDefaults(
	catalog.RoutineLiteral{SourceType: 25, Text: "buffer"},
	catalog.RoutineLiteral{SourceType: 25, Text: "main"},
	catalog.RoutineLiteral{SourceType: 20, Null: true},
	catalog.RoutineLiteral{SourceType: 20, Null: true},
)

const pgPrewarmInstallContext = "SQL statement \"CREATE FUNCTION pg_prewarm(regclass,\n\t\t\t\t\t\t   mode text default 'buffer',\n\t\t\t\t\t\t   fork text default 'main',\n\t\t\t\t\t\t   first_block int8 default null,\n\t\t\t\t\t\t   last_block int8 default null)\nRETURNS int8\nAS '$libdir/pg_prewarm', 'pg_prewarm'\nLANGUAGE C PARALLEL SAFE\"\nextension script file \"pg_prewarm--1.1.sql\", near line 7"
const autoprewarmStartInstallContext = "SQL statement \"CREATE FUNCTION autoprewarm_start_worker()\nRETURNS VOID STRICT\nAS '$libdir/pg_prewarm', 'autoprewarm_start_worker'\nLANGUAGE C\"\nextension script file \"pg_prewarm--1.1--1.2.sql\", near line 6"
const autoprewarmDumpInstallContext = "SQL statement \"CREATE FUNCTION autoprewarm_dump_now()\nRETURNS pg_catalog.int8 STRICT\nAS '$libdir/pg_prewarm', 'autoprewarm_dump_now'\nLANGUAGE C\"\nextension script file \"pg_prewarm--1.1--1.2.sql\", near line 11"

type pgPrewarmMember struct {
	name, conflict string
	signature      catalog.ProcedureSignature
	result         ids.OID
	strict         bool
	installed      catalog.InstalledRoutineDeclaration
	inputNames     *catalog.RoutineInputNames
	defaults       *catalog.RoutineLiteralDefaults
}

var pgPrewarmMembers = [...]pgPrewarmMember{
	{
		name: "pg_prewarm", conflict: pgPrewarmInstallContext,
		signature: PgPrewarmSignature, result: ids.OID(sqltype.Int8),
		installed:  catalog.InstalledRoutineDeclaration{Parallel: 's', Defaults: 4},
		inputNames: pgPrewarmInputNames, defaults: pgPrewarmDefaults,
	},
	{
		name: "autoprewarm_start_worker", conflict: autoprewarmStartInstallContext,
		result: ids.OID(sqltype.Void), strict: true,
		installed: catalog.InstalledRoutineDeclaration{Parallel: 'u'},
	},
	{
		name: "autoprewarm_dump_now", conflict: autoprewarmDumpInstallContext,
		result: ids.OID(sqltype.Int8), strict: true,
		installed: catalog.InstalledRoutineDeclaration{Parallel: 'u'},
	},
}

func (m pgPrewarmMember) display() catalog.RoutineDisplay {
	return catalog.RoutineDisplay{Language: catalog.CRoutineLanguage, Source: m.name, Binary: "$libdir/pg_prewarm", HasBinary: true}
}

func (m pgPrewarmMember) declarationMatches(p *catalog.Procedure) bool {
	return p.Implementation == StockPgPrewarm &&
		p.Signature == m.signature && p.RoutineKind == catalog.FunctionRoutine &&
		p.Result == m.result && p.Volatility == expr.Volatile && p.Strict == m.strict &&
		p.Installed == m.installed && p.InputNames == m.inputNames && p.LiteralDefaults == m.defaults &&
		p.Display == m.display() && p.DeclarationBody == nil && p.Language == (ids.ObjectAddress{}) &&
		p.SQLBody == nil && p.SQLDefaults == nil && len(p.Body) == 0
}

// Check the sealed declaration slots, not the mutable SQL member list.
func pgPrewarmInstallationRecipe(i *catalog.Installation) bool {
	if !i.Valid() || i.Implementation != StockPgPrewarm ||
		i.Provider != "pg_prewarm" || i.Version != "1.2" || len(i.Members) != len(pgPrewarmMembers) {
		return false
	}
	for slot, m := range pgPrewarmMembers {
		a := i.Members[slot]
		if a.ClassID != ids.ProcedureClassID || a.ObjectID == 0 || a.SubID != 0 {
			return false
		}
		for _, prior := range i.Members[:slot] {
			if a == prior {
				return false
			}
		}
		p, ok := i.Declarations[slot].(*catalog.Procedure)
		if !ok || p == nil || p.Address() != a || p.Origin != nil || p.Extension != i.Cohort ||
			p.Name() != m.name || p.Parallel != 0 || p.Cost != 0 || p.Rows != 0 ||
			p.SecurityDefiner || p.Configuration != nil || !m.declarationMatches(p) {
			return false
		}
	}
	return true
}

func (p *PgPrewarmProvider) Control() catalog.ExtensionControl { return p.control.Detached() }
func (*PgPrewarmProvider) Versions() catalog.ExtensionVersions {
	return catalog.ExtensionVersions{Bases: []string{"1.2"}}
}
func PgPrewarmProviderOf(p *catalog.Procedure) *PgPrewarmProvider {
	if p == nil {
		return nil
	}
	provider, _ := p.Implementation.(*PgPrewarmProvider)
	return provider
}
func (p *PgPrewarmProvider) validateRecipe(v catalog.Read, ext *catalog.Extension) error {
	if p != StockPgPrewarm || v.CatalogOwner() == nil || !currentManifest(v, ext) ||
		!pgPrewarmInstallationRecipe(ext.Installation) || len(ext.Members) != len(pgPrewarmMembers) {
		return fmt.Errorf("stuntgres: invalid pg_prewarm manifest")
	}
	for slot, a := range ext.Members {
		member, ok := v.Procedure(a)
		if !ok || member == nil || a != ext.Installation.Members[slot] || member.Origin == nil ||
			member.Origin.Installation != ext.Installation || member.Origin.Declaration != slot || member.Extension != ext.Address() {
			return fmt.Errorf("stuntgres: invalid pg_prewarm member")
		}
		if _, err := ProcedureSymbol(v, member); err != nil {
			return err
		}
	}
	return nil
}
func (p *PgPrewarmProvider) ValidateExtension(v catalog.Read, e *catalog.Extension) error {
	if e == nil || !pgPrewarmInstallationRecipe(e.Installation) {
		return fmt.Errorf("stuntgres: invalid pg_prewarm manifest")
	}
	return ValidateCurrentInstallation(v, e, p)
}
func (p *PgPrewarmProvider) ValidateProcedure(v catalog.Read, r *catalog.Procedure) error {
	return ValidateProcedureOrigin(v, r, p)
}
func ValidatePgPrewarmIdentity(v catalog.Read, p *catalog.Procedure, ref ids.ObjectRef) error {
	current, ok := v.Procedure(ref.Address)
	if v.CatalogOwner() == nil ||
		!ok ||
		p == nil ||
		current != p ||
		ref.Domain() != v.CatalogOwner().Domain ||
		ref.Epoch != v.Epoch() ||
		PgPrewarmProviderOf(p) != StockPgPrewarm {
		return fmt.Errorf("stuntgres: invalid stored pg_prewarm identity")
	}
	return StockPgPrewarm.ValidateProcedure(v, p)
}
func (p *PgPrewarmProvider) Stage(stage Stage, ext *catalog.Extension, owner authorization.PrincipalRef) error {
	ext.Members = slices.Grow(ext.Members, len(pgPrewarmMembers))
	for _, m := range pgPrewarmMembers {
		oid, err := stage.AllocateOID()
		if err != nil {
			return err
		}
		revision, err := stage.Revision()
		if err != nil {
			return err
		}
		address := ids.ObjectAddress{ClassID: ids.ProcedureClassID, ObjectID: oid}
		member := &catalog.Procedure{
			ObjectAddress:   address,
			ObjectNamespace: ext.TargetNamespace,
			Extension:       ext.Address(),
			ObjectRevision:  revision,
			ObjectName:      m.name,
			Signature:       m.signature,
			RoutineKind:     catalog.FunctionRoutine,
			Owner:           owner,
			Result:          m.result,
			Volatility:      expr.Volatile,
			Strict:          m.strict,
			Installed:       m.installed,
			InputNames:      m.inputNames,
			LiteralDefaults: m.defaults,
			Display:         m.display(),
			Implementation:  p,
		}
		if stage.LookupName(catalog.DescriptorNameKey(member)) != (ids.ObjectAddress{}) {
			return &sqlstate.Error{
				Severity:            "ERROR",
				SeverityUnlocalized: "ERROR",
				Code:                "42723",
				Message:             fmt.Sprintf("function %q already exists with same argument types", m.name),
				Context:             m.conflict,
			}
		}
		member.ACL = stage.CreationRoutineACL(owner, ext.TargetNamespace)
		if err := stage.Create(member); err != nil {
			return err
		}
		// No script GRANT/REVOKE: ordinary creation ACL is not initial history.
		ext.Members = append(ext.Members, address)
	}
	return nil
}
func ValidatePgPrewarmCall(v catalog.Read, p *catalog.Procedure, call functions.PgPrewarm) error {
	if p == nil || PgPrewarmProviderOf(p) != StockPgPrewarm || call.RoutineReference != p {
		return fmt.Errorf("stuntgres: invalid pg_prewarm call identity")
	}
	symbol, err := ProcedureSymbol(v, p)
	if err != nil {
		return err
	}
	if symbol != "pg_prewarm" {
		return fmt.Errorf("stuntgres: invalid pg_prewarm call identity")
	}
	if err := call.ValidateArguments(call.Args); err != nil {
		return err
	}
	typ, ok := v.LookupType(sqltype.Int8)
	if !ok || call.ResultUsage() != typ.Usage() {
		return fmt.Errorf("stuntgres: invalid pg_prewarm result")
	}
	return nil
}

// AutoprewarmKindOf derives the operation from the sealed declaration, never
// the current SQL label.
func AutoprewarmKindOf(v catalog.Read, p *catalog.Procedure) (functions.AutoprewarmKind, error) {
	if PgPrewarmProviderOf(p) != StockPgPrewarm {
		return 0, fmt.Errorf("stuntgres: invalid autoprewarm call identity")
	}
	symbol, err := ProcedureSymbol(v, p)
	if err != nil {
		return 0, err
	}
	switch symbol {
	case "autoprewarm_start_worker":
		return functions.AutoprewarmStart, nil
	case "autoprewarm_dump_now":
		return functions.AutoprewarmDump, nil
	default:
		return 0, fmt.Errorf("stuntgres: invalid autoprewarm call identity")
	}
}

func ValidateAutoprewarmCall(v catalog.Read, p *catalog.Procedure, call functions.Autoprewarm) error {
	kind, err := AutoprewarmKindOf(v, p)
	if err != nil {
		return err
	}
	if call.RoutineReference != p || call.Kind != kind {
		return fmt.Errorf("stuntgres: invalid autoprewarm call identity")
	}
	if err := call.ValidateShape(); err != nil {
		return err
	}
	typ, ok := v.LookupType(sqltype.ID(p.Result))
	if !ok || call.ResultUsage() != typ.Usage() {
		return fmt.Errorf("stuntgres: invalid autoprewarm result")
	}
	return nil
}

func (*PgPrewarmProvider) identifyProcedure(in identityInput) (procedureIdentity, bool) {
	if in.slot < 0 || in.slot >= len(pgPrewarmMembers) || !pgPrewarmInstallationRecipe(in.ext) {
		return procedureIdentity{}, false
	}
	m := pgPrewarmMembers[in.slot]
	return procedureIdentity{
		count: len(pgPrewarmMembers), name: m.name, signature: m.signature,
		result: m.result, kind: catalog.FunctionRoutine, volatility: expr.Volatile, strict: m.strict,
	}, m.declarationMatches(in.p)
}
