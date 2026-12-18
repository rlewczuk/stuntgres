package pgcatalog

import (
	"fmt"

	"stuntgres/internal/engine/authorization"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/sqltype"
)

// InfoColumnPrivilegesOID is a native source identity, not PostgreSQL's allocated OID.
const InfoColumnPrivilegesOID ids.OID = 16259

func captureInfoColumnPrivileges(in Input) ([][]sqltype.Value, error) {
	return captureColumnPrivileges(in, InfoColumnPrivilegesOID, "column_privileges", true)
}

// Raw grantability belongs in the UNION key: ownership can subsequently turn
// distinct false/true origins into two identical YES rows.
type columnGrantOrigin struct {
	grantor   authorization.PrincipalRef
	grantee   authorization.ACLGrantee
	privilege authorization.Privileges
	option    bool
}

func captureColumnPrivileges(in Input, sourceOID ids.OID, sourceName string, includePublicName bool) ([][]sqltype.Value, error) {
	ctx := in.Context
	domains, bases, err := validateInfoACLSource(in, sourceOID, sourceName, 8, []sqltype.ID{13248, 13248, 13248, 13248, 13248, 13248, 13246, 13256})
	if err != nil {
		return nil, err
	}
	projector, err := newACLOriginProjector(in)
	if err != nil {
		return nil, err
	}
	rows := make([][]sqltype.Value, 0)
	seen := make(map[columnGrantOrigin]struct{})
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
			return nil, fmt.Errorf("stuntgres: missing column privilege namespace")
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
				Privileges: authorization.ColumnGrantPrivileges,
			}
			entries = baseline[:]
		}
		for index, attribute := range relation.Attributes {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			if attribute <= 0 {
				continue
			}
			if index >= len(relation.Columns) {
				return nil, fmt.Errorf("stuntgres: invalid column privilege attribute")
			}
			clear(seen)
			// Table expansion and the real column ACL share a raw-origin UNION.
			for _, origins := range [2][]authorization.ACLEntry{entries, relation.Security.ColumnACL[attribute].Entries} {
				for _, entry := range origins {
					if err := ctx.Err(); err != nil {
						return nil, err
					}
					if entry.Privileges&authorization.ColumnGrantPrivileges == 0 {
						continue
					}
					grantorName, granteeName, ownerGrantee, visible, _, err := projector.origin(ctx, entry, relation.Owner, includePublicName, includePublicName, 0)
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
						{authorization.ReferencesPrivilege, "REFERENCES"},
					} {
						if err := ctx.Err(); err != nil {
							return nil, err
						}
						if entry.Privileges&privilege.mask == 0 {
							continue
						}
						option := entry.GrantOptions&privilege.mask != 0
						key := columnGrantOrigin{entry.Grantor, entry.Grantee, privilege.mask, option}
						if _, duplicate := seen[key]; duplicate {
							continue
						}
						seen[key] = struct{}{}
						grantable := "NO"
						if aclEntryGrantable(entry, ownerGrantee, privilege.mask) {
							grantable = "YES"
						}
						values := [8]string{grantorName, granteeName, database, namespace.Name(), relation.Name(), relation.Columns[index].Name, privilege.name, grantable}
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
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return rows, nil
}
