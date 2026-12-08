package routine

import (
	"fmt"
	"slices"

	"stuntgres/internal/engine/authorization"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/extension"
	"stuntgres/internal/engine/functions"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/proc"
	"stuntgres/internal/sqltype"
)

// The cross-package interface is an identity carrier, not catalog authority.
// Dynamic extraction rejects arbitrary implementations and typed nil pointers.
func ExpressionRoutineDescriptor(node any) (*catalog.Procedure, error) {
	call, ok := node.(interface {
		CallRoutineReference() expr.RoutineReference
	})
	if !ok {
		return nil, nil
	}
	reference := call.CallRoutineReference()
	if reference == nil {
		return nil, nil
	}
	d, ok := reference.(*catalog.Procedure)
	if !ok || d == nil || d.Address().ClassID != ids.ProcedureClassID || d.Address().ObjectID == 0 || d.Address().SubID != 0 || d.Revision() == 0 {
		return nil, fmt.Errorf("stuntgres: invalid routine reference carrier")
	}
	return d, nil
}

// Ownership's domain tag proves carrier provenance only. The captured owner and
// ACL are never used as a permission decision, and a COW ACL/owner replacement
// does not require captured-descriptor pointer equality with the current root.
func ValidateRoutineDescriptor(view catalog.Read, roles authorization.Read, captured *catalog.Procedure) (*catalog.Procedure, error) {
	if err := roles.ValidatePrincipal(captured.Owner); err != nil {
		return nil, err
	}
	return currentRoutineDeclaration(view, captured)
}

// ValidateStoredRoutineDescriptor is ValidateRoutineDescriptor for stored SQL
// validation, which holds no role snapshot: the owner's provenance is checked
// against the principal domain of view's own engine, which is what the
// engine's committed role root would check.
func ValidateStoredRoutineDescriptor(view catalog.Read, captured *catalog.Procedure) (*catalog.Procedure, error) {
	if view.CatalogOwner() == nil {
		return nil, fmt.Errorf("stuntgres: foreign or zero principal")
	}
	if _, ok := view.Database(view.CatalogOwner().DatabaseAddress()); !ok ||
		captured.Owner.ID() == 0 ||
		captured.Owner != view.CatalogOwner().Principals.Principal(captured.Owner.ID()) {
		return nil, fmt.Errorf("stuntgres: foreign or zero principal")
	}
	return currentRoutineDeclaration(view, captured)
}

func currentRoutineDeclaration(view catalog.Read, captured *catalog.Procedure) (*catalog.Procedure, error) {
	current, ok := view.Procedure(captured.Address())
	if !ok {
		return nil, fmt.Errorf("stuntgres: stale routine declaration carrier")
	}
	if !SameRoutineDeclaration(current, captured) {
		// These authentic native bodies follow current routine environments,
		// not captured execution attributes. Keep every sealed recipe field
		// exact and validate the current installation before that exception.
		compatible := *captured
		switch {
		case extension.StockDblink.SupportsRoutineEnvironment(current) && extension.StockDblink.SupportsRoutineEnvironment(captured):
			if err := extension.StockDblink.ValidateProcedure(view, current); err != nil {
				return nil, err
			}
			compatible.Parallel, compatible.Cost, compatible.Rows = current.Parallel, current.Cost, current.Rows
		case current.Implementation == extension.StockBtreeGiST && captured.Implementation == extension.StockBtreeGiST:
			if err := extension.StockBtreeGiST.ValidateProcedure(view, current); err != nil {
				return nil, err
			}
			compatible.Parallel, compatible.Cost = current.Parallel, current.Cost
		default:
			return nil, fmt.Errorf("stuntgres: stale routine declaration carrier")
		}
		compatible.SecurityDefiner, compatible.Configuration = current.SecurityDefiner, current.Configuration
		if !SameRoutineDeclaration(current, &compatible) {
			return nil, fmt.Errorf("stuntgres: stale routine declaration carrier")
		}
	}
	if err := catalog.ValidateRoutineTransforms(view, current); err != nil {
		return nil, err
	}
	if current.Sepgsql != nil {
		if err := catalog.ValidateSepgsqlRoutine(view, current); err != nil {
			return nil, err
		}
	}
	if current.Host != nil || current.HostHandler != nil {
		if err := catalog.ValidateHostProcedure(view, current); err != nil {
			return nil, err
		}
	}
	if current.SQL != nil {
		language, exists := view.Get(current.Language).(*catalog.Language)
		if !exists || (catalog.LanguageProvider{}).Validate(view, language) != nil {
			return nil, fmt.Errorf("stuntgres: invalid routine language authority")
		}
		kind, err := catalog.ResolveLanguageExecution(view, language)
		if err != nil {
			return nil, err
		}
		if current.SQL.Kind == proc.PLpgSQLBody {
			if kind != catalog.PLpgSQLLanguage {
				return nil, fmt.Errorf("stuntgres: incompatible PL language capability")
			}
			handler, exists := view.Get(language.Call).(*catalog.Procedure)
			if !exists || handler.PLHandler != catalog.PLCallHandler || catalog.ValidatePLHandler(view, handler) != nil {
				return nil, fmt.Errorf("stuntgres: invalid PL call handler authority")
			}
		}
		if current.SQL.Kind == proc.SQLBody && kind != catalog.SQLLanguage {
			return nil, fmt.Errorf("stuntgres: incompatible SQL language capability")
		}
	}
	return current, nil
}

func SameRoutineDeclaration(current, captured *catalog.Procedure) bool {
	return current != nil &&
		captured != nil &&
		current.Address() == captured.Address() &&
		current.Signature == captured.Signature &&
		current.RoutineKind == captured.RoutineKind &&
		current.Result == captured.Result &&
		current.Strict == captured.Strict &&
		current.Volatility == captured.Volatility &&
		current.SecurityDefiner == captured.SecurityDefiner &&
		current.Parallel == captured.Parallel &&
		current.Cost == captured.Cost &&
		current.Rows == captured.Rows &&
		current.Configuration == captured.Configuration &&
		current.Builtin == captured.Builtin &&
		current.Implementation == captured.Implementation &&
		current.Installed == captured.Installed &&
		current.Display == captured.Display &&
		current.Transforms == captured.Transforms &&
		current.Language == captured.Language &&
		current.PLHandler == captured.PLHandler &&
		proc.SameRoutineDeclarationBody(current.DeclarationBody, captured.DeclarationBody) &&
		slices.Equal(current.DeclarationDependencies, captured.DeclarationDependencies) &&
		current.Sepgsql == captured.Sepgsql &&
		sameHostRoutine(current.Host, captured.Host) &&
		current.HostHandler == captured.HostHandler &&
		current.HostConversion == captured.HostConversion &&
		current.Conversion == captured.Conversion &&
		current.SQL == captured.SQL &&
		current.SQLBody == captured.SQLBody &&
		current.SQLDefaults == captured.SQLDefaults &&
		current.RangeConstructor == captured.RangeConstructor &&
		sameRoutineOrigin(current, captured) &&
		current.LiteralDefaults == captured.LiteralDefaults &&
		current.InputNames == captured.InputNames &&
		current.AccessMethod == captured.AccessMethod &&
		current.BrinSupport == captured.BrinSupport &&
		current.GinSupport == captured.GinSupport &&
		current.SnowballHelper == captured.SnowballHelper &&
		current.Dictionary == captured.Dictionary &&
		current.Foreign == captured.Foreign &&
		sameRoutineBody(current.Body, captured.Body) &&
		catalog.SameAggregateDefinition(current.Aggregate, captured.Aggregate)
}

// Current extension membership is mutable, including during replay completion.
// Independently remapped sealed recipes retain the same logical release and slot.
func sameRoutineOrigin(current, captured *catalog.Procedure) bool {
	a, b := current.Origin, captured.Origin
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return a.Valid(current.Address()) && b.Valid(captured.Address()) &&
		a.Declaration == b.Declaration && a.Installation.Cohort == b.Installation.Cohort &&
		a.Installation.Implementation == b.Installation.Implementation &&
		a.Installation.Provider == b.Installation.Provider && a.Installation.Version == b.Installation.Version
}

func sameRoutineBody(a, b []catalog.RoutineBodyEdge) bool {
	if len(a) != len(b) {
		return false
	}
	for i, left := range a {
		right := b[i]
		if left.Demand != right.Demand {
			return false
		}
		if left.Routine == nil || right.Routine == nil {
			if left.Routine != right.Routine {
				return false
			}
			continue
		}
		if left.Routine.Address() != right.Routine.Address() ||
			left.Routine.Builtin != right.Routine.Builtin ||
			left.Routine.Signature != right.Routine.Signature ||
			left.Routine.RoutineKind != right.Routine.RoutineKind ||
			left.Routine.Result != right.Routine.Result ||
			left.Routine.Implementation != right.Routine.Implementation ||
			left.Routine.SQL != right.Routine.SQL {
			return false
		}
	}
	return true
}

func ExpressionRecipeDescriptor(node any) (expr.RoutineRecipeReference, error) {
	carrier, ok := node.(interface {
		CallRoutineRecipeReference() expr.RoutineRecipeReference
	})
	if !ok || carrier.CallRoutineRecipeReference() == nil {
		return nil, nil
	}
	reference := carrier.CallRoutineRecipeReference()
	_, _, err := RoutineRecipeParts(reference)
	return reference, err
}

func RoutineRecipeParts(reference expr.RoutineRecipeReference) (*catalog.Relation, catalog.ViewPayload, error) {
	var owner *catalog.Relation
	var presentation catalog.ViewPayload
	switch recipe := reference.(type) {
	case *catalog.Relation:
		if recipe == nil || recipe.RelationKind != catalog.ViewRelation {
			return nil, nil, fmt.Errorf("stuntgres: invalid grafted routine recipe")
		}
		owner, presentation = recipe, recipe.View
	case *catalog.RuleRoutineRecipe:
		if recipe == nil || recipe.Rule == 0 || recipe.Action < -1 {
			return nil, nil, fmt.Errorf("stuntgres: invalid grafted rule routine recipe")
		}
		owner, presentation = recipe.Owner, recipe.Presentation
	default:
		return nil, nil, fmt.Errorf("stuntgres: invalid grafted routine recipe")
	}
	if owner == nil || presentation == nil || owner.Address().ClassID != ids.RelationClassID || owner.Address().ObjectID == 0 {
		return nil, nil, fmt.Errorf("stuntgres: invalid grafted routine recipe")
	}
	if consumer, temporary := presentation.TemporaryConsumer(); consumer != (ids.ObjectAddress{}) && consumer != owner.Address() ||
		temporary != (ids.SessionToken{}) && consumer != owner.Address() {
		return nil, nil, fmt.Errorf("stuntgres: invalid grafted routine recipe")
	}
	return owner, presentation, nil
}

func PolymorphicBodyArgument(node expr.Expr, id ids.OID) expr.Expr {
	switch n := node.(type) {
	case functions.StringVariadic:
		if (id == 1285 || id == 1290) && len(n.Args) == 1 {
			return n.Args[0]
		}
	case functions.String:
		if id == 2003 && len(n.Args) == 2 {
			return n.Args[1]
		}
		if id == 2004 && len(n.Args) == 2 {
			return n.Args[0]
		}
	}
	return nil
}

func BodyCastMatches(edge catalog.RoutineBodyEdge, argument expr.Expr) bool {
	if argument == nil {
		return false
	}
	id := argument.ResultUsage().Type.BaseType().ID()
	return edge.Demand == catalog.BodyBooleanText && id == sqltype.Bool || edge.Demand == catalog.BodyNetworkText && (id == sqltype.Inet || id == sqltype.Cidr)
}

// Lifetime capture is conservative even where strict NULL later removes actual
// invocation. Only instance-selected polymorphic cast identities participate.
func WalkRoutineBody(outer *catalog.Procedure, node expr.Expr, visit func(*catalog.Procedure) error) error {
	argument := PolymorphicBodyArgument(node, outer.Address().ObjectID)
	for _, edge := range outer.Body {
		if (edge.Demand == catalog.BodyBooleanText || edge.Demand == catalog.BodyNetworkText) && !BodyCastMatches(edge, argument) {
			continue
		}
		if err := visit(edge.Routine); err != nil {
			return err
		}
		if err := WalkRoutineBody(edge.Routine, nil, visit); err != nil {
			return err
		}
	}
	return nil
}

func sameHostRoutine(a, b *catalog.HostRoutine) bool {
	if a == nil || b == nil {
		return a == b
	}
	return a.Program == b.Program &&
		a.Layout == b.Layout &&
		slices.Equal(a.Converters, b.Converters) &&
		slices.Equal(a.Pairs, b.Pairs) &&
		slices.Equal(a.Tokens, b.Tokens)
}
