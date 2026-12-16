package control

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"stuntgres/internal/engine/access"
	"stuntgres/internal/engine/authorization"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/dump"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/pgcatalog"
	"stuntgres/internal/engine/regobj"
	"stuntgres/internal/engine/routine"
	"stuntgres/internal/engine/typedef"
	"stuntgres/internal/sqltype"
)

// All strings are rendered from the immutable capture before writer I/O.
func prepareObjectACLs(ctx context.Context, s *dumpScript) error {
	c := s.Capture
	bootstrap := c.originalRoles.BootstrapRef()
	stats, hasStats := c.originalRoles.Lookup("pg_read_all_stats")
	monitor, hasMonitor := c.originalRoles.Lookup("pg_monitor")
	_, hasDBOwner := c.originalRoles.Lookup("pg_database_owner")
	var statements []string
	s.acls.types = make(map[ids.OID][]string)
	descriptors := c.originalCatalog.Descriptors()
	if hasStats && hasMonitor && hasDBOwner {
		descriptors = c.originalCatalog.UnseededDescriptors()
	}
	for _, d := range descriptors {
		if err := ctx.Err(); err != nil {
			return err
		}
		if temporaryDumpObject(c.originalCatalog.State(), d) {
			continue
		}
		owner, acl, _ := access.DescriptorACL(d)
		var table, column, locator string
		switch d := d.(type) {
		case *catalog.Namespace:
			if namespaceACLReconstructed(c, d, bootstrap) {
				continue
			}
			table, column = "pg_namespace", "nspacl"
			locator = "nspname=" + dump.CommentLiteral(d.Name()) + "::pg_catalog.name"
		case *catalog.Tablespace:
			// Only the captured alias image carries explicit shared authority.
			// Canonical-name ordinary dumps retain destination OWNER/ACL instead.
			renamed := false
			for _, tablespace := range c.tablespaces {
				if tablespace.Address() == d.Address() {
					renamed = true
					break
				}
			}
			if !renamed {
				continue
			}
			table, column = "pg_tablespace", "spcacl"
			locator = "spcname=" + dump.CommentLiteral(d.Name()) + "::pg_catalog.name"
		case *catalog.Parameter:
			if c.scope != FixtureDump {
				continue
			}
			table, column = "pg_parameter_acl", "paracl"
			locator = "parname=" + dump.CommentLiteral(d.Name()) + "::pg_catalog.text"
		case *catalog.Type:
			// Constructor defaults retain raw absence without a repair.
			if typedef.DefaultDomainACL(d) || !acl.Explicit {
				continue
			}
			table, column = "pg_type", "typacl"
			locator = "oid=" + dump.CommentLiteral(regobj.TypeSpelling(c.originalCatalog, nil, d.Address().ObjectID)) + "::pg_catalog.regtype"
		case *catalog.Relation:
			if d.RelationKind == catalog.CatalogRelation &&
				d.Address().ObjectID != pgcatalog.ShmemAllocationsOID &&
				d.Address().ObjectID != pgcatalog.ShmemAllocationsNUMAOID &&
				d.Address().ObjectID != pgcatalog.AIOSOID &&
				d.Address().ObjectID != pgcatalog.BackendMemoryContextsOID &&
				d.Address().ObjectID != pgcatalog.ConfigOID &&
				d.Address().ObjectID != pgcatalog.FileSettingsOID &&
				d.Address().ObjectID != pgcatalog.IdentFileMappingsOID &&
				d.Address().ObjectID != pgcatalog.ReplicationOriginStatusOID &&
				d.Address().ObjectID != pgcatalog.ReplicationSlotsOID &&
				d.Address().ObjectID != pgcatalog.HBAFileRulesOID {
				continue
			}
			if restrictedStatsACLReconstructed(d, bootstrap, stats.Ref) {
				continue
			}
			if err := access.ValidateACL(c.originalRoles, d); err != nil {
				return err
			}
			ns, ok := c.originalCatalog.Namespace(d.Namespace())
			if !ok {
				return fmt.Errorf("stuntgres: missing ACL relation namespace")
			}
			identity := dump.CommentLiteral(catalog.QuoteIdentifier(ns.Name())+"."+catalog.QuoteIdentifier(d.Name())) + "::pg_catalog.regclass"
			if acl.Explicit ||
				d.Address().ObjectID == pgcatalog.ShmemAllocationsOID ||
				d.Address().ObjectID == pgcatalog.ShmemAllocationsNUMAOID ||
				d.Address().ObjectID == pgcatalog.AIOSOID ||
				d.Address().ObjectID == pgcatalog.BackendMemoryContextsOID ||
				d.Address().ObjectID == pgcatalog.ConfigOID ||
				d.Address().ObjectID == pgcatalog.FileSettingsOID ||
				d.Address().ObjectID == pgcatalog.IdentFileMappingsOID ||
				d.Address().ObjectID == pgcatalog.ReplicationOriginStatusOID ||
				d.Address().ObjectID == pgcatalog.ReplicationSlotsOID ||
				d.Address().ObjectID == pgcatalog.HBAFileRulesOID {
				literal, err := objectACLLiteral(ctx, c, acl)
				if err != nil {
					return err
				}
				statements = append(statements, "UPDATE pg_catalog.pg_class SET relacl="+literal+"::pg_catalog.aclitem[] WHERE oid="+identity+";\n")
			}
			for i, sub := range d.Attributes {
				columnACL := d.Security.ColumnACL[sub]
				if !columnACL.Explicit {
					continue
				}
				literal, err := objectACLLiteral(ctx, c, columnACL)
				if err != nil {
					return err
				}
				statements = append(
					statements,
					"UPDATE pg_catalog.pg_attribute SET attacl="+literal+"::pg_catalog.aclitem[] WHERE attrelid="+identity+" AND attname="+dump.CommentLiteral(
						d.Columns[i].Name,
					)+"::pg_catalog.name;\n",
				)
			}
			continue
		case *catalog.Procedure:
			if restrictedStatsACLReconstructed(d, bootstrap, stats.Ref) {
				continue
			}
			if genericFileACLReconstructed(d, bootstrap, monitor.Ref) {
				continue
			}
			if recoveryControlACLReconstructed(d, bootstrap) ||
				serverSignalACLReconstructed(d, bootstrap) ||
				walPositionACLReconstructed(d, bootstrap) ||
				backupControlACLReconstructed(d, bootstrap) {
				continue
			}
			if !acl.Explicit &&
				d.SQL == nil &&
				d.Aggregate == nil &&
				d.Address().ObjectID != 2282 &&
				d.Address().ObjectID != 5052 &&
				d.Address().ObjectID != 4100 &&
				d.Address().ObjectID != 6399 &&
				d.Address().ObjectID != 3400 &&
				d.Address().ObjectID != 3329 &&
				d.Address().ObjectID != 6250 &&
				d.Address().ObjectID != 3401 &&
				!routine.RestrictedStatsResetRoutine(d.Address().ObjectID) &&
				!routine.GenericFileRoutine(d.Address().ObjectID) &&
				!routine.RestrictedRecoveryControlRoutine(d.Address().ObjectID) &&
				!routine.RestrictedServerSignalRoutine(d.Address().ObjectID) &&
				!routine.RestrictedReplicationOriginRoutine(d.Address().ObjectID) &&
				!routine.RestrictedWALPositionRoutine(d.Address().ObjectID) &&
				!routine.RestrictedBackupControlRoutine(d.Address().ObjectID) {
				continue
			}
			ns, ok := c.originalCatalog.Namespace(d.Namespace())
			if !ok {
				return fmt.Errorf("stuntgres: missing ACL routine namespace")
			}
			var args strings.Builder
			if d.Signature != "" {
				for raw := range strings.SplitSeq(string(d.Signature), ",") {
					id, err := strconv.ParseUint(raw, 10, 32)
					if err != nil {
						return err
					}
					if args.Len() > 0 {
						args.WriteString(", ")
					}
					args.WriteString(regobj.TypeSpelling(c.originalCatalog, nil, ids.OID(id)))
				}
			}
			table, column = "pg_proc", "proacl"
			identity := catalog.QuoteIdentifier(ns.Name()) + "." + catalog.QuoteIdentifier(d.Name()) + "(" + args.String() + ")"
			locator = "oid=" + dump.CommentLiteral(identity) + "::pg_catalog.regprocedure"
		case *catalog.Language:
			if !acl.Explicit && owner == bootstrap {
				continue
			}
			table, column = "pg_language", "lanacl"
			locator = "lanname=" + dump.CommentLiteral(d.Name()) + "::pg_catalog.name"
		case *catalog.ForeignObject:
			switch d.Address().ClassID {
			case ids.ForeignWrapperClassID:
				table, column = "pg_foreign_data_wrapper", "fdwacl"
				locator = "fdwname=" + dump.CommentLiteral(d.Name()) + "::pg_catalog.name"
			case ids.ForeignServerClassID:
				table, column = "pg_foreign_server", "srvacl"
				locator = "srvname=" + dump.CommentLiteral(d.Name()) + "::pg_catalog.name"
			default:
				continue
			}
		default:
			continue
		}
		if err := access.ValidateACL(c.originalRoles, d); err != nil {
			return err
		}
		literal, err := objectACLLiteral(ctx, c, acl)
		if err != nil {
			return err
		}
		ownerColumn := ""
		switch table {
		case "pg_language":
			ownerColumn = "lanowner"
		case "pg_tablespace":
			ownerColumn = "spcowner"
		case "pg_namespace":
			// User namespace ownership is already in CREATE SCHEMA.
			if d.Address().ObjectID == ids.PublicNamespaceOID ||
				d.Address().ObjectID == ids.PGCatalogNamespaceOID ||
				d.Address().ObjectID == ids.PGToastNamespaceOID ||
				d.Address().ObjectID == 13229 {
				ownerColumn = "nspowner"
			}
		}
		if ownerColumn != "" {
			role, err := c.originalRoles.Descriptor(owner)
			if err != nil {
				return err
			}
			statement := "UPDATE pg_catalog." + table + " SET " + ownerColumn + "=" + dump.CommentLiteral(
				catalog.QuoteIdentifier(role.Name),
			) + "::pg_catalog.regrole WHERE " + locator + ";\n"
			statements = append(statements, statement)
			if table == "pg_namespace" || table == "pg_tablespace" {
				s.acls.initial = append(s.acls.initial, statement)
			}
		}
		statement := "UPDATE pg_catalog." + table + " SET " + column + "=" + literal + "::pg_catalog.aclitem[] WHERE " + locator + ";\n"
		statements = append(statements, statement)
		switch table {
		case "pg_namespace", "pg_tablespace":
			s.acls.initial = append(s.acls.initial, statement)
		case "pg_proc":
			if catalog.DescriptorOrigin(d) != nil {
				s.acls.installation = append(s.acls.installation, statement)
			}
		case "pg_type":
			anchor, err := (Resolver{}).Predecessor(c.originalCatalog, d.Address(), ids.ObjectAddress{})
			if err != nil {
				return err
			}
			installed := catalog.DescriptorOrigin(d) != nil
			if typ, ok := d.(*catalog.Type); ok && typ.SQLType.IsArray() {
				element := c.originalCatalog.Get(ids.ObjectAddress{ClassID: ids.TypeClassID, ObjectID: ids.OID(typ.SQLType.Element().ID())})
				installed = installed || catalog.DescriptorOrigin(element) != nil
			}
			if installed {
				s.acls.installation = append(s.acls.installation, statement)
				continue
			}
			if anchor == 0 {
				s.acls.initial = append(s.acls.initial, statement)
			} else {
				s.acls.types[anchor] = append(s.acls.types[anchor], statement)
			}
		}
	}
	// Owner replacement must precede its exact ACL replacement.
	compare := func(a, b string) int {
		ownerA, ownerB := objectACLOwnerStatement(a), objectACLOwnerStatement(b)
		if ownerA != ownerB {
			if ownerA {
				return -1
			}
			return 1
		}
		return strings.Compare(a, b)
	}
	slices.SortFunc(statements, compare)
	slices.SortFunc(s.acls.initial, compare)
	slices.SortFunc(s.acls.installation, compare)
	for _, statements := range s.acls.types {
		slices.SortFunc(statements, compare)
	}
	s.acls.objects = statements
	return nil
}

// Omit only exactly reconstructed raw authority. In particular, split entries
// and explicit user-schema defaults are not reduced to effective equality.
func namespaceACLReconstructed(c *Capture, d *catalog.Namespace, bootstrap authorization.PrincipalRef) bool {
	owner := bootstrap
	switch d.Address().ObjectID {
	case ids.PublicNamespaceOID:
		role, ok := c.originalRoles.Lookup("pg_database_owner")
		if !ok {
			return false
		}
		owner = role.Ref
	case ids.PGCatalogNamespaceOID, 13229:
	case ids.PGToastNamespaceOID:
		return d.Owner == owner && !d.ACL.Explicit && len(d.ACL.Entries) == 0
	default:
		return !d.ACL.Explicit && len(d.ACL.Entries) == 0
	}
	if d.Owner != owner || !d.ACL.Explicit || len(d.ACL.Entries) != 2 {
		return false
	}
	ownerEntry := authorization.ACLEntry{
		Grantor:    owner,
		Grantee:    authorization.ACLGrantee{Role: owner},
		Privileges: authorization.UsagePrivilege | authorization.CreatePrivilege,
	}
	publicEntry := authorization.ACLEntry{Grantor: owner, Grantee: authorization.ACLGrantee{Public: true}, Privileges: authorization.UsagePrivilege}
	return d.ACL.Entries[0] == ownerEntry && d.ACL.Entries[1] == publicEntry ||
		d.ACL.Entries[1] == ownerEntry && d.ACL.Entries[0] == publicEntry
}

func objectACLOwnerStatement(s string) bool {
	return strings.HasPrefix(s, "UPDATE pg_catalog.pg_language SET lanowner=") ||
		strings.HasPrefix(s, "UPDATE pg_catalog.pg_namespace SET nspowner=") ||
		strings.HasPrefix(s, "UPDATE pg_catalog.pg_tablespace SET spcowner=")
}

// Apply only captured authority, once its identities exist and before consumers
// need it. The final phase still reconciles authority after all owner changes.
func emitDumpInitialACLs(ctx context.Context, s *dumpScript, w *dumpWriter) error {
	return emitObjectACLStatements(ctx, w, s.acls.initial)
}

func emitDumpObjectACLs(ctx context.Context, s *dumpScript, w *dumpWriter) error {
	return emitObjectACLStatements(ctx, w, s.acls.objects)
}

func emitObjectACLStatements(ctx context.Context, w *dumpWriter, statements []string) error {
	if len(statements) == 0 {
		return nil
	}
	if err := w.forceOwner(w.bootstrapOwner()); err != nil {
		return err
	}
	for _, statement := range statements {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := w.emit(statement); err != nil {
			return err
		}
	}
	return nil
}

func objectACLLiteral(ctx context.Context, c *Capture, acl authorization.ACLValue) (string, error) {
	if !acl.Explicit {
		return "NULL", nil
	}
	if len(acl.Entries) == 0 {
		return emptyObjectACLExpression, nil
	}
	array, ok := c.originalCatalog.LookupType(sqltype.ACLItemArray)
	if !ok {
		return "", fmt.Errorf("stuntgres: missing ACL array type")
	}
	value, err := pgcatalog.ClassACL(c.originalCatalog.CatalogOwner(), c.originalRoles, array, acl)
	if err != nil {
		return "", err
	}
	text, err := array.OutputWithEnvironment(ctx, value, sqltype.OutputEnvironment{ACLItem: c.aclOutput})
	if err != nil {
		return "", err
	}
	return dump.CommentLiteral(text), nil
}
