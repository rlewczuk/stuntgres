package extension

import (
	"fmt"

	"stuntgres/internal/engine/authorization"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/sqlstate"
)

type postgresFDWProvider struct{ control catalog.ExtensionControl }

var StockPostgresFDW = &postgresFDWProvider{control: catalog.ExtensionControl{Version: "1.2", Superuser: true, Relocatable: true, Comment: new("foreign-data wrapper for remote PostgreSQL servers")}}
var postgresFDWHandler = &catalog.ForeignProcedure{Wrapper: StockPostgresFDW}
var postgresFDWValidator = &catalog.ForeignProcedure{}

const (
	postgresFDWHandlerSlot = iota
	postgresFDWValidatorSlot
	postgresFDWWrapperSlot
	postgresFDWListSlot
	postgresFDWDisconnectSlot
	postgresFDWDisconnectAllSlot
)

type postgresFDWMemberDeclaration struct {
	name, cSymbol string
	signature     catalog.ProcedureSignature
	result        ids.OID
	foreign       *catalog.ForeignProcedure
	installed     catalog.InstalledRoutineDeclaration
	defaults      *catalog.RoutineLiteralDefaults
	operation     catalog.PostgresFDWConnectionOperation
	collision     string
}

var postgresFDWDeclarations = [...]postgresFDWMemberDeclaration{
	postgresFDWHandlerSlot: {
		name:      "postgres_fdw_handler",
		signature: catalog.ForeignHandlerSignature,
		result:    3115,
		foreign:   postgresFDWHandler,
		installed: catalog.InstalledRoutineDeclaration{Parallel: 'u'},
		collision: "SQL statement \"CREATE FUNCTION postgres_fdw_handler()\nRETURNS fdw_handler\nAS '$libdir/postgres_fdw'\nLANGUAGE C STRICT\"\nextension script file \"postgres_fdw--1.0.sql\", near line 6",
	},
	postgresFDWValidatorSlot: {
		name:      "postgres_fdw_validator",
		signature: catalog.ForeignValidatorSignature,
		result:    2278,
		foreign:   postgresFDWValidator,
		installed: catalog.InstalledRoutineDeclaration{Parallel: 'u'},
		collision: "SQL statement \"CREATE FUNCTION postgres_fdw_validator(text[], oid)\nRETURNS void\nAS '$libdir/postgres_fdw'\nLANGUAGE C STRICT\"\nextension script file \"postgres_fdw--1.0.sql\", near line 11",
	},
	postgresFDWWrapperSlot: {
		name:      "postgres_fdw",
		collision: "SQL statement \"CREATE FOREIGN DATA WRAPPER postgres_fdw\n  HANDLER postgres_fdw_handler\n  VALIDATOR postgres_fdw_validator\"\nextension script file \"postgres_fdw--1.0.sql\", near line 16",
	},
	postgresFDWListSlot: {
		name:      "postgres_fdw_get_connections",
		cSymbol:   "postgres_fdw_get_connections_1_2",
		signature: "16",
		result:    2249,
		installed: catalog.InstalledRoutineDeclaration{
			ArgumentNames: [4]string{"check_conn"},
			Parallel:      'r',
			ReturnsSet:    true,
			Rows:          1000,
			Defaults:      1,
			Outputs: catalog.NewRoutineOutputs([]ids.OID{25, 25, 16, 16, 16, 23},
				"check_conn", "server_name", "user_name", "valid", "used_in_xact", "closed", "remote_backend_pid"),
		},
		defaults:  catalog.NewRoutineLiteralDefaults(catalog.RoutineLiteral{SourceType: 16, Text: "false"}),
		operation: catalog.PostgresFDWList,
		collision: `SQL statement "CREATE FUNCTION postgres_fdw_get_connections (
    IN check_conn boolean DEFAULT false, OUT server_name text,
    OUT user_name text, OUT valid boolean, OUT used_in_xact boolean,
    OUT closed boolean, OUT remote_backend_pid int4)
RETURNS SETOF record
AS '$libdir/postgres_fdw', 'postgres_fdw_get_connections_1_2'
LANGUAGE C STRICT PARALLEL RESTRICTED"
extension script file "postgres_fdw--1.1--1.2.sql", near line 12`,
	},
	postgresFDWDisconnectSlot: {
		name:      "postgres_fdw_disconnect",
		signature: "25",
		result:    16,
		installed: catalog.InstalledRoutineDeclaration{Parallel: 'r'},
		operation: catalog.PostgresFDWDisconnect,
		collision: `SQL statement "CREATE FUNCTION postgres_fdw_disconnect (text)
RETURNS bool
AS '$libdir/postgres_fdw'
LANGUAGE C STRICT PARALLEL RESTRICTED"
extension script file "postgres_fdw--1.0--1.1.sql", near line 12`,
	},
	postgresFDWDisconnectAllSlot: {
		name:      "postgres_fdw_disconnect_all",
		result:    16,
		installed: catalog.InstalledRoutineDeclaration{Parallel: 'r'},
		operation: catalog.PostgresFDWDisconnectAll,
		collision: `SQL statement "CREATE FUNCTION postgres_fdw_disconnect_all ()
RETURNS bool
AS '$libdir/postgres_fdw'
LANGUAGE C STRICT PARALLEL RESTRICTED"
extension script file "postgres_fdw--1.0--1.1.sql", near line 17`,
	},
}

func (d *postgresFDWMemberDeclaration) symbol() string {
	if d.cSymbol != "" {
		return d.cSymbol
	}
	return d.name
}

func (d *postgresFDWMemberDeclaration) display() catalog.RoutineDisplay {
	return catalog.RoutineDisplay{Language: catalog.CRoutineLanguage, Source: d.symbol(), Binary: "$libdir/postgres_fdw", HasBinary: true}
}

func (p *postgresFDWProvider) Control() catalog.ExtensionControl { return p.control.Detached() }
func (*postgresFDWProvider) Versions() catalog.ExtensionVersions {
	return catalog.ExtensionVersions{Bases: []string{"1.2"}}
}
func (p *postgresFDWProvider) ValidateExtension(v catalog.Read, e *catalog.Extension) error {
	return ValidateCurrentInstallation(v, e, p)
}
func (p *postgresFDWProvider) ValidateProcedure(v catalog.Read, d *catalog.Procedure) error {
	return ValidateProcedureOrigin(v, d, p)
}
func (p *postgresFDWProvider) SupportsValidator(d *catalog.Procedure) bool {
	return p == StockPostgresFDW && d != nil && d.Implementation == p && d.Foreign == postgresFDWValidator
}
func (p *postgresFDWProvider) SupportsHandler(d *catalog.Procedure) bool {
	return p == StockPostgresFDW && d != nil && d.Implementation == p && d.Foreign == postgresFDWHandler
}
func (*postgresFDWProvider) HandlerToken(token *catalog.ForeignProcedure) bool {
	return token == postgresFDWHandler
}
func (p *postgresFDWProvider) validateRecipe(v catalog.Read, e *catalog.Extension) error {
	if p != StockPostgresFDW || !currentManifest(v, e) || e.Name() != "postgres_fdw" || e.Version != "1.2" || len(e.Members) != len(postgresFDWDeclarations) {
		return InvalidProviderDescriptor()
	}
	return validatePostgresFDWRecipe(v, e.Installation)
}

func (decl *postgresFDWMemberDeclaration) matchesProcedure(d *catalog.Procedure) bool {
	return d != nil &&
		d.Implementation == StockPostgresFDW &&
		d.Foreign == decl.foreign &&
		d.Signature == decl.signature &&
		d.Result == decl.result &&
		d.RoutineKind == catalog.FunctionRoutine &&
		d.Strict &&
		d.Volatility == expr.Volatile &&
		d.Installed == decl.installed &&
		d.Display == decl.display() &&
		d.SQL == nil &&
		d.Builtin == nil &&
		d.Aggregate == nil &&
		d.SQLBody == nil &&
		d.SQLDefaults == nil &&
		d.DeclarationBody == nil &&
		d.LiteralDefaults == decl.defaults &&
		d.InputNames == nil &&
		d.RangeConstructor == nil &&
		d.Host == nil &&
		d.HostHandler == nil &&
		d.HostConversion == nil &&
		d.Sepgsql == nil &&
		d.PLHandler == catalog.NoPLHandler &&
		d.AccessMethod == catalog.NoAccessMethod &&
		d.BrinSupport == 0 &&
		d.GinSupport == 0 &&
		d.Conversion.Name() == "" &&
		d.Dictionary == (ids.ObjectAddress{}) &&
		d.Language == (ids.ObjectAddress{}) &&
		d.SnowballHelper == catalog.NoSnowballHelper &&
		!d.SecurityDefiner &&
		d.Configuration == nil &&
		len(d.Body) == 0 &&
		len(d.DeclarationDependencies) == 0 &&
		d.Transforms == nil
}
func validatePostgresFDWRecipe(v catalog.Read, installation *catalog.Installation) error {
	if !installation.Valid() ||
		installation.Provider != "postgres_fdw" ||
		installation.Version != "1.2" ||
		installation.Implementation != StockPostgresFDW ||
		v.CatalogOwner() == nil ||
		v.CatalogOwner().Extensions["postgres_fdw"] != StockPostgresFDW ||
		len(installation.Members) != len(postgresFDWDeclarations) {
		return InvalidProviderDescriptor()
	}
	for slot := range postgresFDWDeclarations {
		if slot == postgresFDWWrapperSlot {
			continue
		}
		decl := &postgresFDWDeclarations[slot]
		a := installation.Members[slot]
		canonical, ok := installation.Declarations[slot].(*catalog.Procedure)
		if !ok ||
			a.ClassID != ids.ProcedureClassID ||
			a.ObjectID == 0 ||
			a.SubID != 0 ||
			!decl.matchesProcedure(canonical) ||
			canonical.Name() != decl.name ||
			canonical.Address() != a ||
			canonical.Origin != nil ||
			canonical.Parallel != 0 || canonical.Cost != 0 || canonical.Rows != 0 {
			return InvalidProviderDescriptor()
		}
		if d := v.Get(a); d != nil {
			live, ok := d.(*catalog.Procedure)
			if !ok ||
				!decl.matchesProcedure(live) ||
				live.Address() != a ||
				live.Revision() == 0 ||
				live.Origin == nil ||
				live.Origin.Installation != installation ||
				live.Origin.Declaration != slot ||
				live.Owner.ID() == 0 ||
				live.Owner != v.CatalogOwner().Principals.Principal(live.Owner.ID()) ||
				v.NameAddress(catalog.DescriptorNameKey(live)) != a {
				return InvalidProviderDescriptor()
			}
			if _, exists := v.Namespace(live.Namespace()); !exists {
				return InvalidProviderDescriptor()
			}
			if err := catalog.ValidateExtensionMembership(v, live); err != nil {
				return err
			}
		}
	}
	canonical, ok := installation.Declarations[postgresFDWWrapperSlot].(*catalog.ForeignObject)
	a := installation.Members[postgresFDWWrapperSlot]
	if !ok ||
		canonical == nil ||
		a.ClassID != ids.ForeignWrapperClassID ||
		a.ObjectID == 0 ||
		a.SubID != 0 ||
		canonical.Address() != a ||
		canonical.Name() != postgresFDWDeclarations[postgresFDWWrapperSlot].name ||
		canonical.Origin != nil ||
		!postgresFDWWrapperShape(canonical, installation) {
		return InvalidProviderDescriptor()
	}
	if d := v.Get(a); d != nil {
		live, ok := d.(*catalog.ForeignObject)
		if !ok ||
			live == nil ||
			live.Address() != a ||
			live.Revision() == 0 ||
			live.Origin == nil ||
			live.Origin.Installation != installation ||
			live.Origin.Declaration != postgresFDWWrapperSlot ||
			!postgresFDWWrapperShape(live, installation) ||
			live.Owner.ID() == 0 ||
			live.Owner != v.CatalogOwner().Principals.Principal(live.Owner.ID()) ||
			v.NameAddress(catalog.DescriptorNameKey(live)) != a {
			return InvalidProviderDescriptor()
		}
		if err := catalog.ValidateExtensionMembership(v, live); err != nil {
			return err
		}
	}
	return nil
}
func postgresFDWWrapperShape(d *catalog.ForeignObject, i *catalog.Installation) bool {
	return d.Handler == i.Members[postgresFDWHandlerSlot] &&
		d.Validator == i.Members[postgresFDWValidatorSlot] &&
		len(d.Options) == 0 &&
		d.Wrapper == (ids.ObjectAddress{}) &&
		d.Server == (ids.ObjectAddress{}) &&
		d.MappedRole == (authorization.PrincipalRef{}) &&
		d.MappedName == "" &&
		d.ServerType == nil &&
		d.Version == nil
}
func validatedPostgresFDWProcedure(v catalog.Read, d *catalog.Procedure) (*postgresFDWMemberDeclaration, error) {
	if d == nil || d.Implementation != StockPostgresFDW || v.Get(d.Address()) != d || d.Origin == nil {
		return nil, InvalidProviderDescriptor()
	}
	slot := d.Origin.Declaration
	if slot < 0 || slot >= len(postgresFDWDeclarations) || slot == postgresFDWWrapperSlot {
		return nil, InvalidProviderDescriptor()
	}
	installation := d.Origin.Installation
	if err := validatePostgresFDWRecipe(v, installation); err != nil {
		return nil, err
	}
	if installation.Members[slot] != d.Address() {
		return nil, InvalidProviderDescriptor()
	}
	return &postgresFDWDeclarations[slot], nil
}

func postgresFDWProcedureName(v catalog.Read, d *catalog.Procedure, selection procedureNameKind) (string, error) {
	decl, err := validatedPostgresFDWProcedure(v, d)
	if err != nil {
		return "", err
	}
	if selection == procedureSymbol {
		return decl.symbol(), nil
	}
	return decl.name, nil
}

// ConnectionOperation selects the operation from the authenticated released
// declaration, never from the routine's current SQL name or its C display.
func (p *postgresFDWProvider) ConnectionOperation(v catalog.Read, d *catalog.Procedure) (catalog.PostgresFDWConnectionOperation, error) {
	if p != StockPostgresFDW {
		return 0, InvalidProviderDescriptor()
	}
	decl, err := validatedPostgresFDWProcedure(v, d)
	if err != nil {
		return 0, err
	}
	if decl.operation == 0 {
		return 0, InvalidProviderDescriptor()
	}
	return decl.operation, nil
}
func (p *postgresFDWProvider) ValidateForeign(v catalog.Read, d *catalog.ForeignObject) error {
	if p != StockPostgresFDW || d == nil || v.Get(d.Address()) != d || d.Origin == nil || d.Origin.Declaration != postgresFDWWrapperSlot {
		return InvalidProviderDescriptor()
	}
	installation := d.Origin.Installation
	if err := validatePostgresFDWRecipe(v, installation); err != nil {
		return err
	}
	if installation.Members[postgresFDWWrapperSlot] != d.Address() {
		return InvalidProviderDescriptor()
	}
	return nil
}
func (p *postgresFDWProvider) Stage(stage Stage, ext *catalog.Extension, owner authorization.PrincipalRef) error {
	members := make([]ids.ObjectAddress, len(postgresFDWDeclarations))
	// Install in release-script order for collisions, retaining the manifest's
	// slot order for declaration identity and controlled replay.
	for _, slot := range [...]int{postgresFDWHandlerSlot, postgresFDWValidatorSlot, postgresFDWWrapperSlot, postgresFDWDisconnectSlot, postgresFDWDisconnectAllSlot, postgresFDWListSlot} {
		decl := &postgresFDWDeclarations[slot]
		oid, err := stage.AllocateOID()
		if err != nil {
			return err
		}
		revision, err := stage.Revision()
		if err != nil {
			return err
		}
		if slot != postgresFDWWrapperSlot {
			a := ids.ObjectAddress{ClassID: ids.ProcedureClassID, ObjectID: oid}
			d := &catalog.Procedure{
				ObjectAddress:   a,
				ObjectNamespace: ext.TargetNamespace,
				Extension:       ext.Address(),
				ObjectRevision:  revision,
				ObjectName:      decl.name,
				Owner:           owner,
				RoutineKind:     catalog.FunctionRoutine,
				Signature:       decl.signature,
				Result:          decl.result,
				Strict:          true,
				Volatility:      expr.Volatile,
				Implementation:  p,
				Foreign:         decl.foreign,
				Installed:       decl.installed,
				Display:         decl.display(),
				LiteralDefaults: decl.defaults,
			}
			if stage.LookupName(catalog.DescriptorNameKey(d)) != (ids.ObjectAddress{}) {
				return &sqlstate.Error{
					Severity:            "ERROR",
					SeverityUnlocalized: "ERROR",
					Code:                "42723",
					Message:             fmt.Sprintf("function %q already exists with same argument types", decl.name),
					Context:             decl.collision,
				}
			}
			if decl.operation != 0 {
				d.ACL = stage.CreationRoutineACL(owner, ext.TargetNamespace)
			}
			if err := stage.Create(d); err != nil {
				return err
			}
			members[slot] = a
		} else {
			a := ids.ObjectAddress{ClassID: ids.ForeignWrapperClassID, ObjectID: oid}
			d := &catalog.ForeignObject{
				ObjectAddress:  a,
				Extension:      ext.Address(),
				ObjectRevision: revision,
				ObjectName:     decl.name,
				Owner:          owner,
				Handler:        members[postgresFDWHandlerSlot],
				Validator:      members[postgresFDWValidatorSlot],
			}
			if stage.LookupName(catalog.DescriptorNameKey(d)) != (ids.ObjectAddress{}) {
				return &sqlstate.Error{Severity: "ERROR", SeverityUnlocalized: "ERROR", Code: "42710", Message: `foreign-data wrapper "postgres_fdw" already exists`, Context: decl.collision}
			}
			if err := stage.Create(d); err != nil {
				return err
			}
			members[slot] = a
		}
	}
	ext.Members = members
	return nil
}
