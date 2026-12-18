package pgcatalog

import (
	"fmt"

	"stuntgres/internal/engine/authorization"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/sqltype"
)

// InfoRoleUdtGrantsOID is a native source identity, not PostgreSQL's allocated OID.
const InfoRoleUdtGrantsOID ids.OID = 16221

// Project actual type ACL origins whose grantor or grantee is enabled.
func captureInfoRoleUdtGrants(in Input) ([][]sqltype.Value, error) {
	return captureUdtPrivileges(in, InfoRoleUdtGrantsOID, "role_udt_grants", false)
}

// Project ACL origins, not effective rights. PUBLIC visibility is source-specific;
// owner authority changes grantability without inventing ACL entries.
func captureUdtPrivileges(in Input, sourceOID ids.OID, sourceName string, includePublic bool) ([][]sqltype.Value, error) {
	ctx := in.Context
	domains, bases, err := validateInfoACLSource(in, sourceOID, sourceName, 7, []sqltype.ID{13248, 13248, 13248, 13248, 13248, 13246, 13256})
	if err != nil {
		return nil, err
	}
	projector, err := newACLOriginProjector(in)
	if err != nil {
		return nil, err
	}
	rows := make([][]sqltype.Value, 0)
	database := in.Runtime.DatabaseName()
	for _, descriptor := range in.Catalog.Descriptors() {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		udt, ok := descriptor.(*catalog.Type)
		if !ok {
			continue
		}
		if udt.SQLType == nil {
			return nil, fmt.Errorf("stuntgres: missing type descriptor authority")
		}
		if udt.SQLType.IsArray() || udt.SQLType.IsDomain() {
			continue
		}
		if udt.OwningRelation == (ids.ObjectAddress{}) {
			if !udt.SQLType.IsComposite() {
				continue
			}
			// The canonical pg_statistic description has a genuine composite
			// type/ACL identity, but deliberately grants no relation reader.
			// Validate its fixed self-owned authority rather than inventing a
			// backing relation or accepting arbitrary unbacked composites.
			if !udt.SQLType.Usage().CatalogNullUsage() {
				return nil, fmt.Errorf("stuntgres: missing composite relation authority")
			}
			if err := in.Runtime.ValidateType(in.Catalog, udt); err != nil {
				return nil, err
			}
		} else {
			relation, ok := in.Catalog.Relation(udt.OwningRelation)
			if !ok || relation.RowType != udt.SQLType.ID() {
				return nil, fmt.Errorf("stuntgres: foreign row type authority")
			}
		}
		namespace, ok := in.Catalog.Namespace(udt.Namespace())
		if !ok {
			return nil, fmt.Errorf("stuntgres: missing type privilege namespace")
		}
		if _, err := in.Roles.Descriptor(udt.Owner); err != nil {
			return nil, err
		}
		acl, err := in.Runtime.ObjectACL(in.Catalog, udt.Address())
		if err != nil {
			return nil, err
		}
		entries := acl.Entries
		var baseline [2]authorization.ACLEntry
		if !acl.Explicit {
			baseline[0] = authorization.ACLEntry{Grantor: udt.Owner, Grantee: authorization.ACLGrantee{Role: udt.Owner}, Privileges: authorization.UsagePrivilege}
			baseline[1] = authorization.ACLEntry{Grantor: udt.Owner, Grantee: authorization.ACLGrantee{Public: true}, Privileges: authorization.UsagePrivilege}
			entries = baseline[:]
		}
		for _, entry := range entries {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			grantorName, granteeName, _, visible, canGrant, err := projector.origin(ctx, entry, udt.Owner, includePublic, false, authorization.UsagePrivilege)
			if err != nil {
				return nil, err
			}
			if !visible || entry.Privileges&authorization.UsagePrivilege == 0 {
				continue
			}
			grantable := "NO"
			if canGrant {
				grantable = "YES"
			}
			values := [7]string{grantorName, granteeName, database, namespace.Name(), udt.Name(), "TYPE USAGE", grantable}
			row := make([]sqltype.Value, 7)
			for i, value := range values {
				row[i], err = domains[i].Wrap(sqltype.String(bases[i], value))
				if err != nil {
					return nil, err
				}
			}
			rows = append(rows, row)
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return rows, nil
}
