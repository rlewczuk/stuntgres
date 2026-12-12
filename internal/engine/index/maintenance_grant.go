package index

import (
	"fmt"
	"stuntgres/internal/engine/access"
	"stuntgres/internal/engine/authorization"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/stored"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqlstate"
)

// Resolved identities survive waits. The descriptor observations are refreshed
// at grant time, then fenced during execution/publication; names are not retried.
type MaintenanceGrant struct {
	Targets     []ids.ObjectRef
	Parents     []ids.ObjectRef
	Indexes     []ids.ObjectRef
	Descriptors map[ids.ObjectAddress]*catalog.Relation
	IndexSets   map[ids.ObjectAddress]int
	Notices     []sqlstate.Error
	Attach      ids.ObjectRef
	Partition   bool

	// ConcurrentDrop marks a non-temporary DROP INDEX CONCURRENTLY.
	ConcurrentDrop bool
	// ConcurrentDropParentIndex is the attached index's parent grant, not a drop target.
	ConcurrentDropParentIndex ids.ObjectRef
}

// CatalogIndexDenied refuses to change a declared index of a system catalog.
func CatalogIndexDenied(d *catalog.Relation) error {
	if !catalog.IsCatalogIndex(d) {
		return nil
	}
	return sqlstate.New("42501", fmt.Sprintf(`permission denied: "%s" is a system catalog`, d.Name()))
}

// Check revalidates the admitted identities and authorization. Only a strict
// check fences descriptors and runs concurrent DROP checks that require both
// the parent and index grants.
func (g *MaintenanceGrant) Check(view access.View, env access.Environment, stmt parser.Statement, strict bool, replayAllowed func(parser.Statement, *catalog.Relation) bool) error {
	for address, observed := range g.Descriptors {
		current, ok := view.Catalog.Relation(address)
		if !ok || strict && current != observed {
			return ids.ErrCatalogReplaced
		}
	}
	for _, ref := range g.Targets {
		if ref.Domain() != view.CatalogOwner.Domain || ref.Epoch != view.Catalog.Epoch() {
			return ids.ErrCatalogReplaced
		}
		d := view.Catalog.MustRelation(ref.Address)
		switch s := stmt.(type) {
		case *parser.DropIndex:
			if d.RelationKind != catalog.IndexRelation {
				return wrongKind(d, true)
			}
			if g.ConcurrentDrop && d.SQLIndex.PartitionParent != g.ConcurrentDropParentIndex.Address {
				return ids.ErrCatalogReplaced
			}
			if err := RelationDropOwner(view, env, ref, d); err != nil {
				return err
			}
			if err := CatalogIndexDenied(d); err != nil {
				return err
			}
			if s.Concurrent.Character != 0 {
				if strict {
					parent := g.Descriptors[d.SQLIndex.Parent]
					if parent == nil {
						return ids.ErrCatalogReplaced
					}
					if g.ConcurrentDrop && parent.RelationKind == catalog.PartitionedRelation {
						return sqlstate.New("0A000", fmt.Sprintf(`cannot drop partitioned index "%s" concurrently`, d.Name()))
					}
					if err := concurrentDropDependency(view.Catalog, env, d, parent); err != nil {
						return err
					}
				}
				break
			}
			if err := PartitionIndexDropDependency(view.Catalog, d); err != nil {
				return err
			}
			if d.SQLIndex.Constraint != nil {
				return &sqlstate.Error{
					Severity:            "ERROR",
					SeverityUnlocalized: "ERROR",
					Code:                "2BP01",
					Message: fmt.Sprintf(
						"cannot drop index %s because constraint %s on table %s requires it",
						d.Name(),
						d.SQLIndex.Constraint.Name,
						view.Catalog.Get(d.SQLIndex.Parent).Name(),
					),
					Hint: "You can drop constraint " + d.SQLIndex.Constraint.Name + " on table " + view.Catalog.Get(d.SQLIndex.Parent).Name() + " instead.",
				}
			}
		case *parser.AlterIndex:
			if s.Action != parser.AlterIndexActionRename && d.RelationKind != catalog.IndexRelation {
				return wrongKind(d, false)
			}
			if err := view.Check(env, access.Requirement{Object: ref, OwnerOnly: true}); err != nil {
				return err
			}
			if err := CatalogIndexDenied(d); err != nil {
				return err
			}
			if s.Action == parser.AlterIndexActionAttach && !d.SQLIndex.Unique && d.SQLIndex.Constraint == nil &&
				(d.SQLIndex.Method == catalog.BtreeMethod || d.SQLIndex.Method == catalog.HashMethod) &&
				view.Catalog.MustRelation(d.SQLIndex.Parent).Partition != nil &&
				(replayAllowed == nil || !replayAllowed(s, d)) {
				return sqlstate.New("0A000", "partitioned indexes are unsupported")
			}
			if s.Action == parser.AlterIndexActionRename {
				if err := view.CheckCreate(env, ref.Domain().Ref(ref.Epoch, d.Namespace())); err != nil {
					return err
				}
			}
		case *parser.Reindex:
			params, err := DecodeReindexOptions(s)
			if err != nil {
				return err
			}
			parent := d
			if s.Kind.Text == "index" {
				if d.RelationKind != catalog.IndexRelation {
					return wrongKind(d, false)
				}
				parent = view.Catalog.MustRelation(d.SQLIndex.Parent)
			} else if d.RelationKind != catalog.TableRelation && d.RelationKind != catalog.MaterializedViewRelation &&
				d.RelationKind != catalog.PartitionedRelation && !catalog.IsCatalogIndexParent(d) {
				return sqlstate.New("42809", fmt.Sprintf(`"%s" is not a table or materialized view`, d.Name()))
			}
			rights, err := view.Effective(env, ref.Domain().Ref(ref.Epoch, parent.Address()), false)
			if err != nil {
				return err
			}
			if rights&authorization.MaintainPrivilege == 0 {
				return sqlstate.New("42501", fmt.Sprintf("permission denied for %s %s", s.Kind.Text, d.Name()))
			}
			if catalog.IsCatalogIndex(d) || catalog.IsCatalogIndexParent(d) {
				if params.Concurrent {
					return sqlstate.New("0A000", "cannot reindex system catalogs concurrently")
				}
				if params.HasTablespace {
					relName := d.Name()
					if catalog.IsCatalogIndexParent(d) {
						var firstOID ids.OID
						for addr, idx := range catalog.OfKind[*catalog.Relation](view.Catalog.Descriptors()) {
							if idx.SQLIndex == nil || idx.SQLIndex.Parent != d.Address() {
								continue
							}
							if firstOID == 0 || addr.ObjectID < firstOID {
								firstOID = addr.ObjectID
								relName = idx.Name()
							}
						}
					}
					return sqlstate.New("0A000", fmt.Sprintf(`cannot move system relation "%s"`, relName))
				}
			} else if params.HasTablespace {
				tsAddr := view.Catalog.NameAddress(ids.NameKey{ClassID: ids.TablespaceClassID, Name: params.Tablespace})
				if tsAddr.ObjectID == 1664 {
					return sqlstate.New("22023", "only shared relations can be placed in pg_global tablespace")
				}
			}
			if parent.Partition != nil {
				return sqlstate.New("0A000", "partitioned indexes are unsupported")
			}
		}
	}
	for _, ref := range g.Indexes {
		d := view.Catalog.MustRelation(ref.Address)
		if d.SQLIndex == nil || g.Descriptors[d.SQLIndex.Parent] == nil {
			return ids.ErrCatalogReplaced
		}
	}
	for parent, count := range g.IndexSets {
		actual := 0
		for address, d := range catalog.OfKind[*catalog.Relation](view.Catalog.Descriptors()) {
			if d.SQLIndex == nil || d.SQLIndex.Parent != parent {
				continue
			}
			if g.Descriptors[address] == nil {
				return ids.ErrCatalogReplaced
			}
			actual++
		}
		if actual != count {
			return ids.ErrCatalogReplaced
		}
	}
	return nil
}

func concurrentDropDependency(view catalog.Read, env access.Environment, d, table *catalog.Relation) error {
	def := d.SQLIndex
	if def.PartitionParent == (ids.ObjectAddress{}) && def.Constraint == nil {
		return nil
	}
	path, err := env.ReferencePath()
	if err != nil {
		return err
	}
	var owner string
	if def.PartitionParent != (ids.ObjectAddress{}) {
		parent, ok := view.Relation(def.PartitionParent)
		if !ok {
			return ids.ErrCatalogReplaced
		}
		owner = "index " + stored.DependencyRelationName(view, parent, path)
	} else {
		owner = "constraint " + catalog.DependencyIdentifier(def.Constraint.Name) + " on table " + stored.DependencyRelationName(view, table, path)
	}
	diagnostic := sqlstate.New("2BP01", "cannot drop index "+stored.DependencyRelationName(view, d, path)+" because "+owner+" requires it")
	diagnostic.Hint = "You can drop " + owner + " instead."
	return diagnostic
}

func wrongKind(d *catalog.Relation, drop bool) error {
	diagnostic := sqlstate.New("42809", fmt.Sprintf(`"%s" is not an index`, d.Name()))
	if drop {
		switch d.RelationKind {
		case catalog.TableRelation, catalog.PartitionedRelation:
			diagnostic.Hint = "Use DROP TABLE to remove a table."
		case catalog.SequenceRelation:
			diagnostic.Hint = "Use DROP SEQUENCE to remove a sequence."
		case catalog.ViewRelation:
			diagnostic.Hint = "Use DROP VIEW to remove a view."
		}
	}
	return diagnostic
}

func RelationDropOwner(view access.View, env access.Environment, ref ids.ObjectRef, d *catalog.Relation) error {
	err := view.Check(env, access.Requirement{Object: ref, OwnerOnly: true})
	if err == nil {
		return nil
	}
	if _, validationErr := view.Object(ref); validationErr != nil {
		return validationErr
	}
	ns, ok := view.Catalog.Namespace(d.Namespace())
	if !ok {
		return fmt.Errorf("stuntgres: invalid sequence namespace")
	}
	namespace := ref.Domain().Ref(ref.Epoch, ns.Address())
	if view.Check(env, access.Requirement{Object: namespace, OwnerOnly: true}) == nil {
		return nil
	}
	return err
}
