package stored

import (
	"context"
	"fmt"
	"strings"
	"unicode/utf8"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/extension"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/sqltype"
)

// ValidateDomainCheckDefinitions checks a domain's CHECK and NOT NULL
// ancestry, its CHECK records and their providers.
func ValidateDomainCheckDefinitions(view catalog.Read, domain *catalog.Type) error {
	base := domain.SQLType.DomainBase()
	if domain.SQLType.HasDomainChecks() != (len(domain.DomainChecks) != 0 || base.Type.HasDomainChecks()) {
		return fmt.Errorf("stuntgres: inconsistent domain CHECK ancestry")
	}
	if domain.SQLType.DomainNotNull() != (domain.SQLType.OwnDomainNotNull() || base.Type.DomainNotNull()) {
		return fmt.Errorf("stuntgres: inconsistent domain NOT NULL ancestry")
	}
	if !domain.SQLType.IsBuiltin() && domain.SQLType.OwnDomainNotNull() != (domain.DomainNotNull != nil) {
		return fmt.Errorf("stuntgres: inconsistent domain NOT NULL definition")
	}
	if nn := domain.DomainNotNull; nn != nil {
		if !domain.SQLType.OwnDomainNotNull() ||
			nn.OID == 0 ||
			nn.Name == "" ||
			len(nn.Name) > 63 ||
			!utf8.ValidString(nn.Name) ||
			strings.IndexByte(nn.Name, 0) >= 0 {
			return fmt.Errorf("stuntgres: invalid domain NOT NULL definition")
		}
		for _, check := range domain.DomainChecks {
			if check.Name == nn.Name {
				return fmt.Errorf("stuntgres: duplicate domain constraint name")
			}
		}
	}
	previous := ""
	for _, check := range domain.DomainChecks {
		if check.OID == 0 ||
			check.Name == "" ||
			len(check.Name) > 63 ||
			!utf8.ValidString(check.Name) ||
			strings.IndexByte(check.Name, 0) >= 0 ||
			previous != "" && previous >= check.Name ||
			check.Ordinal < 0 ||
			check.Expression == nil ||
			check.Expression.ResultUsage().Type == nil ||
			check.Expression.ResultUsage().Type.ID() != sqltype.Bool {
			return fmt.Errorf("stuntgres: invalid domain CHECK definition")
		}
		previous = check.Name
		renderer := ScalarRenderer{DomainValue: &base}
		if _, installed := check.Expression.(plan.EarthCheckExpr); installed {
			if len(check.Dependencies) == 0 {
				return fmt.Errorf("stuntgres: missing earth CHECK dependency manifest")
			}
			renderer.CapturedChecks = check.Dependencies
		}
		if _, err := renderer.SQL(context.Background(), view, check.Expression); err != nil {
			return err
		}
		for _, dependency := range check.Dependencies {
			address := dependency.Ref.Address
			address.SubID = 0
			provider, exists := view.Descriptor(address)
			if !exists || dependency.Ref.Domain() != view.CatalogOwner().Domain || dependency.Ref.Epoch != view.Epoch() {
				return fmt.Errorf("stuntgres: invalid domain CHECK provider")
			}
			switch provider.Kind() {
			case ids.TypeObject, ids.CollationObject, ids.ProcedureObject, ids.RelationObject:
			case ids.OperatorObject:
				if err := validateInstalledDomainCheckOperator(view, check.Expression, dependency.Ref); err != nil {
					return err
				}
			default:
				return fmt.Errorf("stuntgres: invalid domain CHECK provider")
			}
		}
	}
	return nil
}

// Selected installed operators are real CHECK dependencies. Their sealed
// declaration and current reciprocal links/principals must both be authentic.
func validateInstalledDomainCheckOperator(view catalog.Read, node expr.Expr, ref ids.ObjectRef) error {
	if view.CatalogOwner() == nil ||
		ref.Domain() != view.CatalogOwner().Domain ||
		ref.Epoch != view.Epoch() ||
		ref.Address.ClassID != ids.OperatorClassID ||
		ref.Address.SubID != 0 {
		return fmt.Errorf("stuntgres: invalid domain CHECK operator reference")
	}
	operator, ok := view.Operator(ref.Address)
	if !ok {
		return fmt.Errorf("stuntgres: missing domain CHECK operator")
	}
	if err := catalog.ValidateInstalledClassOrigin(view, operator); err != nil {
		return err
	}
	found := false
	var failure error
	plan.WalkExpression(node, func(child expr.Expr) {
		selected, ok := child.(plan.SelectedOperatorExpr)
		if !ok || selected.Ref != ref || failure != nil {
			return
		}
		if capture, isn := isnCaptureOf(selected.Provider); isn && !capture.cast {
			captured, ok := expr.InfoOf(selected.Provider).RoutineReference.(*catalog.Procedure)
			if !ok {
				return
			}
			if err := remapIsnRoutine(view, nil, captured, captured, capture, func(t *sqltype.Descriptor) *sqltype.Descriptor { return t }); err != nil {
				failure = err
				return
			}
			installation, exists := catalog.OriginInstallation(captured)
			if !exists ||
				!catalog.SameInstallation(operator, installation) ||
				operator.Left != ids.OID(capture.left.ID()) ||
				operator.Right != ids.OID(capture.right.ID()) ||
				operator.Result != 16 ||
				operator.Function != captured.Address().ObjectID {
				failure = fmt.Errorf("stuntgres: invalid ISN CHECK operator")
				return
			}
			slot := captured.Origin.Declaration - extension.IsnComparisonStart
			found = installation.Members[extension.IsnOperatorStart+slot] == operator.Address()
			if !found {
				failure = fmt.Errorf("stuntgres: invalid ISN CHECK member")
			}
			return
		}
		if capture, ltree := ltreeComparisonCaptureOf(selected.Provider); ltree {
			captured, ok := expr.InfoOf(selected.Provider).RoutineReference.(*catalog.Procedure)
			if !ok {
				return
			}
			if err := remapLtreeComparisonRoutine(view, nil, captured, captured, capture, func(t *sqltype.Descriptor) *sqltype.Descriptor { return t }); err != nil {
				failure = err
				return
			}
			installation, exists := catalog.OriginInstallation(captured)
			if !exists ||
				!catalog.SameInstallation(operator, installation) ||
				operator.Left != ids.OID(capture.left.ID()) ||
				operator.Right != ids.OID(capture.right.ID()) ||
				operator.Result != ids.OID(sqltype.Bool) ||
				operator.Function != captured.Address().ObjectID {
				failure = fmt.Errorf("stuntgres: invalid domain CHECK ltree operator declaration")
				return
			}
			for i := range 6 {
				if installation.Members[extension.LtreeComparisonProcedureStart+i] == captured.Address() &&
					installation.Members[extension.LtreeComparisonOperatorStart+i] == operator.Address() {
					found = true
					return
				}
			}
			failure = fmt.Errorf("stuntgres: invalid domain CHECK ltree operator member")
			return
		}
		if capture, hstore := hstoreComparisonCaptureOf(selected.Provider); hstore {
			captured, ok := expr.InfoOf(selected.Provider).RoutineReference.(*catalog.Procedure)
			if !ok {
				return
			}
			if err := remapHstoreComparisonRoutine(view, nil, captured, captured, capture, func(t *sqltype.Descriptor) *sqltype.Descriptor { return t }); err != nil {
				failure = err
				return
			}
			installation, exists := catalog.OriginInstallation(captured)
			if !exists ||
				!catalog.SameInstallation(operator, installation) ||
				operator.Left != ids.OID(capture.left.ID()) ||
				operator.Right != ids.OID(capture.right.ID()) ||
				operator.Result != ids.OID(sqltype.Bool) ||
				operator.Function != captured.Address().ObjectID {
				failure = fmt.Errorf("stuntgres: invalid domain CHECK hstore operator declaration")
				return
			}
			for i := range 6 {
				if installation.Members[extension.HstoreComparisonProcedureStart+i] == captured.Address() &&
					installation.Members[extension.HstoreComparisonOperatorStart+i] == operator.Address() {
					found = true
					return
				}
			}
			failure = fmt.Errorf("stuntgres: invalid domain CHECK hstore operator member")
			return
		}
		capture, cube := cubeComparisonCaptureOf(selected.Provider)
		captured, ok := expr.InfoOf(selected.Provider).RoutineReference.(*catalog.Procedure)
		if !cube || !ok {
			return
		}
		if err := remapCubeComparisonRoutine(view, nil, captured, captured, capture, func(t *sqltype.Descriptor) *sqltype.Descriptor { return t }); err != nil {
			failure = err
			return
		}
		installation, exists := catalog.OriginInstallation(captured)
		if !exists ||
			!catalog.SameInstallation(operator, installation) ||
			operator.Left != ids.OID(capture.left.ID()) ||
			operator.Right != ids.OID(capture.right.ID()) ||
			operator.Result != ids.OID(sqltype.Bool) ||
			operator.Function != captured.Address().ObjectID {
			failure = fmt.Errorf("stuntgres: invalid domain CHECK cube operator declaration")
			return
		}
		for i := range 6 {
			if len(installation.Members) == extension.CubeMemberCount &&
				installation.Members[3+i] == captured.Address() &&
				installation.Members[10+i] == operator.Address() {
				found = true
				return
			}
		}
		failure = fmt.Errorf("stuntgres: invalid domain CHECK cube operator member")
	})
	if failure != nil {
		return failure
	}
	if !found {
		return fmt.Errorf("stuntgres: invalid domain CHECK operator provider")
	}
	return nil
}
