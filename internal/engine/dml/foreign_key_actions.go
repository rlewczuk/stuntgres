package dml

import (
	"cmp"
	"slices"
	"strconv"
	"strings"
	"stuntgres/internal/engine/analyze"
	"stuntgres/internal/engine/authorization"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/index"
	"stuntgres/internal/engine/storage"
	"stuntgres/internal/engine/table"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqltype"
)

type ForeignKeyJob struct {
	Child, Parent, Index   *catalog.Relation
	Definition             catalog.ForeignKeyConstraint
	Comparisons            []table.ForeignKeyComparison
	ChildKey               []sqltype.Value // Reused across final rows and waited probes.
	DeletePlan, UpdatePlan *ForeignKeyActionPlan
	partition              *partitionForeignKeyJob
	projection             *foreignKeyProjection
}

func SameForeignKeyDefinition(a, b catalog.ForeignKeyConstraint) bool {
	return a.Deferrable == b.Deferrable &&
		a.InitiallyDeferred == b.InitiallyDeferred &&
		a.NotEnforced == b.NotEnforced &&
		a.OID == b.OID &&
		a.ParentOID == b.ParentOID &&
		a.TriggerOIDs == b.TriggerOIDs &&
		a.Target == b.Target &&
		a.Index == b.Index &&
		a.Period == b.Period &&
		a.Full == b.Full &&
		a.UpdateAction == b.UpdateAction &&
		a.DeleteAction == b.DeleteAction &&
		slices.Equal(a.Attributes, b.Attributes) &&
		slices.Equal(a.Referenced, b.Referenced) &&
		slices.Equal(a.DeleteAttributes, b.DeleteAttributes)
}

func RefreshForeignKeyActionJob(view catalog.Read, job *ForeignKeyJob) error {
	child, cok := view.Relation(job.Child.Address())
	parent, pok := view.Relation(job.Parent.Address())
	idx, iok := view.Relation(job.Index.Address())
	if !cok ||
		!pok ||
		!iok ||
		idx.SQLIndex == nil ||
		!index.SameRelationRowShape(child, job.Child) ||
		!index.SameRelationRowShape(parent, job.Parent) ||
		!index.SameIndexKeySemantics(idx, job.Index) {
		return ids.ErrCatalogReplaced
	}
	if job.projection != nil {
		p := job.projection
		owner, ok := view.Relation(p.owner.Address())
		if !ok || owner.Partition != p.owner.Partition ||
			!slices.Contains(owner.Partition.Children, child.Address()) ||
			child.Membership != job.Child.Membership || parent.Membership != job.Parent.Membership ||
			idx.SQLIndex.PartitionParent != job.Index.SQLIndex.PartitionParent ||
			!sameCapturedForeignKey(owner, p.definition) ||
			!sameCapturedForeignKey(child, p.local) {
			return ids.ErrCatalogReplaced
		}
	} else {
		current := foreignKeyDefinition(child, job.Definition.OID)
		if current == nil || !SameForeignKeyDefinition(*current, job.Definition) {
			return ids.ErrCatalogReplaced
		}
		job.Definition = *current
	}
	if p := job.partition; p != nil {
		childRoot, cok := view.Relation(p.child.Address())
		parentRoot, pok := view.Relation(p.parent.Address())
		if !cok || !pok || childRoot.Partition != p.child.Partition || parentRoot.Partition != p.parent.Partition {
			return ids.ErrCatalogReplaced
		}
		for i := range p.leaves {
			if err := RefreshForeignKeyActionJob(view, &p.leaves[i]); err != nil {
				return err
			}
		}
	}
	job.Child, job.Parent, job.Index = child, parent, idx
	return nil
}

func sameCapturedForeignKey(owner *catalog.Relation, captured *catalog.ForeignKeyConstraint) bool {
	current := foreignKeyDefinition(owner, captured.OID)
	return current == captured || current != nil && SameForeignKeyDefinition(*current, *captured)
}

// This authority is private to one statement and one captured physical child.
// It never substitutes for the initiating target's admission or candidate view.
type ForeignKeyActionAdmission struct {
	Ref               ids.ObjectRef
	Storage           *storage.Relation
	Relation          *catalog.Relation
	Tx                ids.TxRef
	Jobs              []ForeignKeyJob
	Writable, Mutated bool
}

type ForeignKeyActionTransition struct {
	Relation             ids.ObjectAddress
	Old, Next            storage.RowVersion
	Moved                bool                       // a partition UPDATE ended the old physical version
	Owner                authorization.PrincipalRef // zero means the initiating statement's actor
	Command              uint64                     // zero is the root statement; child SQL commands are distinct
	ActionsDone, Checked bool
	// Event-time eligibility, sorted by constraint identity, survives later
	// mode/role changes before draining. The capture is immutable once shared.
	Suppressed []ForeignKeyTriggerSuppression
}

type ForeignKeyTriggerSuppression struct {
	Constraint ids.OID
	Slots      uint8
}

func (event ForeignKeyActionTransition) TriggerFires(constraint ids.OID, slot int) bool {
	at, found := slices.BinarySearchFunc(event.Suppressed, constraint, func(suppressed ForeignKeyTriggerSuppression, oid ids.OID) int {
		return cmp.Compare(suppressed.Constraint, oid)
	})
	return !found || event.Suppressed[at].Slots&(1<<slot) == 0
}

func ForeignKeyActionSameKey(comparisons []table.ForeignKeyComparison, old, next []sqltype.Value) bool {
	for _, comparison := range comparisons {
		if !sqltype.SameDatum(old[comparison.Parent], next[comparison.Parent]) {
			return false
		}
	}
	return true
}

// ForeignKeyActionScope is the statement's foreign-key action slot: admitted
// referencing relations, row transitions, settling state and prepared check
// jobs.
type ForeignKeyActionScope struct {
	Admissions     map[ids.ObjectAddress]*ForeignKeyActionAdmission
	Transitions    []ForeignKeyActionTransition
	Settling       bool
	ExclusionAdded bool // a new event admitted while settling actions
	Jobs           []ForeignKeyJob
	Command        uint64 // the bounded command whose pending events are being completed
}

type ForeignKeyActionPlan struct {
	Targets, ParentSlots []int
	Defaults             []expr.Expr
	DefaultOrigins       []analyze.DefaultOrigin
	Conversions          []sqltype.CoercionPlan
	Convert              []bool
	Input                sqltype.InputEnvironment
	DomainChecks         bool
}

func ForeignKeyActionQuery(job *ForeignKeyJob, event ForeignKeyActionTransition, action parser.ForeignKeyAction, view catalog.Read) string {
	var q strings.Builder
	target := job.Child
	if job.projection != nil {
		target = job.projection.owner
	}
	deletion := action == parser.ForeignKeyCascade && event.Next.Row == 0
	if deletion {
		q.WriteString("DELETE FROM ")
	} else {
		q.WriteString("UPDATE ")
	}
	if target.Partition == nil {
		q.WriteString("ONLY ")
	}
	q.WriteString(catalog.QuoteIdentifier(view.Get(target.Namespace()).Name()))
	q.WriteByte('.')
	q.WriteString(catalog.QuoteIdentifier(target.Name()))
	offset := 0
	if !deletion {
		q.WriteString(" SET ")
		attributes := job.Definition.Attributes
		if event.Next.Row == 0 && len(job.Definition.DeleteAttributes) != 0 {
			attributes = job.Definition.DeleteAttributes
		}
		for i, a := range attributes {
			if i != 0 {
				q.WriteString(", ")
			}
			q.WriteString(catalog.QuoteIdentifier(job.Child.Columns[slices.Index(job.Child.Attributes, a)].Name))
			q.WriteString(" = ")
			switch action {
			case parser.ForeignKeyCascade:
				q.WriteByte('$')
				q.WriteString(strconv.Itoa(i + 1))
				offset++
			case parser.ForeignKeySetNull:
				q.WriteString("NULL")
			case parser.ForeignKeySetDefault:
				q.WriteString("DEFAULT")
			}
		}
	}
	q.WriteString(" WHERE ")
	for i, a := range job.Definition.Attributes {
		if i != 0 {
			q.WriteString(" AND ")
		}
		childSlot := slices.Index(job.Child.Attributes, a)
		parentSlot := slices.Index(job.Parent.Attributes, job.Definition.Referenced[i])
		var comparison sqltype.IndexForeignKeyComparison
		for _, c := range job.Comparisons {
			if c.Child == childSlot {
				comparison = c.Comparison
				break
			}
		}
		parentInput, childInput := comparison.InputTypes()
		q.WriteByte('$')
		q.WriteString(strconv.Itoa(offset + i + 1))
		if job.Parent.Columns[parentSlot].Usage.Type != parentInput {
			q.WriteString("::")
			q.WriteString(catalog.Identifier(parentInput.NamespaceName()))
			q.WriteByte('.')
			q.WriteString(catalog.Identifier(parentInput.Name()))
		}
		q.WriteString(" OPERATOR(pg_catalog.=) ")
		q.WriteString(catalog.QuoteIdentifier(job.Child.Columns[childSlot].Name))
		if job.Child.Columns[childSlot].Usage.Type != childInput {
			q.WriteString("::")
			q.WriteString(catalog.Identifier(childInput.NamespaceName()))
			q.WriteByte('.')
			q.WriteString(catalog.Identifier(childInput.Name()))
		}
	}
	return q.String()
}
