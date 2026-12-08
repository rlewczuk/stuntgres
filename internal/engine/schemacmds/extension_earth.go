package schemacmds

import (
	"fmt"
	"stuntgres/internal/engine/core"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/extension"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/engine/stored"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqltype"
)

// EarthChecks runs only inside the extension's catalog stage with e.mu held.
// Recipes use normal CHECK records and the same renderer/dependency authority
// as SQL-created domains; execution remains EvaluateDomainChecks.
func (h *extensionHost) EarthChecks(d *catalog.Type) error {
	view := h.E.StageRead(h.CatalogStage)
	base := d.SQLType.DomainBase()
	boolean, ok := view.LookupType(sqltype.Bool)
	if !ok || !base.Type.IsCube() || len(d.DomainChecks) != 0 {
		return fmt.Errorf("stuntgres: invalid earth domain staging")
	}
	cube, ok := view.Type(ids.ObjectAddress{ClassID: ids.TypeClassID, ObjectID: ids.OID(base.Type.ID())})
	if !ok {
		return fmt.Errorf("stuntgres: missing earth CHECK cube")
	}
	value, roots, err := extension.CaptureEarthCheckTrees(h.Context(), view, d)
	if err != nil {
		return err
	}
	property := expr.Properties{DomainDependent: true}
	binder := core.NewExpressionBinder(h.Context(), h.E, sqltype.InputEnvironment{}, h.Op, nil)
	auth := h.Auth
	auth.Catalog = view
	binder.Query.Auth = &auth
	for _, recipe := range []struct {
		name    string
		kind    sqltype.EarthCheck
		ordinal int
	}{
		{"not_3d", sqltype.EarthNot3D, 1}, {"not_point", sqltype.EarthNotPoint, 0}, {"on_surface", sqltype.EarthOnSurface, 2},
	} {
		helper, err := extension.EarthCheckHelper(view, cube, recipe.kind)
		if err != nil {
			return err
		}
		info := binder.Info(boolean.Usage(), parser.Position{}, property)
		info.RoutineReference = helper
		info.ReleaseTree = roots[recipe.ordinal]
		node := plan.EarthCheckExpr{Info: info, Kind: recipe.kind, Value: plan.DomainValueExpr{Info: expr.Info{Usage: base, Property: property, ReleaseTree: value}}}
		if recipe.kind == sqltype.EarthOnSurface {
			origin, err := base.Type.Input(h.Context(), "(0)", -1)
			if err != nil {
				return err
			}
			node.Origin = plan.LiteralExpr{Info: binder.Info(base, parser.Position{}, expr.Properties{}), Value: origin}
		}
		var refs []ids.ObjectRef
		if _, err := (stored.ScalarRenderer{DomainValue: &base, Dependencies: &refs}).SQL(h.Context(), view, node); err != nil {
			return err
		}
		oid, err := h.AllocateOID()
		if err != nil {
			return err
		}
		check := catalog.DomainCheckConstraint{OID: oid, Name: recipe.name, Ordinal: recipe.ordinal, Expression: node}
		for _, ref := range refs {
			address := ref.Address
			address.SubID = 0
			provider, ok := view.Descriptor(address)
			if !ok {
				return fmt.Errorf("stuntgres: missing earth CHECK provider")
			}
			check.Dependencies = append(check.Dependencies, catalog.ExpressionDependency{Ref: ref, Revision: provider.Revision()})
			h.CatalogStage.DomainBases = append(h.CatalogStage.DomainBases, provider)
		}
		d.DomainChecks = append(d.DomainChecks, check)
	}
	return nil
}
