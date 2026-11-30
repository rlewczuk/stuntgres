package stored

import (
	"fmt"
	"slices"
	"strings"

	"stuntgres/internal/engine/analyze"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/extension"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/sqltype"
)

type TriggerEvent uint8

const (
	TriggerInsert TriggerEvent = 1 << iota
	TriggerUpdate
	TriggerDelete
	TriggerTruncate
)

type TriggerTiming uint8

const (
	TriggerBefore TriggerTiming = iota + 1
	TriggerAfter
	TriggerInstead
)

func triggerTimingSQL(timing TriggerTiming) (string, error) {
	switch timing {
	case TriggerBefore:
		return "BEFORE", nil
	case TriggerAfter:
		return "AFTER", nil
	case TriggerInstead:
		return "INSTEAD OF", nil
	default:
		return "", fmt.Errorf("stuntgres: invalid trigger timing")
	}
}

type TriggerLevel uint8

const (
	TriggerRow TriggerLevel = iota + 1
	TriggerStatement
)

type TriggerParts struct {
	OID            ids.OID
	Name           string
	Mode           catalog.TriggerMode
	Relation       ids.ObjectRef
	Procedure      ids.ObjectRef
	Parent         ids.ObjectAddress // Parent trigger identity for a partition clone.
	ParentRevision ids.DefinitionRevision
	Constraint     catalog.TriggerConstraint
	Events         TriggerEvent
	Timing         TriggerTiming
	Level          TriggerLevel
	UpdateColumns  []int32
	OldTable       string // Empty means no OLD transition relation.
	NewTable       string // Empty means no NEW transition relation.
	Arguments      []string
	When           expr.Expr
	Presentation   *View
	Binding        *analyze.Binding
	References     []ids.ObjectAddress
	AutoExtensions []ids.ObjectAddress
}

type Trigger struct{ parts TriggerParts }

func validateTriggerParts(p TriggerParts) error {
	if !p.Mode.Normalized().Valid() {
		return fmt.Errorf("stuntgres: invalid trigger mode")
	}
	if p.OID == 0 ||
		p.Name == "" ||
		p.Relation.Address.ClassID != ids.RelationClassID ||
		p.Relation.Address.ObjectID == 0 ||
		p.Procedure.Address.ClassID != ids.ProcedureClassID ||
		p.Procedure.Address.ObjectID == 0 ||
		p.Events == 0 ||
		p.Events&^(TriggerInsert|TriggerUpdate|TriggerDelete|TriggerTruncate) != 0 ||
		(p.When == nil) != (p.Presentation == nil) ||
		(p.When == nil) != (p.Binding == nil) {
		return fmt.Errorf("stuntgres: invalid trigger definition")
	}
	if (p.Timing != TriggerBefore && p.Timing != TriggerAfter && p.Timing != TriggerInstead) ||
		(p.Level != TriggerRow && p.Level != TriggerStatement) ||
		p.Events&TriggerTruncate != 0 && p.Level != TriggerStatement ||
		p.Parent.ObjectID != 0 && p.Level != TriggerRow {
		return fmt.Errorf("stuntgres: invalid trigger timing or level")
	}
	if p.Timing == TriggerInstead &&
		(p.Level != TriggerRow ||
			p.Events&TriggerTruncate != 0 ||
			p.When != nil ||
			p.Presentation != nil ||
			p.Binding != nil ||
			len(p.UpdateColumns) != 0 ||
			p.Parent != (ids.ObjectAddress{}) ||
			p.ParentRevision != 0) {
		return fmt.Errorf("stuntgres: invalid INSTEAD OF trigger definition")
	}
	if p.OldTable != "" || p.NewTable != "" {
		if p.Constraint.OID != 0 ||
			p.Timing != TriggerAfter ||
			p.Events != TriggerInsert && p.Events != TriggerUpdate && p.Events != TriggerDelete ||
			len(p.UpdateColumns) != 0 ||
			p.OldTable != "" && p.Events == TriggerInsert ||
			p.NewTable != "" && p.Events == TriggerDelete ||
			p.OldTable == p.NewTable ||
			p.Level == TriggerRow && p.Parent.ObjectID != 0 {
			return fmt.Errorf("stuntgres: invalid trigger transition relations")
		}
	}
	c := p.Constraint
	if c.OID == 0 {
		if c != (catalog.TriggerConstraint{}) {
			return fmt.Errorf("stuntgres: partial trigger constraint definition")
		}
	} else if c.OID == p.OID ||
		c.Name == "" ||
		p.Timing != TriggerAfter ||
		p.Level != TriggerRow ||
		p.Events&TriggerTruncate != 0 ||
		c.InitiallyDeferred && !c.Deferrable ||
		c.From != (ids.ObjectRef{}) && (c.From.Address.ClassID != ids.RelationClassID || c.From.Address.ObjectID == 0 || c.From.Address.SubID != 0) {
		return fmt.Errorf("stuntgres: invalid trigger constraint definition")
	}
	if p.When != nil && (p.When.ResultUsage().Type == nil || p.When.ResultUsage().Type.ID() != sqltype.Bool) {
		return fmt.Errorf("stuntgres: nonboolean trigger condition")
	}
	if !slices.Contains(p.References, p.Procedure.Address) {
		return fmt.Errorf("stuntgres: missing trigger function dependency")
	}
	for i, a := range p.AutoExtensions {
		if a.ClassID != ids.ExtensionClassID || a.ObjectID == 0 || a.SubID != 0 || i > 0 && p.AutoExtensions[i-1].ObjectID >= a.ObjectID {
			return fmt.Errorf("stuntgres: invalid trigger extension dependency")
		}
	}
	return nil
}
func NewTrigger(p TriggerParts) (Trigger, error) {
	p.Mode = p.Mode.Normalized()
	p.AutoExtensions = slices.Clone(p.AutoExtensions)
	slices.SortFunc(p.AutoExtensions, ids.CompareObjectID)
	p.AutoExtensions = slices.Compact(p.AutoExtensions)
	if err := validateTriggerParts(p); err != nil {
		return Trigger{}, err
	}
	p.UpdateColumns = slices.Clone(p.UpdateColumns)
	p.Arguments = slices.Clone(p.Arguments)
	p.References = slices.Clone(p.References)
	return Trigger{parts: p}, nil
}
func (t Trigger) Parts() TriggerParts       { return t.parts }
func (t Trigger) Name() string              { return t.parts.Name }
func (t Trigger) OID() ids.OID              { return t.parts.OID }
func (t Trigger) Mode() catalog.TriggerMode { return t.parts.Mode.Normalized() }

// WithMode replaces only the immutable envelope, retaining executable backing.
func (t Trigger) WithMode(mode catalog.TriggerMode) (Trigger, error) {
	if !mode.Valid() {
		return Trigger{}, fmt.Errorf("stuntgres: invalid trigger mode")
	}
	t.parts.Mode = mode
	return t, nil
}

// WithConstraintName replaces only the independent constraint label.
func (t Trigger) WithConstraintName(name string) (Trigger, error) {
	if t.parts.Constraint.OID == 0 || name == "" {
		return Trigger{}, fmt.Errorf("stuntgres: invalid trigger constraint rename")
	}
	t.parts.Constraint.Name = name
	return t, nil
}

// WithParentRevision advances clone provenance without rebuilding its recipe.
func (t Trigger) WithParentRevision(revision ids.DefinitionRevision) Trigger {
	t.parts.ParentRevision = revision
	return t
}

func (t Trigger) SameExecutable(other Trigger) bool {
	a, b := t.parts, other.parts
	return a.OID == b.OID &&
		a.Name == b.Name &&
		a.Constraint == b.Constraint &&
		a.Relation == b.Relation &&
		a.Procedure == b.Procedure &&
		a.Parent == b.Parent &&
		a.Events == b.Events &&
		a.Timing == b.Timing &&
		a.Level == b.Level &&
		a.OldTable == b.OldTable &&
		a.NewTable == b.NewTable &&
		a.Binding == b.Binding &&
		a.Presentation == b.Presentation &&
		slices.Equal(a.UpdateColumns, b.UpdateColumns) &&
		slices.Equal(a.Arguments, b.Arguments) &&
		slices.Equal(a.References, b.References) &&
		slices.Equal(a.AutoExtensions, b.AutoExtensions)
}
func (t Trigger) Fires(event TriggerEvent, targets []int32) bool {
	if t.parts.Events&event == 0 {
		return false
	}
	if event != TriggerUpdate || len(t.parts.UpdateColumns) == 0 {
		return true
	}
	for _, column := range t.parts.UpdateColumns {
		if slices.Contains(targets, column) {
			return true
		}
	}
	return false
}

type TriggerList []Trigger

func (t TriggerList) Len() int                    { return len(t) }
func (t TriggerList) OID(i int) ids.OID           { return t[i].parts.OID }
func (t TriggerList) ConstraintOID(i int) ids.OID { return t[i].parts.Constraint.OID }
func (t TriggerList) ConstraintName(i int) string { return t[i].parts.Constraint.Name }

func (t TriggerList) Visit(visit func(catalog.TriggerFact) error) error {
	for _, definition := range t {
		p := definition.parts
		if err := visit(
			catalog.TriggerFact{
				OID:            p.OID,
				Name:           p.Name,
				Constraint:     p.Constraint,
				Procedure:      p.Procedure.Address,
				Parent:         p.Parent,
				References:     p.References,
				AutoExtensions: p.AutoExtensions,
				UpdateColumns:  p.UpdateColumns,
			},
		); err != nil {
			return err
		}
	}
	return nil
}
func (t TriggerList) Validate(read catalog.Read, owner *catalog.Relation) error {
	if len(t) != 0 &&
		owner.RelationKind != catalog.TableRelation &&
		owner.RelationKind != catalog.PartitionedRelation &&
		owner.RelationKind != catalog.ForeignRelation &&
		owner.RelationKind != catalog.ViewRelation {
		return fmt.Errorf("stuntgres: trigger payload on invalid relation kind")
	}
	previous := ""
	var constraintNames map[string]bool
	for i, definition := range t {
		p := definition.parts
		if err := validateTriggerParts(p); err != nil {
			return err
		}
		if p.OldTable != "" || p.NewTable != "" {
			if owner.RelationKind != catalog.TableRelation && owner.RelationKind != catalog.PartitionedRelation ||
				p.Level == TriggerRow &&
					(owner.RelationKind == catalog.PartitionedRelation || owner.Membership != nil || owner.Inheritance != nil && len(owner.Inheritance.Parents) != 0) {
				return fmt.Errorf("stuntgres: trigger transition relations on invalid relation kind")
			}
		}
		if p.Constraint.OID != 0 {
			if owner.RelationKind != catalog.TableRelation && owner.RelationKind != catalog.PartitionedRelation {
				return fmt.Errorf("stuntgres: constraint trigger on invalid relation kind")
			}
			if constraintNames == nil {
				constraintNames = make(map[string]bool)
			}
			base := *owner
			base.Triggers = nil
			if constraintNames[p.Constraint.Name] || catalog.RelationConstraintNameExists(&base, p.Constraint.Name) {
				return fmt.Errorf("stuntgres: duplicate trigger constraint name")
			}
			constraintNames[p.Constraint.Name] = true
			if from := p.Constraint.From; from != (ids.ObjectRef{}) {
				if _, ok := read.Relation(from.Address); !ok || !ReferenceEpochValid(read, owner, from) {
					return fmt.Errorf("stuntgres: invalid constraint trigger FROM provenance")
				}
			}
		}
		if owner.RelationKind == catalog.ViewRelation {
			if p.Events&TriggerTruncate != 0 || p.Timing != TriggerInstead && p.Level != TriggerStatement {
				return fmt.Errorf("stuntgres: invalid view trigger definition")
			}
		} else if p.Timing == TriggerInstead {
			return fmt.Errorf("stuntgres: INSTEAD OF trigger on non-view relation")
		}
		if i > 0 && strings.Compare(previous, p.Name) >= 0 {
			return fmt.Errorf("stuntgres: unordered trigger payload")
		}
		previous = p.Name
		if p.Relation.Address != owner.Address() || !ReferenceEpochValid(read, owner, p.Relation) || !ReferenceEpochValid(read, owner, p.Procedure) {
			return fmt.Errorf("stuntgres: invalid trigger provenance")
		}
		d, ok := read.Get(p.Procedure.Address).(*catalog.Procedure)
		if !ok || !catalog.SupportsDMLTrigger(d) {
			return fmt.Errorf("stuntgres: invalid trigger function")
		}
		if err := (ProcedureProvider{}).Validate(read, d); err != nil {
			return err
		}
		if err := validateTriggerWhen(read, owner, p); err != nil {
			return err
		}
		for _, address := range p.AutoExtensions {
			ext, ok := read.Extension(address)
			if !ok {
				return fmt.Errorf("stuntgres: missing trigger extension dependency")
			}
			if err := (extension.CatalogProvider{Class: ids.ExtensionClassID}).Validate(read, ext); err != nil {
				return err
			}
		}
		for _, attribute := range p.UpdateColumns {
			if !owner.HasAttribute(attribute) {
				return fmt.Errorf("stuntgres: missing trigger UPDATE attribute")
			}
		}
		for _, address := range p.References {
			whole := address
			whole.SubID = 0
			if read.Get(whole) == nil {
				return fmt.Errorf("stuntgres: missing trigger dependency")
			}
			if address.SubID > 0 {
				relation, ok := read.Get(whole).(*catalog.Relation)
				if !ok || !relation.HasAttribute(address.SubID) {
					return fmt.Errorf("stuntgres: missing trigger dependency attribute")
				}
			}
		}
	}
	return nil
}
func TriggersOf(d *catalog.Relation) []Trigger { list, _ := d.Triggers.(TriggerList); return list }
func TriggersPayload(list []Trigger) catalog.TriggersPayload {
	if len(list) == 0 {
		return nil
	}
	return TriggerList(list)
}
