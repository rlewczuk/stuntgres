package pgcatalog

import (
	"fmt"

	"stuntgres/internal/engine/authorization"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/sqltype"
)

// InfoRoutinePrivilegesOID is a native source identity, not PostgreSQL's allocated OID.
const InfoRoutinePrivilegesOID ids.OID = 16227

func captureInfoRoutinePrivileges(in Input) ([][]sqltype.Value, error) {
	return captureRoutinePrivileges(in, InfoRoutinePrivilegesOID, "routine_privileges", true)
}

// Project actual EXECUTE ACL origins, not effective per-actor permissions.
// Both views share one traversal and captured authority; only PUBLIC visibility
// differs. Ownership changes named-grantee grantability, never population.
func captureRoutinePrivileges(in Input, sourceOID ids.OID, sourceName string, includePublic bool) ([][]sqltype.Value, error) {
	ctx := in.Context
	domains, bases, err := validateInfoACLSource(in, sourceOID, sourceName, 10, []sqltype.ID{13248, 13248, 13248, 13248, 13248, 13248, 13248, 13248, 13246, 13256})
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
		routine, ok := descriptor.(*catalog.Procedure)
		if !ok {
			continue
		}
		namespace, ok := in.Catalog.Namespace(routine.Namespace())
		if !ok {
			return nil, fmt.Errorf("stuntgres: missing routine privilege namespace")
		}
		if _, err := in.Roles.Descriptor(routine.Owner); err != nil {
			return nil, err
		}
		entries := routine.ACL.Entries
		var baseline [2]authorization.ACLEntry
		if !routine.ACL.Explicit {
			baseline[0] = authorization.ACLEntry{
				Grantor:    routine.Owner,
				Grantee:    authorization.ACLGrantee{Role: routine.Owner},
				Privileges: authorization.ExecutePrivilege,
			}
			baseline[1] = authorization.ACLEntry{Grantor: routine.Owner, Grantee: authorization.ACLGrantee{Public: true}, Privileges: authorization.ExecutePrivilege}
			entries = baseline[:]
		}
		var specific string
		for _, entry := range entries {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			grantorName, granteeName, _, visible, canGrant, err := projector.origin(ctx, entry, routine.Owner, includePublic, false, authorization.ExecutePrivilege)
			if err != nil {
				return nil, err
			}
			if !visible || entry.Privileges&authorization.ExecutePrivilege == 0 {
				continue
			}
			grantable := "NO"
			if canGrant {
				grantable = "YES"
			}
			if specific == "" {
				specific = routineSpecificName(routine.Name(), routine.Address().ObjectID)
			}
			values := [10]string{grantorName, granteeName, database, namespace.Name(), specific, database, namespace.Name(), routine.Name(), "EXECUTE", grantable}
			row := make([]sqltype.Value, 10)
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
