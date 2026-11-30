package index

import (
	"context"
	"fmt"
	"slices"

	"stuntgres/internal/engine/access"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/lock"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqlstate"
)

// The grant plan of DROP INDEX, ALTER INDEX and REINDEX. The engine resolves
// names under Engine.mu and calls these steps in order: MaintenanceNames
// before the lock, then AddTarget per name, CollectGroup, AddAttach for
// ALTER INDEX ATTACH PARTITION, and FinishPlan. After releasing the lock it
// sorts the plan (SortLockOrder) and acquires ParentMode on the parents,
// ACCESS EXCLUSIVE on the indexes (SHARE UPDATE EXCLUSIVE for phased DROP,
// preceded by ACCESS EXCLUSIVE on the attached parent index if any),
// and AlterTarget's mode last.

// MaintenanceNames returns the relation names stmt targets, whether missing
// ones are skipped and whether it drops. Options and targets that do not
// require object lookup are checked here, before any lock.
func MaintenanceNames(stmt parser.Statement) (names []parser.ObjectName, ifExists, drop bool, err error) {
	switch v := stmt.(type) {
	case *parser.DropIndex:
		if v.Concurrent.Character != 0 {
			if len(v.Names) != 1 {
				return nil, false, false, sqlstate.New("0A000", "DROP INDEX CONCURRENTLY does not support dropping multiple objects")
			}
			if v.Mode == parser.DropCascade {
				return nil, false, false, sqlstate.New("0A000", "DROP INDEX CONCURRENTLY does not support CASCADE")
			}
		}
		names = v.Names
		ifExists = v.IfExists
		drop = true
	case *parser.AlterIndex:
		names = []parser.ObjectName{v.Name}
		ifExists = v.IfExists
	case *parser.Reindex:
		if err := ValidateReindexOptions(v); err != nil {
			return nil, false, false, err
		}
		if v.Kind.Text != "index" && v.Kind.Text != "table" {
			return nil, false, false, ReindexControlError(v)
		}
		names = []parser.ObjectName{v.Name}
	}
	return names, ifExists, drop, nil
}

// AddTarget records the resolution of name: ref, or err when resolution
// failed. missing reports that err is a missing relation or schema, which
// IF EXISTS turns into a notice. A target already in the plan is skipped.
func (g *MaintenanceGrant) AddTarget(view catalog.Read, name parser.ObjectName, ref ids.ObjectRef, err error, missing, drop, ifExists bool) error {
	if err != nil {
		if !missing {
			return err
		}
		kind, label := "relation", name.Parts[len(name.Parts)-1].Text
		diagnostic := err.(*sqlstate.Error)
		if diagnostic.Code == "3F000" {
			kind, label = "schema", name.Parts[0].Text
		} else if drop {
			kind = "index"
			err = sqlstate.New("42704", fmt.Sprintf(`index "%s" does not exist`, label))
		}
		if !ifExists {
			return err
		}
		g.Notices = append(
			g.Notices,
			sqlstate.Error{Severity: "NOTICE", SeverityUnlocalized: "NOTICE", Code: "00000", Message: fmt.Sprintf(`%s "%s" does not exist, skipping`, kind, label)},
		)
		return nil
	}
	if g.Descriptors[ref.Address] != nil {
		return nil
	}
	g.Targets = append(g.Targets, ref)
	g.Descriptors[ref.Address] = view.MustRelation(ref.Address)
	return nil
}

// CollectGroup checks the whole requested group, then collects the parents
// and indexes the statement locks. Wrong-kind targets fail the check and so
// never reach an index dereference.
func (g *MaintenanceGrant) CollectGroup(view access.View, env access.Environment, current catalog.Read, stmt parser.Statement, replayAllowed func(parser.Statement, *catalog.Relation) bool) error {
	if err := g.Check(view, env, stmt, false, replayAllowed); err != nil {
		return err
	}
	for _, ref := range g.Targets {
		d := g.Descriptors[ref.Address]
		switch v := stmt.(type) {
		case *parser.AlterIndex:
			if (v.Action == parser.AlterIndexActionSet || v.Action == parser.AlterIndexActionReset) && d.SQLIndex.Method == catalog.BloomMethod {
				parent := d.SQLIndex.Parent
				g.Parents = append(g.Parents, ref.Domain().Ref(ref.Epoch, parent))
				g.Descriptors[parent] = current.MustRelation(parent)
			}
		case *parser.DropIndex:
			g.Indexes = append(g.Indexes, ref)
			parent := d.SQLIndex.Parent
			if g.Descriptors[parent] == nil {
				table := current.MustRelation(parent)
				if v.Concurrent.Character != 0 {
					g.ConcurrentDrop = table.Persistence != "temporary"
					if !g.ConcurrentDrop {
						if err := concurrentDropDependency(current, env, d, table); err != nil {
							return err
						}
					}
				}
				g.Parents = append(g.Parents, ref.Domain().Ref(ref.Epoch, parent))
				g.Descriptors[parent] = table
			}
		case *parser.Reindex:
			parent := d.Address()
			if v.Kind.Text == "index" {
				parent = d.SQLIndex.Parent
				g.Indexes = append(g.Indexes, ref)
			}
			g.Parents = append(g.Parents, ref.Domain().Ref(ref.Epoch, parent))
			g.Descriptors[parent] = current.MustRelation(parent)
			if v.Kind.Text == "table" {
				g.IndexSets = map[ids.ObjectAddress]int{parent: 0}
				for address, descriptor := range current.Descriptors() {
					index, ok := descriptor.(*catalog.Relation)
					if !ok || index.SQLIndex == nil || index.SQLIndex.Parent != parent {
						continue
					}
					g.Indexes = append(g.Indexes, ref.Domain().Ref(ref.Epoch, address))
					g.Descriptors[address] = index
					g.IndexSets[parent]++
				}
			}
		}
	}
	return nil
}

// NeedsAttach reports whether stmt is ALTER INDEX ATTACH PARTITION with a
// target, whose partition the engine then resolves for AddAttach.
func (g *MaintenanceGrant) NeedsAttach(stmt parser.Statement) (*parser.AlterIndex, bool) {
	v, ok := stmt.(*parser.AlterIndex)
	return v, ok && v.Action == parser.AlterIndexActionAttach && len(g.Targets) > 0
}

// AddAttach adds the resolved partition index ref of ATTACH PARTITION and
// checks that it can attach to the target.
func (g *MaintenanceGrant) AddAttach(ctx context.Context, current catalog.Read, ref ids.ObjectRef) error {
	child := current.MustRelation(ref.Address)
	if child.SQLIndex == nil {
		diagnostic := wrongKind(child, false).(*sqlstate.Error)
		diagnostic.Code = "42P17"
		return diagnostic
	}
	g.Attach = ref
	g.Descriptors[ref.Address] = child
	g.Indexes = append(g.Indexes, ref)
	parent := g.Descriptors[g.Targets[0].Address]
	return PartitionIndexAttachCheck(ctx, current, parent, child)
}

// FinishPlan collects the partitioned-index members and rejects the
// unsupported forms of the statement.
func (g *MaintenanceGrant) FinishPlan(view access.View, stmt parser.Statement) error {
	if g.ConcurrentDrop {
		// Lock an attached parent index before the child, without adding the
		// parent to the drop group or locking its heap.
		target := g.Targets[0]
		parent := g.Descriptors[target.Address].SQLIndex.PartitionParent
		if parent != (ids.ObjectAddress{}) {
			d, ok := view.Catalog.Relation(parent)
			if !ok || d.SQLIndex == nil {
				return ids.ErrCatalogReplaced
			}
			g.ConcurrentDropParentIndex = target.Domain().Ref(target.Epoch, parent)
			g.Descriptors[parent] = d
		}
		return nil
	}
	if err := g.CollectPartitionIndexes(view, stmt); err != nil {
		return err
	}
	if len(g.Targets) == 0 {
		return nil
	}
	switch v := stmt.(type) {
	case *parser.AlterIndex:
		switch v.Action {
		case parser.AlterIndexActionSet, parser.AlterIndexActionReset:
			return validateIndexOptions(v, g.Descriptors[g.Targets[0].Address].SQLIndex.Method)
		case parser.AlterIndexActionTablespace:
			return capability("index tablespaces are unsupported", v.ActionPos)
		case parser.AlterIndexActionStatistics:
			return capability("index statistics are unsupported", v.ActionPos)
		}
	case *parser.Reindex:
		return ReindexControlError(v)
	}
	return nil
}

// SortLockOrder orders the parents and indexes by object ID, the order they
// are locked in.
func (g *MaintenanceGrant) SortLockOrder() {
	slices.SortFunc(g.Parents, ids.CompareRefObjectID)
	slices.SortFunc(g.Indexes, ids.CompareRefObjectID)
}

// ParentMode is SHARE UPDATE EXCLUSIVE for phased DROP, ACCESS EXCLUSIVE
// for other drops and attachment, and SHARE otherwise.
func (g *MaintenanceGrant) ParentMode(drop bool) lock.Mode {
	if g.ConcurrentDrop {
		return lock.ShareUpdateExclusive
	}
	if drop || g.Attach != (ids.ObjectRef{}) {
		return lock.AccessExclusive
	}
	return lock.Share
}

// AlterTarget returns the ALTER INDEX target and its lock mode: SHARE UPDATE
// EXCLUSIVE for a plain index, ACCESS EXCLUSIVE for a partitioned one. ok is
// false for other statements or when no target was found.
func (g *MaintenanceGrant) AlterTarget(stmt parser.Statement) (ref ids.ObjectRef, mode lock.Mode, ok bool) {
	if _, alter := stmt.(*parser.AlterIndex); !alter || len(g.Targets) == 0 {
		return ids.ObjectRef{}, 0, false
	}
	ref = g.Targets[0]
	mode = lock.AccessExclusive
	if g.Descriptors[ref.Address].RelationKind == catalog.IndexRelation {
		mode = lock.ShareUpdateExclusive
	}
	return ref, mode, true
}
