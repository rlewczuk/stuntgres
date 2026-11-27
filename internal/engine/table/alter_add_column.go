package table

import (
	"errors"
	"fmt"
	"maps"
	"slices"

	"stuntgres/internal/engine/analyze"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/ddl"
	"stuntgres/internal/engine/exec"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/regobj"
	"stuntgres/internal/engine/sequence"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/engine/stored"
	"stuntgres/internal/engine/typedef"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqlstate"
	"stuntgres/internal/sqltype"
)

// Added defaults are execution-private. Only captured nonvolatile values enter
// transaction shape projections; persistent definitions retain their bound tree.
type AddedColumn struct {
	Attribute    int32
	Column       *parser.Column
	Declaration  analyze.ColumnDeclaration
	Expression   expr.Expr
	Dependencies []ids.ObjectRef // Borrowed cooked DEFAULT manifest, distinct from the ALTER statement.
	Consumer     *catalog.Relation
	Value        sqltype.Value
}

func AlterCookingError(err error) error {
	var diagnostic *sqlstate.Error
	if errors.As(err, &diagnostic) {
		copy := *diagnostic
		copy.Position = ""
		return sqlstate.InputDiagnostic(err, &copy)
	}
	return err
}

// PlanAddedColumns prepares the ADD COLUMN DEFAULT recipes and captures each
// nonvolatile value once; perRow reports a DEFAULT that needs a row rewrite.
func PlanAddedColumns(evaluation exec.Context, additions []AddedColumn) (map[int32]sqltype.Value, bool, error) {
	var fills map[int32]sqltype.Value
	perRow := false
	for i := range additions {
		added := &additions[i]
		if added.Expression != nil {
			recipe := evaluation
			recipe.RoutineRecipe, recipe.RoutineGraft = true, false
			recipe.RoutineReferences, recipe.RoutineConsumer = added.Dependencies, added.Consumer
			planned, _, err := exec.PreflightCoercionsWithPolicy(&recipe, added.Expression, true)
			if err != nil {
				return nil, false, AlterCookingError(err)
			}
			if err := exec.AdmitExpression(&recipe, planned, recipe.Catalog); err != nil {
				return nil, false, AlterCookingError(err)
			}
			added.Expression = planned
			properties := planned.Properties()
			// Only constraints on the destination domain force row demand.
			// An inner domain conversion in a nonvolatile base-type DEFAULT
			// is evaluated once with its prepared CHECK recipes below.
			if properties.Volatility > expr.Stable || added.Value.Type().HasDomainConstraints() {
				perRow = true
				continue
			}
			added.Value, err = planned.Eval(&recipe)
			if err != nil {
				return nil, false, AlterCookingError(err)
			}
		}
		if fills == nil {
			fills = make(map[int32]sqltype.Value, len(additions))
		}
		fills[added.Attribute] = added.Value
	}
	return fills, perRow, nil
}

// AddColumnCandidate is old with the ADD COLUMN of action, and the column's
// row-fill plan. captured is an already resolved column type (typed tables).
func AddColumnCandidate(
	h AlterHost,
	auth ddl.Authority,
	old *catalog.Relation,
	action parser.AlterTableAction,
	captured *sqltype.Usage,
) (*catalog.Relation, AddedColumn, error) {
	view := h.AccessView(auth)
	fail := func(err error) (*catalog.Relation, AddedColumn, error) { return nil, AddedColumn{}, err }
	column := action.Definition
	if column == nil {
		return fail(fmt.Errorf("stuntgres: missing ADD column declaration"))
	}
	if old.RelationKind != catalog.CompositeRelation && catalog.IsSystemColumn(column.Name) {
		return fail(sqlstate.New("42701", fmt.Sprintf(`column name "%s" conflicts with a system column name`, column.Name)))
	}
	if _, exists := old.Index[column.Name]; exists {
		message := fmt.Sprintf(`column "%s" of relation "%s" already exists`, column.Name, old.Name())
		if !action.IfNotExists {
			return fail(sqlstate.New("42701", message))
		}
		h.EmitNotice(session.LevelNotice, sqlstate.Error{Severity: "NOTICE", SeverityUnlocalized: "NOTICE", Code: "42701", Message: message + ", skipping"})
		return old, AddedColumn{}, nil
	}
	if old.ColumnMeta.HighWater >= 1600 {
		return fail(sqlstate.New("54011", "tables can have at most 1600 columns"))
	}
	if view.Catalog.Epoch() != h.LiveEpoch() {
		return fail(ids.ErrCatalogReplaced)
	}
	// SERIAL is declaration syntax: resolve the local copy as CREATE does and
	// keep column untouched so the declaration binder owns every diagnostic.
	typeName := column.TypeName
	if lowered := sequence.SerialTypeName(typeName); lowered != "" {
		typeName.Name = lowered
	}
	usage, err := resolveAlterColumnType(h, old, typeName, captured)
	if err != nil {
		return fail(err)
	}
	compositeTSVector := old.RelationKind == catalog.CompositeRelation && usage.Type.IsBuiltinTSVectorCompanion()
	if compositeTSVector {
		usage.Type = sqltype.LookupArray(usage.Type.ID(), usage.Type.Name(), usage.Type.Element())
	}
	if captured == nil {
		usage, err = h.ResolveColumnCollation(usage, column.Collation)
		if err != nil {
			return fail(err)
		}
	}
	if err := sqltype.CheckStoredColumn(column.Name, usage); err != nil {
		return fail(err)
	}
	if old.RelationKind == catalog.CompositeRelation &&
		(usage.Type.IsBuiltinGeometryCompanion() || usage.Type.IsBuiltinRefcursorCompanion()) {
		return fail(unsupportedCompositeAttributeType(typeName))
	}
	declaration, err := analyze.BindCreateColumnDeclaration(column, old.Name())
	if err != nil {
		return fail(err)
	}
	if declaration.Identity != nil {
		return fail(sqlstate.NewAt("0A000", "ADD COLUMN identity declarations are unsupported", declaration.Identity.Pos.Character))
	}
	attribute := old.ColumnMeta.HighWater + 1
	next := *old
	next.ColumnMeta.HighWater = attribute
	next.Columns = slices.Clone(old.Columns)
	next.Attributes = slices.Clone(old.Attributes)
	next.Index = maps.Clone(old.Index)
	next.ColumnMeta.Defaults = maps.Clone(old.ColumnMeta.Defaults)
	next.Constraints.NotNull = slices.Clone(old.Constraints.NotNull)
	next.Constraints.Check = slices.Clone(old.Constraints.Check)
	next.Index[column.Name] = len(next.Columns)
	definition := catalog.Column{
		Name:               column.Name,
		Usage:              usage,
		DeclaredDimensions: int16(len(typeName.ArrayBounds)),
		Nullable:           true,
		NullabilityKnown:   true,
		OriginTable:        uint32(old.Address().ObjectID),
		OriginAttribute:    int16(attribute),
	}
	next.Columns = append(next.Columns, definition)
	next.Attributes = append(next.Attributes, attribute)
	added := AddedColumn{Attribute: attribute, Column: column, Declaration: declaration}
	// The lookup-only composite member reaches private row-type validation
	// without constructing a typed NULL for a table row first.
	if !compositeTSVector {
		added.Value = sqltype.Null(usage.Type)
	}
	if declaration.Generation != nil {
		next.ColumnMeta.Generations = maps.Clone(old.ColumnMeta.Generations)
		kind := catalog.GenerationVirtual
		if declaration.Generation.Kind == parser.GenerationDefinitionKindStored {
			kind = catalog.GenerationStored
		}
		if next.ColumnMeta.Generations == nil {
			next.ColumnMeta.Generations = make(map[int32]catalog.ColumnGeneration)
		}
		// Reserve the kind before binding so self references use the same
		// generated-column restriction as CREATE and SET EXPRESSION.
		next.ColumnMeta.Generations[attribute] = catalog.ColumnGeneration{Kind: kind}
		generation, err := h.BindGeneration(auth, &next, len(next.Columns)-1, declaration.Generation.Expression)
		if err != nil {
			return fail(AlterCookingError(err))
		}
		next.ColumnMeta.Generations[attribute] = generation
	} else {
		node, origin := analyze.ColumnDefault(view.Catalog, &next, len(next.Columns)-1)
		added.Expression = node
		added.Dependencies, added.Consumer = origin.Definition.Dependencies, origin.Consumer
	}
	if declaration.DefaultExpr != nil {
		if err := BindAddedDefault(h, auth, old, &next, definition, attribute, declaration.DefaultExpr, &added); err != nil {
			return fail(err)
		}
	}
	if h.Input().TypeDiagnosticName == nil &&
		(sqltype.ContainsDomainConstraints(usage.Type) || added.Expression != nil && added.Expression.Properties().RuntimeDomainConversion) {
		if err := h.CaptureTypeDiagnosticName(auth); err != nil {
			return fail(err)
		}
	}
	if err := stored.RefreshGenerationChecks(&next, view.Catalog); err != nil {
		return fail(err)
	}
	return &next, added, nil
}

// BindAddedDefault binds the DEFAULT of one ADD COLUMN, persists its rendered
// definition in next, and installs the row-fill recipe on added.
func BindAddedDefault(
	h AlterHost,
	auth ddl.Authority,
	old, next *catalog.Relation,
	definition catalog.Column,
	attribute int32,
	raw parser.Expr,
	added *AddedColumn,
) error {
	view := h.AccessView(auth)
	node, err := h.BindDefault(auth, old, definition, raw)
	if err != nil {
		return AlterCookingError(err)
	}
	if stored.OmitColumnDefault(view.Catalog, node, definition.Usage) {
		return nil
	}
	persisted := catalog.ColumnDefault{Expression: node}
	if _, err := (stored.ScalarRenderer{
		Definition:             h.OperationDefinition(),
		ACLOutput:              regobj.ACLItemOutput{CatalogOwner: view.CatalogOwner, Roles: view.Roles},
		Dependencies:           &persisted.Dependencies,
		CommentSnapshot:        &persisted.CatalogSnapshot,
		CatalogAliasReferences: &persisted.CatalogAliasReferences,
	}).SQL(
		h.Context(),
		view.Catalog,
		node,
	); err != nil {
		return AlterCookingError(err)
	}
	if next.ColumnMeta.Defaults == nil {
		next.ColumnMeta.Defaults = make(map[int32]catalog.ColumnDefault)
	}
	next.ColumnMeta.Defaults[attribute] = persisted
	added.Expression = node
	added.Dependencies, added.Consumer = persisted.Dependencies, old
	return nil
}

func resolveAlterColumnType(h AlterHost, relation *catalog.Relation, declaration parser.TypeName, captured *sqltype.Usage) (sqltype.Usage, error) {
	composite := relation.RelationKind == catalog.CompositeRelation
	if captured != nil {
		if composite && (captured.Type.IsHstoreCompanion() ||
			captured.Type.IsBuiltinInt4RangeCompanion() ||
			declaration.Name == "_tsvector" && captured.Type.IsBuiltinTSVectorCompanion()) {
			return sqltype.Usage{}, unsupportedCompositeAttributeType(declaration)
		}
		return *captured, nil
	}
	if composite {
		return typedef.ResolveCompositeAttributeType(h, declaration)
	}
	return h.ResolveType(declaration)
}

func unsupportedCompositeAttributeType(declaration parser.TypeName) error {
	if declaration.Pos.Character > 0 {
		return sqlstate.NewAt("0A000", "unsupported column type", declaration.Pos.Character)
	}
	return sqlstate.New("0A000", "unsupported column type")
}
