package dml

import (
	"stuntgres/internal/engine/analyze"
	"stuntgres/internal/engine/authorization"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/fdw"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/settings"
	"stuntgres/internal/engine/stored"
	"stuntgres/internal/engine/view"

	"stuntgres/internal/sqlstate"
)

// AdmitForeignWrite is the metadata-only decision for an already authorized
// physical target. Neither EXPLAIN nor retained CTE preparation enters a provider.
func AdmitForeignWrite(read catalog.Read, b *analyze.Binding, operation catalog.ForeignModifyOperation, restricted settings.RestrictedRelationKinds) (bool, error) {
	stock, err := fdw.RelationIsPostgresFDW(read, b.Relation)
	if err != nil {
		return false, err
	}
	if conflict := b.Insert.Conflict; conflict != nil {
		switch {
		case !stock:
			return false, sqlstate.New("0A000", "ON CONFLICT on foreign tables is unsupported in embedded mode")
		case conflict.Constraint != (ids.ObjectAddress{}) && conflict.NamedIndex == (ids.ObjectAddress{}):
			return false, sqlstate.New("42809", "constraint in ON CONFLICT clause has no associated index")
		case conflict.Constraint != (ids.ObjectAddress{}) || len(conflict.Keys) != 0 || conflict.Update != nil:
			return false, sqlstate.New("42P10", "there is no unique or exclusion constraint matching the ON CONFLICT specification")
		}
	}
	stock, err = AdmitForeignTarget(read, b.Relation, operation, restricted)
	if err != nil {
		return false, err
	}
	if b.CurrentOf != "" {
		return false, sqlstate.New("0A000", "positioned foreign modification is unsupported in embedded mode")
	}
	return stock, nil
}

// AdmitForeignTarget checks handler and writability metadata for one foreign
// relation target, including inherited foreign descendants.
func AdmitForeignTarget(read catalog.Read, relation *catalog.Relation, operation catalog.ForeignModifyOperation, restricted settings.RestrictedRelationKinds) (bool, error) {
	handler, err := fdw.RelationHandler(read, relation, restricted)
	if err != nil {
		return false, err
	}
	if err := fdw.ModifyAdmission(read, relation, handler, operation); err != nil {
		return false, err
	}
	return fdw.IsPostgresFDWHandler(handler), nil
}

// The last view layer owns the effective mapping unless it is security_invoker.
func ForeignCommandInvoker(b *analyze.Binding, current authorization.PrincipalRef) authorization.PrincipalRef {
	invoker := current
	if b.ViewWrite != nil {
		for _, layer := range view.ViewWriteOf(b.ViewWrite).Layers {
			invoker = layer.Relation.Owner
			if stored.ViewOf(layer.Relation).Invoker() {
				invoker = current
			}
		}
	}
	return invoker
}
