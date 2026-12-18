package pgcatalog

import (
	"fmt"

	"stuntgres/internal/engine/authorization"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/sqltype"
)

// InfoUsagePrivilegesOID is a native source identity, not PostgreSQL's allocated OID.
const InfoUsagePrivilegesOID ids.OID = 16233

// captureInfoUsagePrivileges includes PUBLIC origins independently of enabled roles.
func captureInfoUsagePrivileges(in Input) ([][]sqltype.Value, error) {
	return captureUsagePrivileges(in, InfoUsagePrivilegesOID, "usage_privileges", true)
}

// Project ACL origins, not effective rights. Membership controls visibility and
// named-grantee ownership controls grantability without inventing entries.
func captureUsagePrivileges(in Input, sourceOID ids.OID, sourceName string, includePublic bool) ([][]sqltype.Value, error) {
	ctx := in.Context
	domains, bases, err := validateInfoACLSource(in, sourceOID, sourceName, 8, []sqltype.ID{13248, 13248, 13248, 13248, 13248, 13246, 13246, 13256})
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
		var owner authorization.PrincipalRef
		var family string
		var entries []authorization.ACLEntry
		var baseline [2]authorization.ACLEntry
		switch object := descriptor.(type) {
		case *catalog.Type:
			if object.SQLType == nil {
				return nil, fmt.Errorf("stuntgres: missing type descriptor authority")
			}
			if !object.SQLType.IsDomain() {
				continue
			}
			owner, family = object.Owner, "DOMAIN"
		case *catalog.Relation:
			if object.RelationKind != catalog.SequenceRelation {
				continue
			}
			owner, family = object.Owner, "SEQUENCE"
		case *catalog.ForeignObject:
			switch object.Address().ClassID {
			case ids.ForeignWrapperClassID:
				family = "FOREIGN DATA WRAPPER"
			case ids.ForeignServerClassID:
				family = "FOREIGN SERVER"
			default:
				continue
			}
			owner = object.Owner
		case *catalog.Collation:
			// The database catalog's encoding is UTF8 (6); -1 is universal.
			if object.Encoding != -1 && object.Encoding != nativeDatabaseEncodingID {
				continue
			}
			owner, family = object.Owner, "COLLATION"
		default:
			continue
		}
		schema := ""
		if family != "FOREIGN DATA WRAPPER" && family != "FOREIGN SERVER" {
			namespace, ok := in.Catalog.Namespace(descriptor.Namespace())
			if !ok {
				return nil, fmt.Errorf("stuntgres: missing usage privilege namespace")
			}
			schema = namespace.Name()
		}
		if _, err := in.Roles.Descriptor(owner); err != nil {
			return nil, err
		}
		if family == "COLLATION" {
			baseline[0] = authorization.ACLEntry{Grantor: owner, Grantee: authorization.ACLGrantee{Public: true}, Privileges: authorization.UsagePrivilege}
			entries = baseline[:1]
		} else {
			acl, err := in.Runtime.ObjectACL(in.Catalog, descriptor.Address())
			if err != nil {
				return nil, err
			}
			entries = acl.Entries
			if !acl.Explicit {
				// Released usage_privileges uses acldefault('r'), not 's',
				// for a raw-NULL sequence: that default has no USAGE origin.
				entries = nil
				if family != "SEQUENCE" {
					baseline[0] = authorization.ACLEntry{Grantor: owner, Grantee: authorization.ACLGrantee{Role: owner}, Privileges: authorization.UsagePrivilege}
					entries = baseline[:1]
					if family == "DOMAIN" {
						baseline[1] = authorization.ACLEntry{Grantor: owner, Grantee: authorization.ACLGrantee{Public: true}, Privileges: authorization.UsagePrivilege}
						entries = baseline[:]
					}
				}
			}
		}
		for _, entry := range entries {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			grantorName, granteeName, _, visible, canGrant, err := projector.origin(ctx, entry, owner, includePublic, false, authorization.UsagePrivilege)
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
			values := [8]string{grantorName, granteeName, database, schema, descriptor.Name(), family, "USAGE", grantable}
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
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return rows, nil
}
