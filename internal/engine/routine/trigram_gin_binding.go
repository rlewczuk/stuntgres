package routine

import (
	"fmt"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/extension"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/sqltype"
)

func pgTrgmInstalledIndexClass(fact *catalog.OperatorClass) bool {
	return fact.Origin != nil && fact.Origin.Installation != nil && fact.Origin.Installation.Implementation == extension.StockPgTrgm
}

func bindTrigramGinSupport(view catalog.Read, class, captured sqltype.IndexClass, fact *catalog.OperatorClass, family *catalog.OperatorFamily) (sqltype.IndexClass, error) {
	bindings, err := extension.PgTrgmClassBindings(view, fact)
	if err != nil {
		return class, err
	}
	if bindings.Support[1] == nil {
		return class, fmt.Errorf("stuntgres: missing trigram GIN comparator")
	}
	authority := fact.Origin.Installation.IndexAuthority()
	for slot := 1; slot <= 6; slot++ {
		var support sqltype.IndexSupport
		if member := bindings.Support[slot]; member != nil {
			proc := view.MustProcedure(ids.ObjectAddress{ClassID: ids.ProcedureClassID, ObjectID: member.Function})
			support = sqltype.IndexSupport{
				Provider:        sqltype.TrigramIndexSupport,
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
		}
		if prior := captured.Support(slot); prior != (sqltype.IndexSupport{}) && prior != support {
			return class, fmt.Errorf("stuntgres: stale trigram GIN support capture")
		}
		class = class.WithSupport(slot, support)
	}
	procedureProvider := view.CatalogOwner().Provider(ids.ProcedureClassID)
	for i, strategy := range [...]int16{1, 3, 4, 5, 6, 7, 9, 11} {
		ordinal := i + 1
		var search sqltype.IndexSearch
		if member := bindings.Strategies[strategy]; member != nil {
			op, _ := view.Operator(ids.ObjectAddress{ClassID: ids.OperatorClassID, ObjectID: member.Operator})
			proc, ok := view.Procedure(ids.ObjectAddress{ClassID: ids.ProcedureClassID, ObjectID: op.Function})
			if !ok {
				return class, fmt.Errorf("stuntgres: missing trigram GIN search routine")
			}
			if err := procedureProvider.Validate(view, proc); err != nil {
				return class, err
			}
			search = sqltype.IndexSearch{
				Member:           uint32(member.Address().ObjectID),
				Operator:         uint32(member.Operator),
				Routine:          uint32(op.Function),
				MemberRevision:   uint64(member.Revision()),
				OperatorRevision: uint64(op.Revision()),
				RoutineRevision:  uint64(proc.Revision()),
			}
		}
		if prior := captured.Search(ordinal); prior != (sqltype.IndexSearch{}) && prior != search {
			return class, fmt.Errorf("stuntgres: stale trigram GIN search capture")
		}
		class = class.WithSearch(ordinal, search)
	}
	storage, _ := view.LookupType(sqltype.Int4)
	return class.WithTrigramGinStorage(captured, storage)
}
