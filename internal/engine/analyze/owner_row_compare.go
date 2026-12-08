package analyze

import (
	"fmt"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/plan"
)

// ownerRowComparison projects comparison coordinates only. The retained trees,
// including physical Const payloads and references to external providers, are
// never rewritten. LikeInput remains the single owner of attribute/slot rules.
type ownerRowComparison struct {
	left, right LikeInput
	destination *catalog.Relation
	view        catalog.Read
}

// CompareOwnerRowExpressions compares an inherited definition in destination row
// coordinates, including retained TEMP row epochs. Invalid row layouts fail
// closed before the shared structural comparator visits either expression.
func CompareOwnerRowExpressions(left, right expr.Expr, input LikeInput, destination *catalog.Relation, view catalog.Read) (bool, error) {
	c := ownerRowComparison{left: input, right: LikeInput{Source: destination}, destination: destination, view: view}
	if !c.valid(left, c.left) || !c.valid(right, c.right) {
		return false, fmt.Errorf("stuntgres: invalid inherited row projection")
	}
	return (*Binder)(nil).sameGroupExpressionIn(left, right, nil, &c), nil
}

func (c *ownerRowComparison) valid(node expr.Expr, input LikeInput) bool {
	if input.Source == nil || c.destination == nil || len(input.Source.Attributes) != len(input.Source.Columns) || len(c.destination.Attributes) != len(c.destination.Columns) || input.TargetSlots != nil && len(input.TargetSlots) != len(input.Source.Columns) {
		return false
	}
	for slot := range input.Source.Columns {
		target := input.TargetSlot(slot)
		if target < 0 || target >= len(c.destination.Attributes) {
			return false
		}
	}
	valid := true
	plan.WalkExpression(node, func(node expr.Expr) {
		switch n := node.(type) {
		case plan.ColumnExpr:
			if sameRowOwner(n.Origin, input.Source) && (!c.validReference(n.Origin) || n.Slot < 0 || n.Slot >= len(input.Source.Attributes) || input.Source.Attributes[n.Slot] != n.Origin.Address.SubID) {
				valid = false
			}
		case plan.SystemAttributeExpr:
			if sameRowOwner(n.Owner, input.Source) && !c.validReference(n.Owner) {
				valid = false
			}
		}
	})
	return valid
}

func (c *ownerRowComparison) validReference(ref ids.ObjectRef) bool {
	// A retained definition keeps its original row-reference epoch across a
	// catalog replacement.
	return c.view.CatalogOwner() != nil && ref.Domain() != nil && ref.Domain() == c.view.CatalogOwner().Domain &&
		ref.Epoch != 0 && ref.Epoch <= c.view.Epoch()
}

func sameRowOwner(ref ids.ObjectRef, source *catalog.Relation) bool {
	address := ref.Address
	address.SubID = 0
	return address == source.Address()
}

func (c *ownerRowComparison) reference(ref ids.ObjectRef, input LikeInput) ids.ObjectRef {
	if !sameRowOwner(ref, input.Source) {
		return ref
	}
	attribute := ref.Address.SubID
	ref = c.view.CatalogOwner().Domain.Ref(c.view.Epoch(), c.destination.Address())
	if attribute != 0 {
		ref.Address.SubID, _ = input.Attribute(c.destination, attribute)
	}
	return ref
}

func (c *ownerRowComparison) column(node plan.ColumnExpr, input LikeInput) plan.ColumnExpr {
	if sameRowOwner(node.Origin, input.Source) {
		node.Origin = c.reference(node.Origin, input)
		node.Slot = input.TargetSlot(node.Slot)
	}
	return node
}
