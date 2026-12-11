package routine

import (
	"fmt"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/extension"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/sqltype"
)

// Select validation by the original declaration or input carrier, never by
// class spelling or its current extension membership. This also sends a
// detached lookalike to the authenticator rather than the generic GiST path.
func isHstoreSearchClass(view catalog.Read, class *catalog.OperatorClass) bool {
	if installation, ok := catalog.OriginInstallation(class); ok && installation.Implementation == extension.StockHstore {
		return true
	}
	input, ok := view.LookupType(sqltype.ID(class.InputType))
	return ok && input.IsHstore()
}

func bindHstoreGinSupport(
	view catalog.Read,
	class, captured sqltype.IndexClass,
	fact *catalog.OperatorClass,
	family *catalog.OperatorFamily,
) (sqltype.IndexClass, error) {
	bindings, err := extension.HstoreSearchClassBindings(view, fact)
	if err != nil {
		return class, err
	}
	installation, ok := catalog.OriginInstallation(fact)
	if !ok || installation.Implementation != extension.StockHstore {
		return class, fmt.Errorf("stuntgres: missing hstore GIN installation")
	}
	authority := installation.IndexAuthority()
	if authority == nil {
		return class, fmt.Errorf("stuntgres: missing hstore GIN authority")
	}
	input, inputOK := view.LookupType(sqltype.ID(fact.InputType))
	text, textOK := view.LookupType(sqltype.Text)
	texts, textsOK := view.LookupType(1009)
	if !inputOK || !input.IsHstore() || !textOK || !text.IsBuiltin() ||
		!textsOK || !texts.IsBuiltin() || !texts.IsArray() || texts.Element() != text {
		return class, fmt.Errorf("stuntgres: unavailable hstore GIN type generation")
	}
	if oldInput, oldTexts := captured.HstoreGinTypes(); (oldInput != nil || oldTexts != nil) && (oldInput != input || oldTexts != texts) {
		return class, fmt.Errorf("stuntgres: stale hstore GIN type capture")
	}
	class = class.WithHstoreGinTypes(input, texts)
	for slot := 1; slot <= 4; slot++ {
		member := bindings.Support[slot]
		proc, ok := view.Procedure(ids.ObjectAddress{ClassID: ids.ProcedureClassID, ObjectID: member.Function})
		if !ok || proc.Revision() == 0 {
			return class, fmt.Errorf("stuntgres: unavailable hstore GIN support routine")
		}
		support := sqltype.IndexSupport{
			Provider:        sqltype.HstoreGinSupport,
			Authority:       authority,
			Class:           uint32(fact.Address().ObjectID),
			Family:          uint32(fact.Family),
			Member:          uint32(member.Address().ObjectID),
			Routine:         uint32(member.Function),
			Left:            uint32(member.Left),
			Right:           uint32(member.Right),
			Revision:        uint64(member.Revision()),
			ClassRevision:   uint64(fact.Revision()),
			FamilyRevision:  uint64(family.Revision()),
			RoutineRevision: uint64(proc.Revision()),
		}
		if prior := captured.Support(slot); prior != (sqltype.IndexSupport{}) && prior != support {
			return class, fmt.Errorf("stuntgres: stale hstore GIN support capture")
		}
		class = class.WithSupport(slot, support)
	}
	for i, member := range bindings.Search {
		operator, ok := view.Operator(ids.ObjectAddress{ClassID: ids.OperatorClassID, ObjectID: member.Operator})
		if !ok || operator.Revision() == 0 {
			return class, fmt.Errorf("stuntgres: unavailable hstore GIN search operator")
		}
		proc, ok := view.Procedure(ids.ObjectAddress{ClassID: ids.ProcedureClassID, ObjectID: operator.Function})
		if !ok || proc.Revision() == 0 {
			return class, fmt.Errorf("stuntgres: unavailable hstore GIN operator routine")
		}
		search := sqltype.IndexSearch{
			Member:           uint32(member.Address().ObjectID),
			Operator:         uint32(member.Operator),
			Routine:          uint32(operator.Function),
			MemberRevision:   uint64(member.Revision()),
			OperatorRevision: uint64(operator.Revision()),
			RoutineRevision:  uint64(proc.Revision()),
		}
		ordinal := i + 1 // the released strategies are 7, 9, 10 and 11
		if prior := captured.Search(ordinal); prior != (sqltype.IndexSearch{}) && prior != search {
			return class, fmt.Errorf("stuntgres: stale hstore GIN search capture")
		}
		class = class.WithSearch(ordinal, search)
	}
	for ordinal := len(bindings.Search) + 1; ordinal <= 6; ordinal++ {
		if captured.Support(ordinal) != (sqltype.IndexSupport{}) || captured.Search(ordinal) != (sqltype.IndexSearch{}) {
			return class, fmt.Errorf("stuntgres: unexpected hstore GIN capture slot")
		}
	}
	return class, nil
}
