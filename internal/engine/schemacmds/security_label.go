package schemacmds

import (
	"fmt"
	"strings"
	"stuntgres/internal/engine/access"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/core"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/lock"
	"stuntgres/internal/engine/role"
	"stuntgres/internal/engine/routine"
	"stuntgres/internal/engine/schemadef"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqlstate"
	"stuntgres/internal/sqltype"
)

// utilityError is the positionless SQL error shared by COMMENT and SECURITY
// LABEL: target resolution is a runtime decision with no expression position.
func utilityError(code, message string) error {
	return sqlstate.New(code, message)
}

// Provider selection precedes target lookup and ownership. The target lock and
// immutable candidate fences survive private transaction/savepoint publication.
func ExecuteSecurityLabel(scope *core.StatementScope, stmt *parser.SecurityLabel, count int) (core.Result, error) {
	e, op := scope.Engine(), scope.Op
	if count != 0 {
		return core.Result{}, fmt.Errorf("stuntgres: got %d arguments, want 0", count)
	}
	e.Mu.Lock()
	auth, err := e.AuthorizationLocked(op)
	if err == nil && (e.Sepgsql == nil || stmt.ProviderSpecified && stmt.Provider.Text != "selinux") {
		err = schemadef.SecurityLabel(op.Context(), auth.View, stmt)
	}
	if err == nil {
		err = op.Context().Err()
	}
	var target ids.ObjectAddress
	if err == nil {
		target, err = resolveSecurityLabel(e, op, auth, stmt)
	}
	e.Mu.Unlock()
	if err != nil {
		return core.Result{}, err
	}
	activeScope := core.ActiveScopeOfLease(op.Lease)
	if activeScope == nil {
		return core.Result{}, fmt.Errorf("stuntgres: security label without statement owner")
	}
	object := target
	object.SubID = 0
	mode := lock.AccessExclusive
	if object.ClassID == ids.RelationClassID {
		mode = lock.ShareUpdateExclusive
	} else if object.ClassID == ids.TypeClassID {
		mode = lock.TypeExclusive
	}
	if err = activeScope.AcquireCatalogResource(lock.Resource{ObjectRef: e.Catalog.Domain.Ref(auth.Catalog.Epoch(), object)}, mode); err != nil {
		return core.Result{}, err
	}
	e.Mu.Lock()
	current, err := e.AuthorizationLocked(op)
	if err == nil && current.Catalog.Get(object) != auth.Catalog.Get(object) {
		err = catalog.Conflict{}
	}
	if err == nil {
		err = checkSecurityLabelOwnership(op, current, target)
	}
	if err == nil && stmt.Kind == parser.SecurityLabelKindColumn {
		err = checkSecurityLabelColumn(current.Catalog, current.Catalog.MustRelation(object))
	}
	if err == nil && catalog.SepgsqlClass(current.Catalog.Get(object), target.SubID) == "" {
		err = utilityError("0A000", "SELinux: security labels are not supported for this type of object")
	}
	var stage *core.CatalogStage
	if err == nil {
		stage = e.BeginAuthorizedCatalogStage(current, op.Session)
		err = core.StageSepgsqlRelabel(current, stage, target, stmt.Text, stmt.Null)
	}
	e.Mu.Unlock()
	if stage != nil {
		defer e.DiscardCatalogStage(stage)
	}
	if err != nil {
		return core.Result{}, err
	}
	prepared, err := e.ValidateCatalogStage(op.Context(), stage)
	if err != nil {
		return core.Result{}, err
	}
	_, err = e.PublishCatalogOperation(op, activeScope, prepared, core.PublishToken{Epoch: stage.Base.Epoch()})
	return core.Result{}, err
}
func resolveSecurityLabel(e *core.Engine, op *session.Operation, auth core.AuthorizationView, s *parser.SecurityLabel) (ids.ObjectAddress, error) {
	generic := false
	switch s.Kind {
	case parser.SecurityLabelKindAggregate,
		parser.SecurityLabelKindColumn,
		parser.SecurityLabelKindDatabase,
		parser.SecurityLabelKindDomain,
		parser.SecurityLabelKindEventTrigger,
		parser.SecurityLabelKindForeignTable,
		parser.SecurityLabelKindFunction,
		parser.SecurityLabelKindLanguage,
		parser.SecurityLabelKindLargeObject,
		parser.SecurityLabelKindMaterializedView,
		parser.SecurityLabelKindProcedure,
		parser.SecurityLabelKindPublication,
		parser.SecurityLabelKindRole,
		parser.SecurityLabelKindRoutine,
		parser.SecurityLabelKindSchema,
		parser.SecurityLabelKindSequence,
		parser.SecurityLabelKindSubscription,
		parser.SecurityLabelKindTable,
		parser.SecurityLabelKindTablespace,
		parser.SecurityLabelKindType,
		parser.SecurityLabelKindView:
		generic = true
	}
	if !generic {
		return ids.ObjectAddress{}, utilityError("42809", "security labels are not supported for this type of object")
	}
	host := core.DDLHost{E: e, Op: op}
	var target ids.ObjectAddress
	switch s.Kind {
	case parser.SecurityLabelKindTable,
		parser.SecurityLabelKindSequence,
		parser.SecurityLabelKindView,
		parser.SecurityLabelKindMaterializedView,
		parser.SecurityLabelKindForeignTable,
		parser.SecurityLabelKindColumn:
		name := s.Name
		if s.Kind == parser.SecurityLabelKindColumn {
			name.Parts = name.Parts[:len(name.Parts)-1]
		}
		ref, err := host.ResolveRelation(auth, name)
		if err != nil {
			return target, err
		}
		target = ref.Address
		relation := auth.Catalog.MustRelation(target)
		expected := catalog.RelationKind(0)
		switch s.Kind {
		case parser.SecurityLabelKindSequence:
			expected = catalog.SequenceRelation
		case parser.SecurityLabelKindView:
			expected = catalog.ViewRelation
		case parser.SecurityLabelKindMaterializedView:
			expected = catalog.MaterializedViewRelation
		case parser.SecurityLabelKindForeignTable:
			expected = catalog.ForeignRelation
		}
		if expected != 0 &&
			relation.RelationKind != expected &&
			!(expected == catalog.ViewRelation && relation.RelationKind == catalog.CatalogRelation && relation.CatalogView) {
			return target, utilityError("42809", fmt.Sprintf(`"%s" is not a %s`, relation.Name(), s.Kind))
		}
		if s.Kind == parser.SecurityLabelKindColumn {
			column := s.Name.Parts[len(s.Name.Parts)-1].Text
			if index, ok := relation.Index[column]; ok {
				target.SubID = relation.Attributes[index]
			} else {
				for sub := int32(-1); sub >= -6; sub-- {
					if catalog.SepgsqlAttributeName(relation, sub) == column {
						target.SubID = sub
						break
					}
				}
				if target.SubID == 0 {
					return target, utilityError("42703", fmt.Sprintf(`column "%s" of relation "%s" does not exist`, column, relation.Name()))
				}
			}
		}
	case parser.SecurityLabelKindFunction, parser.SecurityLabelKindProcedure, parser.SecurityLabelKindRoutine, parser.SecurityLabelKindAggregate:
		proc, _, err := routine.ResolveUtilityRoutine(RoutineHost{host}, auth, string(s.Kind), s.Routine)
		if err != nil {
			return target, err
		}
		target = proc.Address()
	case parser.SecurityLabelKindSchema, parser.SecurityLabelKindDatabase, parser.SecurityLabelKindLanguage, parser.SecurityLabelKindTablespace:
		class := ids.NamespaceClassID
		switch s.Kind {
		case parser.SecurityLabelKindDatabase:
			class = ids.DatabaseClassID
		case parser.SecurityLabelKindLanguage:
			class = ids.LanguageClassID
		case parser.SecurityLabelKindTablespace:
			class = ids.TablespaceClassID
		}
		target = auth.Catalog.NameAddress(ids.NameKey{ClassID: class, Name: s.Name.Parts[0].Text})
		if target.ObjectID == 0 {
			code := "42704"
			if s.Kind == parser.SecurityLabelKindSchema {
				code = "3F000"
			}
			return target, utilityError(code, fmt.Sprintf(`%s "%s" does not exist`, s.Kind, s.Name.Parts[0].Text))
		}
	case parser.SecurityLabelKindPublication, parser.SecurityLabelKindEventTrigger, parser.SecurityLabelKindSubscription:
		class := ids.PublicationClassID
		if s.Kind == parser.SecurityLabelKindEventTrigger {
			class = ids.EventTriggerClassID
		} else if s.Kind == parser.SecurityLabelKindSubscription {
			class = ids.SubscriptionClassID
		}
		key := ids.NameKey{ClassID: class, Name: s.Name.Parts[0].Text}
		if s.Kind == parser.SecurityLabelKindSubscription {
			key = catalog.SubscriptionNameKey(auth.Catalog.CatalogOwner().DatabaseAddress(), s.Name.Parts[0].Text)
		}
		target = auth.Catalog.NameAddress(key)
		if target.ObjectID == 0 {
			return target, utilityError("42704", fmt.Sprintf(`%s "%s" does not exist`, s.Kind, s.Name.Parts[0].Text))
		}
	case parser.SecurityLabelKindLargeObject:
		oidType, _ := auth.Catalog.LookupType(sqltype.Oid)
		value, err := oidType.Input(op.Context(), s.Number.Text, -1)
		if err != nil {
			return target, err
		}
		oid, err := value.OID()
		if err != nil {
			return target, err
		}
		target = ids.ObjectAddress{ClassID: ids.LargeObjectClassID, ObjectID: ids.OID(oid)}
		if auth.Catalog.Get(target) == nil {
			return target, core.LargeObjectMissingError(ids.OID(oid))
		}
	case parser.SecurityLabelKindRole:
		principal, ok := auth.Roles.Lookup(s.Name.Parts[0].Text)
		if !ok {
			return target, utilityError("42704", fmt.Sprintf(`role "%s" does not exist`, s.Name.Parts[0].Text))
		}
		actor, err := auth.Roles.Descriptor(auth.State.CurrentUser)
		if err != nil {
			return target, err
		}
		if !actor.Superuser {
			if principal.Superuser {
				return target, role.Diagnostic("42501", "permission denied", "The current user must have the SUPERUSER attribute.")
			}
			if !actor.CreateRole {
				return target, role.Diagnostic("42501", "permission denied", "The current user must have the CREATEROLE attribute.")
			}
			admin, err := auth.Roles.AdminOfRole(actor.Ref, principal.Ref)
			if err != nil {
				return target, err
			}
			if !admin {
				return target, role.Diagnostic("42501", "permission denied", fmt.Sprintf(`The current user must have the ADMIN option on role "%s".`, principal.Name))
			}
		}
		return target, utilityError("0A000", "SELinux: security labels are not supported for this type of object")
	case parser.SecurityLabelKindType, parser.SecurityLabelKindDomain:
		id, err := (RoutineHost{host}).ResolveRegtype(auth, s.Type)
		if err != nil {
			return target, err
		}
		target = ids.ObjectAddress{ClassID: ids.TypeClassID, ObjectID: id}
		typ := auth.Catalog.MustType(target)
		if s.Kind == parser.SecurityLabelKindDomain && !typ.SQLType.IsDomain() {
			return target, utilityError("42809", fmt.Sprintf(`"%s" is not a domain`, utilityTypeName(s.Type)))
		}
	default:
		return target, utilityError("0A000", "SELinux: security labels are not supported for this type of object")
	}
	return target, checkSecurityLabelOwnership(op, auth, target)
}

func checkSecurityLabelOwnership(op *session.Operation, auth core.AuthorizationView, target ids.ObjectAddress) error {
	if target.ClassID == ids.LargeObjectClassID {
		if compat, _ := op.Setting("lo_compat_privileges"); compat == "on" {
			return nil
		}
	}
	target.SubID = 0
	return auth.Check(access.Requirement{Object: auth.View.Ref(target), OwnerOnly: true})
}

// utilityTypeName returns a written type spelling for utility diagnostics:
// decoded qualification, not a selected regtype's display name. ResolveRegtype
// owns lookup.
func utilityTypeName(raw parser.TypeName) string {
	raw = parser.UtilityTypeName(raw)
	var name strings.Builder
	if raw.System {
		name.WriteString("pg_catalog.")
		name.WriteString(raw.Name)
	} else if len(raw.Parts) != 0 {
		for i, part := range raw.Parts {
			if i != 0 {
				name.WriteByte('.')
			}
			name.WriteString(part.Text)
		}
	} else {
		if raw.Schema != nil {
			name.WriteString(raw.Schema.Text)
			name.WriteByte('.')
		}
		name.WriteString(raw.Name)
	}
	if raw.PctType {
		name.WriteString("%TYPE")
	}
	if len(raw.ArrayBounds) != 0 {
		name.WriteString("[]")
	}
	return name.String()
}

// Generic COLUMN integrity follows fresh ownership and precedes the provider.
// CatalogRelation represents the engine's real SQL catalog tables and views.
func checkSecurityLabelColumn(read catalog.Read, relation *catalog.Relation) error {
	switch relation.RelationKind {
	case catalog.TableRelation, catalog.PartitionedRelation, catalog.ViewRelation,
		catalog.MaterializedViewRelation, catalog.CompositeRelation,
		catalog.ForeignRelation, catalog.CatalogRelation:
		return nil
	}
	detail := ""
	switch relation.RelationKind {
	case catalog.SequenceRelation:
		detail = "This operation is not supported for sequences."
	case catalog.IndexRelation:
		detail = "This operation is not supported for indexes."
		if relation.SQLIndex != nil {
			if parent, ok := read.Relation(relation.SQLIndex.Parent); ok && parent.Partition != nil {
				detail = "This operation is not supported for partitioned indexes."
			}
		}
	}
	return &sqlstate.Error{
		Severity: "ERROR", SeverityUnlocalized: "ERROR", Code: "42809",
		Message: fmt.Sprintf(`cannot set security label on relation "%s"`, relation.Name()), Detail: detail,
	}
}
