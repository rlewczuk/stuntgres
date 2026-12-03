package dml

import (
	"fmt"
	"maps"
	"slices"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/storage"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqlstate"
)

// A granted identity owns both the immutable descriptor and its physical store.
// Virtual partition roots have no store but participate in locks and closure.
type TruncateRelation struct {
	Ref       ids.ObjectRef
	Relation  *catalog.Relation
	Storage   *storage.Relation
	Privilege bool
}

// Descendant admission and its final graph fence share the inherited-query
// consumer's namespace/session-token authority, not child ACL or USAGE checks.
func TruncateOtherTemporary(catalog catalog.Read, relation *catalog.Relation, token ids.SessionToken) (bool, error) {
	namespace, ok := catalog.Namespace(relation.Namespace())
	if !ok {
		return false, ids.ErrCatalogReplaced
	}
	return namespace.Temporary != (ids.SessionToken{}) && namespace.Temporary != token, nil
}

type truncateReferencer struct{ Relation, Parent *catalog.Relation }

type truncateFKTarget struct {
	address ids.ObjectAddress
	order   int
}

// FK definitions alone decide closure, including empty referencing tables.
// As in PostgreSQL's heap_truncate_find_FKs, follow an action clone back
// to its declaration's target to discover the referencing check clones.
// That virtual target is searched for FK edges, not selected for truncate.
func TruncateReferencers(view catalog.Read, selected map[ids.ObjectAddress]int) []truncateReferencer {
	var result []truncateReferencer
	var logicalTargets map[ids.ObjectAddress]truncateFKTarget
	for discoverLogicalTargets := true; ; discoverLogicalTargets = false {
		result = result[:0]
		for address, d := range catalog.OfKind[*catalog.Relation](view.Descriptors()) {
			alreadySelected := selected[address] != 0
			var first truncateFKTarget
			for _, fk := range d.Constraints.ForeignKeys {
				target := truncateFKTarget{fk.Target, selected[fk.Target]}
				// Even a selected owner can lead from a provider leaf back to
				// the logical target and thus to unselected FK owners.
				if discoverLogicalTargets && target.order != 0 && fk.ParentOID != 0 {
					if parent, ok := fk.PartitionParent(view, d); ok && parent.Target != fk.Target {
						// Retain the earliest actual input for RESTRICT's diagnostic.
						order := selected[parent.Target]
						if earlier := logicalTargets[parent.Target]; earlier.order != 0 {
							order = earlier.order
						}
						if order == 0 || target.order < order {
							if logicalTargets == nil {
								logicalTargets = make(map[ids.ObjectAddress]truncateFKTarget)
							}
							logicalTargets[parent.Target] = target
						}
					}
				}
				if logical := logicalTargets[fk.Target]; logical.order != 0 {
					target = logical
				}
				if !alreadySelected && target.order != 0 && (first.order == 0 || target.order < first.order) {
					first = target
				}
			}
			if first.order != 0 {
				if parent, ok := view.Relation(first.address); ok {
					result = append(result, truncateReferencer{d, parent})
				}
			}
		}
		if !discoverLogicalTargets || len(logicalTargets) == 0 {
			break
		}
	}
	slices.SortFunc(result, func(a, b truncateReferencer) int {
		return ids.CompareObjectID(a.Relation.Address(), b.Relation.Address())
	})
	return result
}

func TruncateForeignKeyError(parent, child string) error {
	return &sqlstate.Error{
		Severity:            "ERROR",
		SeverityUnlocalized: "ERROR",
		Code:                "0A000",
		Message:             "cannot truncate a table referenced in a foreign key constraint",
		Detail:              fmt.Sprintf("Table %q references %q.", child, parent),
		Hint:                fmt.Sprintf("Truncate table %q at the same time, or use TRUNCATE ... CASCADE.", child),
	}
}

// TruncateScope is the statement's TRUNCATE slot: the selected relations and
// sequences, RESTART IDENTITY and the foreign-table CASCADE request.
type TruncateScope struct {
	Relations      []TruncateRelation
	Sequences      []TruncateSequence
	Restart        bool
	Names          []TruncateName
	Selected       map[ids.ObjectAddress]int
	ForeignCascade bool
}

// Clone returns an independent copy for a PL/pgSQL exception checkpoint.
func (s *TruncateScope) Clone() *TruncateScope {
	if s == nil {
		return nil
	}
	owned := *s
	owned.Relations, owned.Sequences, owned.Names = slices.Clone(owned.Relations), slices.Clone(owned.Sequences), slices.Clone(owned.Names)
	owned.Selected = maps.Clone(owned.Selected)
	return &owned
}

// Counters remain mutable and nontransactional within one generator binding.
// These observations fence the binding/descriptor, never a snapshot of counters.
type TruncateSequence struct {
	Ref       ids.ObjectRef
	Relation  *catalog.Relation
	Generator *storage.SequenceGenerator
	Committed *storage.SequenceGenerator
}

func TruncateOwnsSequence(d *catalog.Relation, selected map[ids.ObjectAddress]int) bool {
	if d.RelationKind != catalog.SequenceRelation || d.Sequence.Owned == (ids.ObjectAddress{}) {
		return false
	}
	a := d.Sequence.Owned
	a.SubID = 0
	return selected[a] != 0
}

type TruncateName struct {
	Name      parser.ObjectName
	Ref       ids.ObjectRef
	Namespace ids.ObjectAddress
}
