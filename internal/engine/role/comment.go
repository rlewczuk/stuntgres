package role

import (
	"fmt"
	"strings"

	"stuntgres/internal/engine/access"
	"stuntgres/internal/engine/analyze"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/parser"

	"stuntgres/internal/sqlstate"
)

// PlanRoleComment decides COMMENT ON ROLE name: the role must exist and the
// current user must be a superuser. It returns the next role record of view,
// with the role's comment set to text (empty removes it); the engine
// publishes it.
func PlanRoleComment(view access.View, name, text string) (*access.RoleRecord, error) {
	target, ok := view.Roles.Lookup(name)
	if !ok {
		return nil, sqlstate.New("42704", fmt.Sprintf(`role "%s" does not exist`, name))
	}
	actor, err := view.Roles.Descriptor(view.State.CurrentUser)
	if err != nil {
		return nil, err
	}
	if !actor.Superuser {
		attribute := "CREATEROLE"
		if target.Superuser {
			attribute = "SUPERUSER"
		}
		return nil, Diagnostic("42501", "permission denied", "The current user must have the "+attribute+" attribute.")
	}
	if view.RoleRecord.Revision == ^uint64(0) {
		return nil, fmt.Errorf("stuntgres: authorization revision exhausted")
	}
	target.Comment = text
	next, err := view.RoleRecord.Root.PutDescriptor(target)
	if err != nil {
		return nil, err
	}
	return view.RoleRecord.WithRoot(next), nil
}

// CommentRoutineKind names the routine kind a COMMENT statement wrote.
// PostgreSQL's utility identity always uses the "function" noun for missing
// targets; PROCEDURE and ROUTINE only change wrong-kind and ownership texts.
func CommentRoutineKind(k parser.CommentKind) string {
	switch k {
	case parser.CommentProcedure:
		return "procedure"
	case parser.CommentRoutine:
		return "routine"
	}
	return "function"
}

// PlanObjectComment decides COMMENT ON a supported local object: it resolves
// the target (relations, dictionaries, types, routines and triggers through
// resolved), checks schema USAGE where applicable and ownership, and returns an
// immutable replacement with a new revision. domain mints references; the
// engine stages and publishes it.
func PlanObjectComment(
	view access.View,
	env access.Environment,
	domain *ids.Domain,
	s *parser.Comment,
	resolved ids.ObjectRef,
	text string,
	revision func() (ids.DefinitionRevision, error),
	target *ids.ObjectAddress,
) (catalog.Descriptor, error) {
	var ref ids.ObjectRef
	var triggerOID, constraintOID ids.OID
	switch s.Kind {
	case parser.CommentSchema:
		a, ok := view.Catalog.LookupName(ids.NameKey{ClassID: ids.NamespaceClassID, Name: s.Name.Parts[0].Text})
		if !ok {
			return nil, sqlstate.New("3F000", fmt.Sprintf(`schema "%s" does not exist`, s.Name.Parts[0].Text))
		}
		ref = domain.Ref(view.Catalog.Epoch(), a)
	case parser.CommentExtension:
		a, ok := view.Catalog.LookupName(ids.NameKey{ClassID: ids.ExtensionClassID, Name: s.Name.Parts[0].Text})
		if !ok {
			return nil, sqlstate.New("42704", fmt.Sprintf(`extension "%s" does not exist`, s.Name.Parts[0].Text))
		}
		ref = domain.Ref(view.Catalog.Epoch(), a)
	case parser.CommentTextSearchDictionary:
		ref = resolved
		dictionary, ok := view.Catalog.TSDictionary(ref.Address)
		if ref.Domain() == nil || !ok {
			return nil, fmt.Errorf("stuntgres: COMMENT dictionary reference is missing")
		}
		if err := view.CanUse(env, domain.Ref(ref.Epoch, dictionary.Namespace())); err != nil {
			return nil, err
		}
	case parser.CommentType, parser.CommentDomain:
		ref = resolved
		if ref.Domain() == nil {
			return nil, fmt.Errorf("stuntgres: COMMENT type reference is missing")
		}
	case parser.CommentFunction, parser.CommentProcedure, parser.CommentRoutine:
		ref = resolved
		if ref.Domain() == nil {
			return nil, fmt.Errorf("stuntgres: COMMENT routine reference is missing")
		}
	case parser.CommentIndex:
		ref = resolved
		if ref.Domain() == nil {
			return nil, fmt.Errorf("stuntgres: COMMENT relation lock is missing")
		}
		if relation := view.Catalog.MustRelation(ref.Address); relation.RelationKind != catalog.IndexRelation {
			return nil, sqlstate.New("42809", fmt.Sprintf(`"%s" is not an index`, relation.Name()))
		}
	case parser.CommentTrigger:
		ref = resolved
		if ref.Domain() == nil {
			return nil, fmt.Errorf("stuntgres: COMMENT relation lock is missing")
		}
		relation := view.Catalog.MustRelation(ref.Address)
		name := s.Name.Parts[0].Text
		oid, ok := catalog.TriggerOIDByName(view.Catalog, relation, name)
		if !ok {
			return nil, sqlstate.New("42704", fmt.Sprintf(`trigger "%s" for table "%s" does not exist`, name, relation.Name()))
		}
		triggerOID = oid
	case parser.CommentConstraint:
		ref = resolved
		if ref.Domain() == nil {
			return nil, fmt.Errorf("stuntgres: COMMENT relation lock is missing")
		}
		relation := view.Catalog.MustRelation(ref.Address)
		name := s.Name.Parts[0].Text
		oid, ok := catalog.ConstraintOIDByName(relation, name)
		if !ok {
			return nil, sqlstate.New("42704", fmt.Sprintf(`constraint "%s" for table "%s" does not exist`, name, relation.Name()))
		}
		constraintOID = oid
	case parser.CommentTable, parser.CommentView, parser.CommentMaterializedView, parser.CommentForeignTable, parser.CommentColumn:
		ref = resolved
		if ref.Domain() == nil {
			return nil, fmt.Errorf("stuntgres: COMMENT relation lock is missing")
		}
		relation := view.Catalog.MustRelation(ref.Address)
		operation := "comment table"
		if s.Kind == parser.CommentColumn {
			operation = "comment column"
		}
		if s.Kind == parser.CommentView {
			if relation.RelationKind != catalog.ViewRelation {
				return nil, sqlstate.New("42809", fmt.Sprintf(`"%s" is not a view`, relation.Name()))
			}
		} else if s.Kind == parser.CommentMaterializedView {
			if relation.RelationKind != catalog.MaterializedViewRelation {
				return nil, sqlstate.New("42809", fmt.Sprintf(`"%s" is not a materialized view`, relation.Name()))
			}
		} else if s.Kind == parser.CommentForeignTable {
			if relation.RelationKind != catalog.ForeignRelation {
				return nil, sqlstate.New("42809", fmt.Sprintf(`"%s" is not a foreign table`, relation.Name()))
			}
		} else if !(s.Kind == parser.CommentColumn && relation.RelationKind == catalog.ForeignRelation) {
			if err := analyze.TableKindError(relation, operation); err != nil {
				return nil, err
			}
		}
		if err := view.CanUse(env, domain.Ref(ref.Epoch, relation.Namespace())); err != nil {
			return nil, err
		}
		if s.Kind == parser.CommentColumn {
			d := relation
			name := s.Name.Parts[len(s.Name.Parts)-1].Text
			index, ok := d.Index[name]
			if !ok {
				parts := make([]string, len(s.Name.Parts)-1)
				for i := range parts {
					parts[i] = s.Name.Parts[i].Text
				}
				return nil, sqlstate.New("42703", fmt.Sprintf(`column "%s" of relation "%s" does not exist`, name, strings.Join(parts, ".")))
			}
			ref.Address.SubID = d.Attributes[index]
		}
	default:
		return nil, sqlstate.New("0A000", "COMMENT object kind is unsupported")
	}
	requirement := access.Requirement{Object: ref, OwnerOnly: true}
	switch s.Kind {
	case parser.CommentTextSearchDictionary:
		// Released object-address ownership reports the supplied name list,
		// independently of the resolved descriptor's canonical local name.
		requirement.OwnerName = &s.Name
	case parser.CommentTrigger, parser.CommentConstraint:
		// pg_trigger and pg_constraint ownership is the table's; PG names the
		// relation in the denial text.
		requirement.OwnerNoun = "relation"
	case parser.CommentFunction, parser.CommentProcedure, parser.CommentRoutine:
		// PG distinguishes the written routine kind in the denial text while
		// the target remains the selected procedure.
		requirement.OwnerNoun = CommentRoutineKind(s.Kind)
		requirement.OwnerName = &s.Routine.Name
	}
	if err := view.Check(env, requirement); err != nil {
		return nil, err
	}
	a := ref.Address
	a.SubID = 0
	stamp, err := revision()
	if err != nil {
		return nil, err
	}
	var updated catalog.Descriptor
	switch d := view.Catalog.Get(a).(type) {
	case *catalog.Extension:
		n := *d
		n.Comment = text
		n.ObjectRevision = stamp
		updated = &n
	case *catalog.Namespace:
		n := *d
		n.Comment = text
		n.ObjectRevision = stamp
		updated = &n
	case *catalog.Type:
		n := *d
		n.Comment = text
		n.ObjectRevision = stamp
		updated = &n
	case *catalog.Procedure:
		n := *d
		n.Comment = text
		n.ObjectRevision = stamp
		updated = &n
	case *catalog.TSDictionary:
		n := *d
		n.Comment = text
		n.ObjectRevision = stamp
		updated = &n
	case *catalog.Relation:
		n := *d
		n.ObjectRevision = stamp
		if s.Kind == parser.CommentTrigger || s.Kind == parser.CommentConstraint {
			stored, key := d.TriggerComments, triggerOID
			if s.Kind == parser.CommentConstraint {
				stored, key = d.ConstraintComments, constraintOID
			}
			comments := make(map[ids.OID]string, len(stored)+1)
			for oid, value := range stored {
				comments[oid] = value
			}
			if text == "" {
				delete(comments, key)
			} else {
				comments[key] = text
			}
			if len(comments) == 0 {
				comments = nil
			}
			if s.Kind == parser.CommentTrigger {
				n.TriggerComments = comments
			} else {
				n.ConstraintComments = comments
			}
		} else if ref.Address.SubID == 0 {
			n.Comment = text
		} else {
			n.ColumnMeta.Comments = make(map[int32]string, len(d.ColumnMeta.Comments)+1)
			for key, value := range d.ColumnMeta.Comments {
				n.ColumnMeta.Comments[key] = value
			}
			if text == "" {
				delete(n.ColumnMeta.Comments, ref.Address.SubID)
			} else {
				n.ColumnMeta.Comments[ref.Address.SubID] = text
			}
		}
		updated = &n
	}
	if s.Kind == parser.CommentTrigger {
		// The DDL command addresses the pg_trigger row, as ALTER TRIGGER does.
		*target = ids.ObjectAddress{ClassID: ids.TriggerClassID, ObjectID: triggerOID}
	} else if s.Kind == parser.CommentConstraint {
		// The DDL command addresses the pg_constraint row.
		*target = ids.ObjectAddress{ClassID: ids.ConstraintClassID, ObjectID: constraintOID}
	} else {
		*target = ref.Address
	}
	return updated, nil
}
