package catalogreplace

import (
	"stuntgres/internal/engine/authorization"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/routine"
	"stuntgres/internal/engine/stored"
	"stuntgres/internal/engine/tsdict"
	"stuntgres/internal/engine/typedef"
	"stuntgres/internal/sqltype"
)

// unitSource is the catalog fixture of this package's unit tests. fdwUnitSource
// builds the same state as the function of that name in package control.
type unitSource struct {
	State     *catalog.State
	Catalog   catalog.Read
	Bootstrap authorization.PrincipalRef
}

func fdwUnitAddress(class, oid ids.OID) ids.ObjectAddress {
	return ids.ObjectAddress{ClassID: class, ObjectID: oid}
}

func fdwUnitSource() (unitSource, *catalog.ForeignObject, *catalog.ForeignObject, *catalog.ForeignObject) {
	domain := new(authorization.Domain)
	roles := authorization.Seed(domain)
	owner := domain.Principal(10)
	state := catalog.NewState(1)
	// Full capture always inspects the initialized namespace/collation,
	// conversion, and dictionary manifests, even when the selected user graph
	// is SQL/MED. Use the real seed declarations and capabilities, not omitted
	// seeds that would manufacture bootstrap DROP/repair output.
	roleView := roles.Read(owner)
	var aclTypes []*sqltype.Descriptor
	for _, typ := range sqltype.Builtins() {
		element := typ
		if typ.IsArray() {
			element = typ.Element()
		}
		if element.ID() == sqltype.ACLItem || element.ID() == sqltype.Int4 {
			aclTypes = append(aclTypes, typ)
		}
	}
	catalog.InstallBuiltinTypes(state, aclTypes, owner)
	for _, seed := range []struct {
		oid  ids.OID
		name string
	}{{ids.PGCatalogNamespaceOID, "pg_catalog"}, {ids.PGToastNamespaceOID, "pg_toast"}, {ids.PublicNamespaceOID, "public"}, {13229, "information_schema"}} {
		namespaceOwner := owner
		if seed.oid == ids.PublicNamespaceOID {
			namespaceOwner = roleView.LookupRef("pg_database_owner")
		}
		namespace := &catalog.Namespace{ObjectAddress: fdwUnitAddress(ids.NamespaceClassID, seed.oid), ObjectName: seed.name, ObjectRevision: 1, Owner: namespaceOwner, Comment: catalog.NamespaceCommentBaseline(seed.oid)}
		if seed.oid != ids.PGToastNamespaceOID {
			namespace.ACL = authorization.ACLValue{Explicit: true, Entries: []authorization.ACLEntry{
				{Grantor: namespaceOwner, Grantee: authorization.ACLGrantee{Role: namespaceOwner}, Privileges: authorization.UsagePrivilege | authorization.CreatePrivilege},
				{Grantor: namespaceOwner, Grantee: authorization.ACLGrantee{Public: true}, Privileges: authorization.UsagePrivilege},
			}}
		}
		state.SetDescriptor(namespace.Address(), namespace)
		state.BindName(catalog.DescriptorNameKey(namespace), namespace.Address())
	}
	for _, seed := range catalog.BuiltinCollations {
		collation := seed
		collation.Owner = owner
		state.SetDescriptor(collation.Address(), &collation)
		state.BindName(catalog.DescriptorNameKey(&collation), collation.Address())
	}
	procedures := typedef.BuiltinConversionProcedures(owner)
	for i := range procedures {
		procedure := &procedures[i]
		state.SetDescriptor(procedure.Address(), procedure)
		state.BindName(catalog.DescriptorNameKey(procedure), procedure.Address())
	}
	for _, seed := range catalog.BuiltinConversions {
		conversion := seed
		conversion.Owner = owner
		conversion.ObjectNamespace = fdwUnitAddress(ids.NamespaceClassID, ids.PGCatalogNamespaceOID)
		conversion.ObjectRevision = 1
		state.SetDescriptor(conversion.Address(), &conversion)
		state.BindName(catalog.DescriptorNameKey(&conversion), conversion.Address())
	}
	catalog.InstallBuiltinDictionaries(state, owner, tsdict.DefaultSimpleDictionary)
	// A partial SQL/MED fixture still needs the complete real template/helper
	// closure inspected by full capture. Derive it from the installed seeds,
	// rather than retaining a simple-only helper allowlist.
	dictionaryHelpers := make(map[ids.ObjectAddress]bool)
	for _, descriptor := range state.Descriptors() {
		if template, ok := descriptor.(*catalog.TSTemplate); ok {
			dictionaryHelpers[template.Init] = true
			dictionaryHelpers[template.Lexize] = true
		}
	}
	dictionaryProcedures := routine.BuiltinProcedures(owner)
	for i := range dictionaryProcedures {
		procedure := &dictionaryProcedures[i]
		if !dictionaryHelpers[procedure.Address()] {
			continue
		}
		state.SetDescriptor(procedure.Address(), procedure)
		state.BindName(catalog.DescriptorNameKey(procedure), procedure.Address())
	}
	wrapper := &catalog.ForeignObject{ObjectAddress: fdwUnitAddress(ids.ForeignWrapperClassID, 90003), ObjectRevision: 1, ObjectName: `w"quoted`, Owner: owner, Options: []catalog.ForeignOption{{Name: "tag", Value: "first"}, {Name: "empty", Value: ""}}}
	empty := ""
	server := &catalog.ForeignObject{ObjectAddress: fdwUnitAddress(ids.ForeignServerClassID, 90002), ObjectRevision: 1, ObjectName: "s", Owner: owner, Wrapper: wrapper.Address(), ServerType: &empty, Options: []catalog.ForeignOption{{Name: "path", Value: "a'b\\c\nnext"}}}
	mapping := &catalog.ForeignObject{ObjectAddress: fdwUnitAddress(ids.ForeignMappingClassID, 90001), ObjectRevision: 1, Owner: owner, MappedRole: owner, Server: server.Address(), Options: []catalog.ForeignOption{{Name: "secret", Value: "synthetic O'Brien\\tail\nnext"}, {Name: "empty", Value: ""}}}
	mapping.ObjectName = catalog.ForeignMappingName(server.Address(), mapping.MappedRole)
	for _, d := range []*catalog.ForeignObject{wrapper, server, mapping} {
		state.SetDescriptor(d.Address(), d)
		state.BindName(catalog.DescriptorNameKey(d), d.Address())
	}
	view := catalog.NewRead(&catalog.Owner{Principals: domain, Providers: map[ids.OID]catalog.Provider{ids.ProcedureClassID: stored.ProcedureProvider{}}}, state)
	return unitSource{State: state, Catalog: view, Bootstrap: owner}, wrapper, server, mapping
}
