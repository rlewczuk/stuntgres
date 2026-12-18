package pgcatalog

import (
	"fmt"

	"stuntgres/internal/engine/authorization"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/sqltype"
)

// InfoRoleTableGrantsOID is a native source identity, not PostgreSQL's allocated OID.
const InfoRoleTableGrantsOID ids.OID = 16218

// Project actual table ACL origins whose grantor or grantee is enabled. This is
// not an effective-rights summary: PUBLIC access alone does not reveal origins,
// and owner authority changes grantability without inventing ACL entries.
func captureInfoRoleTableGrants(in Input) ([][]sqltype.Value, error) {
	return captureTableGrantPrivileges(in, InfoRoleTableGrantsOID, "role_table_grants", false)
}

// The two views share ACL origins and grantability, but only table_privileges
// exposes PUBLIC origins independently of an enabled grantor.
func captureTableGrantPrivileges(in Input, sourceOID ids.OID, sourceName string, includePublic bool) ([][]sqltype.Value, error) {
	ctx := in.Context
	domains, bases, err := validateInfoACLSource(in, sourceOID, sourceName, 8, []sqltype.ID{13248, 13248, 13248, 13248, 13248, 13246, 13256, 13256})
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
		relation, ok := descriptor.(*catalog.Relation)
		if !ok {
			continue
		}
		switch relation.RelationKind {
		case catalog.TableRelation, catalog.ViewRelation, catalog.ForeignRelation, catalog.PartitionedRelation, catalog.CatalogRelation:
		default:
			continue
		}
		namespace := in.Catalog.Get(relation.Namespace())
		if namespace == nil {
			return nil, fmt.Errorf("stuntgres: missing table privilege namespace")
		}
		if _, err := in.Roles.Descriptor(relation.Owner); err != nil {
			return nil, err
		}
		entries := relation.Security.ACL.Entries
		var baseline [1]authorization.ACLEntry
		if !relation.Security.ACL.Explicit {
			baseline[0] = authorization.ACLEntry{
				Grantor:    relation.Owner,
				Grantee:    authorization.ACLGrantee{Role: relation.Owner},
				Privileges: authorization.TableGrantPrivileges,
			}
			entries = baseline[:]
		}
		for _, entry := range entries {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			grantorName, granteeName, ownerGrantee, visible, _, err := projector.origin(ctx, entry, relation.Owner, includePublic, false, authorization.TableGrantPrivileges&^authorization.MaintainPrivilege)
			if err != nil {
				return nil, err
			}
			if !visible {
				continue
			}
			for _, privilege := range [...]struct {
				mask authorization.Privileges
				name string
			}{
				{authorization.SelectPrivilege, "SELECT"},
				{authorization.InsertPrivilege, "INSERT"},
				{authorization.UpdatePrivilege, "UPDATE"},
				{authorization.DeletePrivilege, "DELETE"},
				{authorization.TruncatePrivilege, "TRUNCATE"},
				{authorization.ReferencesPrivilege, "REFERENCES"},
				{authorization.TriggerPrivilege, "TRIGGER"},
			} {
				if err := ctx.Err(); err != nil {
					return nil, err
				}
				if entry.Privileges&privilege.mask == 0 {
					continue
				}
				grantable, hierarchy := "NO", "NO"
				if aclEntryGrantable(entry, ownerGrantee, privilege.mask) {
					grantable = "YES"
				}
				if privilege.mask == authorization.SelectPrivilege {
					hierarchy = "YES"
				}
				values := [8]string{grantorName, granteeName, database, namespace.Name(), relation.Name(), privilege.name, grantable, hierarchy}
				row := make([]sqltype.Value, 8)
				for i, value := range values {
					row[i], err = domains[i].Wrap(sqltype.String(bases[i], value))
					if err != nil {
						return nil, err
					}
				}
				rows = append(rows, row)
			}
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return rows, nil
}
