package index

import (
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/routine"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqltype"

	"stuntgres/internal/sqlstate"
)

// Index ordering owns comparison; existing column grouping owns normalized
// claims. Every key resolves usage through KeyUsage, so derived keys use their
// expression result usage while opclass, cross-input class, comparator and
// grouping admission apply identically; reject only the owned cross-input class
// whose equality differs.
func ValidateUniqueProviders(view catalog.Read, parent *catalog.Relation, definition *catalog.IndexDefinition, raw []parser.IndexKey) error {
	for i, key := range definition.Keys {
		position := parser.Position{}
		if len(raw) != 0 {
			position = raw[i].Pos
		}
		usage, err := KeyUsage(parent, key)
		if err != nil {
			return err
		}
		class, exists := view.OperatorClass(ids.OID(key.Class.OID()))
		if !exists {
			return sqlstate.NewAt("42704", "index operator class does not exist", position.Character)
		}
		if class.InputType == ids.OID(sqltype.BPChar) && usage.Type.BaseType().ID() != sqltype.BPChar {
			if len(raw) != 0 && raw[i].Opclass != nil {
				position = raw[i].Opclass.Parts[0].Pos
			}
			return sqlstate.NewAt("0A000", "unique index operator class is unsupported", position.Character)
		}
		if usage.Type.BaseType().ID() == sqltype.Inet || usage.Type.BaseType().ID() == sqltype.Cidr {
			if _, err := routine.BindIndexOrdering(view, usage, key.Class); err != nil {
				return err
			}
			continue
		}
		if _, err := bindUniqueGrouping(usage); err != nil {
			return err
		}
	}
	return nil
}

// SQL grouping admits bit strings, but unique indexes retain their prior key boundary.
func bindUniqueGrouping(usage sqltype.Usage) (sqltype.Grouping, error) {
	base := usage.Type.BaseType()
	for base.IsArray() {
		base = base.Element().BaseType()
	}
	switch base.ID() {
	case sqltype.Bit, sqltype.VarBit:
		return sqltype.Grouping{}, sqlstate.New("42883", "could not identify an equality operator for type "+usage.Type.DiagnosticName())
	}
	return sqltype.BindGrouping(usage)
}
