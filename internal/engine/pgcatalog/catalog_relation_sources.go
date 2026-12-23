package pgcatalog

import (
	"sort"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/sqltype"
)

const DBRoleSettingOID ids.OID = 2964

func capturePGIndex(in Input) ([][]sqltype.Value, error) {
	ctx, view := in.Context, in.Catalog
	source := in.Source
	if err := in.validateTreeSource(2610); err != nil {
		return nil, err
	}
	if err := checkSourceColumns(in, 2610, "index"); err != nil {
		return nil, err
	}
	var relations []*catalog.Relation
	for _, relation := range view.Relations() {
		if relation.SQLIndex != nil {
			relations = append(relations, relation)
		}
	}
	sort.Slice(relations, func(i, j int) bool { return relations[i].Address().ObjectID < relations[j].Address().ObjectID })
	const indexColumns = 21
	rows := make([][]sqltype.Value, 0, len(relations))
	values := make([]sqltype.Value, len(relations)*indexColumns)
	var captureErr error

	oid := func(i int, n uint32) sqltype.Value {
		value, err := sqltype.OIDValue(source.Columns[i].Usage.Type, n)
		if err != nil && captureErr == nil {
			captureErr = err
		}
		return value
	}

	integer := func(i int, n int16) sqltype.Value {
		value, err := sqltype.Integer(source.Columns[i].Usage.Type, int64(n))
		if err != nil && captureErr == nil {
			captureErr = err
		}
		return value
	}
	boolean := func(i int, b bool) sqltype.Value { return sqltype.Boolean(source.Columns[i].Usage.Type, b) }
	for idx, relation := range relations {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		facts, err := in.Runtime.IndexMetadata(
			ctx,
			view,
			relation,
			[6]*sqltype.Descriptor{
				source.Columns[15].Usage.Type,
				source.Columns[16].Usage.Type,
				source.Columns[17].Usage.Type,
				source.Columns[18].Usage.Type,
				source.Columns[19].Usage.Type,
				source.Columns[20].Usage.Type,
			},
		)
		if err != nil {
			return nil, err
		}
		base := idx * indexColumns
		row := values[base : base+indexColumns : base+indexColumns]
		row[0], row[1] = oid(0, uint32(facts.IndexRelID)), oid(1, uint32(facts.IndRelID))
		row[2], row[3] = integer(2, facts.IndNatts), integer(3, facts.IndNKeyAtts)
		row[4], row[5] = boolean(4, facts.IndIsUnique), boolean(5, facts.IndNullsNotDistinct)
		row[6], row[7] = boolean(6, facts.IndIsPrimary), boolean(7, facts.IndIsExclusion)
		row[8], row[9] = boolean(8, facts.IndImmediate), boolean(9, facts.IndIsClustered)
		row[10], row[11] = boolean(10, facts.IndIsValid), boolean(11, facts.IndCheckXmin)
		row[12], row[13], row[14] = boolean(12, facts.IndIsReady), boolean(13, facts.IndIsLive), boolean(14, facts.IndIsReplIdent)
		row[15], row[16], row[17], row[18], row[19], row[20] = facts.IndKey, facts.IndCollation, facts.IndClass, facts.IndOption, facts.IndexExpressions, facts.Predicate
		rows = append(rows, row)
		if captureErr != nil {
			return nil, captureErr
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return rows, nil
}

func capturePGAttrdef(in Input) ([][]sqltype.Value, error) {
	if err := in.validateTreeSource(2604); err != nil {
		return nil, err
	}
	ctx, view := in.Context, in.Catalog
	source := in.Source
	var relations []*catalog.Relation
	for _, relation := range view.Relations() {
		relations = append(relations, relation)
	}
	sort.Slice(relations, func(i, j int) bool { return relations[i].Address().ObjectID < relations[j].Address().ObjectID })
	rows := make([][]sqltype.Value, 0, len(relations))
	var captureErr error
	integer := func(i int, n int64) sqltype.Value {
		value, err := sqltype.Integer(source.Columns[i].Usage.Type, n)
		if err != nil && captureErr == nil {
			captureErr = err
		}
		return value
	}
	oid := func(i int, n uint32) sqltype.Value {
		value, err := sqltype.OIDValue(source.Columns[i].Usage.Type, n)
		if err != nil && captureErr == nil {
			captureErr = err
		}
		return value
	}

	for _, relation := range relations {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		for attribute, definition := range relation.ColumnMeta.Defaults {
			tree, err := plan.CatalogTree(source.Columns[3].Usage.Type, definition.Expression)
			if err != nil {
				return nil, err
			}
			rows = append(rows, []sqltype.Value{oid(0, uint32(definition.OID)), oid(1, uint32(relation.Address().ObjectID)), integer(2, int64(attribute)), tree})
		}
		for attribute, definition := range relation.ColumnMeta.Generations {
			tree, err := plan.CatalogTree(source.Columns[3].Usage.Type, definition.Expression)
			if err != nil {
				return nil, err
			}
			rows = append(rows, []sqltype.Value{oid(0, uint32(definition.OID)), oid(1, uint32(relation.Address().ObjectID)), integer(2, int64(attribute)), tree})
		}
		if captureErr != nil {
			return nil, captureErr
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	sortRows(rows, 1, 2)
	return rows, nil
}

func capturePGClass(in Input) ([][]sqltype.Value, error) {
	if err := in.validateTreeSource(ClassOID); err != nil {
		return nil, err
	}
	ctx, view := in.Context, in.Catalog
	var relations []*catalog.Relation
	for _, relation := range view.Relations() {
		if in.Keep.Rejects(classOIDColumn, func() (sqltype.Value, error) {
			return sqltype.OIDValue(in.Source.Columns[classOIDColumn].Usage.Type, uint32(relation.Address().ObjectID))
		}) || in.Keep.Rejects(classNameColumn, func() (sqltype.Value, error) {
			return sqltype.String(in.Source.Columns[classNameColumn].Usage.Type, relation.Name()), nil
		}) || in.Keep.Rejects(classNamespaceColumn, func() (sqltype.Value, error) {
			return sqltype.OIDValue(in.Source.Columns[classNamespaceColumn].Usage.Type, uint32(relation.Namespace().ObjectID))
		}) || in.Keep.Rejects(classKindColumn, func() (sqltype.Value, error) {
			return sqltype.String(in.Source.Columns[classKindColumn].Usage.Type, ClassKind(view, relation)), nil
		}) {
			continue
		}
		relations = append(relations, relation)
	}
	if len(relations) == 0 {
		return nil, ctx.Err()
	}
	sort.Slice(relations, func(i, j int) bool { return relations[i].Address().ObjectID < relations[j].Address().ObjectID })
	// Derive FK-side metadata once for this capture, not once per catalog row.
	var foreignKeyTriggers map[ids.ObjectAddress]bool
	for fact := range catalog.ForeignKeyTriggerFacts(view) {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if foreignKeyTriggers == nil {
			foreignKeyTriggers = make(map[ids.ObjectAddress]bool)
		}
		foreignKeyTriggers[fact.Relation] = true
	}

	const classColumns = 34
	rows := make([][]sqltype.Value, len(relations))
	values := make([]sqltype.Value, len(relations)*classColumns)
	var aclCache classACLCache
	for i, relation := range relations {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		base := i * classColumns
		row := values[base : base+classColumns : base+classColumns]
		if err := fillClassRow(row, in, relation, relation.HasTriggers() || foreignKeyTriggers[relation.Address()], &aclCache); err != nil {
			return nil, err
		}
		rows[i] = row
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return rows, nil
}

func capturePGRewrite(in Input) ([][]sqltype.Value, error) {
	if err := in.validateTreeSource(2618); err != nil {
		return nil, err
	}
	ctx, view := in.Context, in.Catalog
	source := in.Source
	var relations []*catalog.Relation
	for _, relation := range view.Relations() {
		relations = append(relations, relation)
	}
	sort.Slice(relations, func(i, j int) bool { return relations[i].Address().ObjectID < relations[j].Address().ObjectID })
	rows := make([][]sqltype.Value, 0, len(relations))
	var captureErr error

	oid := func(i int, n uint32) sqltype.Value {
		value, err := sqltype.OIDValue(source.Columns[i].Usage.Type, n)
		if err != nil && captureErr == nil {
			captureErr = err
		}
		return value
	}
	text := func(i int, s string) sqltype.Value { return sqltype.String(source.Columns[i].Usage.Type, s) }
	boolean := func(i int, b bool) sqltype.Value { return sqltype.Boolean(source.Columns[i].Usage.Type, b) }
	for _, relation := range relations {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		appendFact := func(rule RewriteCatalogFact) error {
			rows = append(
				rows,
				[]sqltype.Value{
					oid(0, uint32(rule.OID)),
					text(1, rule.Name),
					oid(2, uint32(relation.Address().ObjectID)),
					text(3, rule.Event),
					text(4, rule.Mode.String()),
					boolean(5, rule.Instead),
					rule.Qual,
					rule.Action,
				},
			)
			return ctx.Err()
		}
		if relation.View == nil && relation.ReturnRuleOID() != 0 {
			fact, err := builtinRewriteFact(ctx, view, relation, source.Columns[6].Usage.Type)
			if err != nil {
				return nil, err
			}
			if err := appendFact(fact); err != nil {
				return nil, err
			}
		}
		if err := in.Runtime.VisitRewriteCatalog(ctx, view, relation, source.Columns[6].Usage.Type, appendFact); err != nil {
			return nil, err
		}
		if captureErr != nil {
			return nil, captureErr
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return rows, nil
}

func capturePGDBRoleSetting(in Input) ([][]sqltype.Value, error) {
	if err := in.Context.Err(); err != nil {
		return nil, err
	}
	rows := make([][]sqltype.Value, 0)
	if in.RoleSettings == nil {
		return rows, nil
	}
	for scope, config := range in.RoleSettings.Rows() {
		if err := in.Context.Err(); err != nil {
			return nil, err
		}
		database, err := sqltype.OIDValue(in.Source.Columns[0].Usage.Type, uint32(scope.Database))
		if err != nil {
			return nil, err
		}
		principal, err := sqltype.OIDValue(in.Source.Columns[1].Usage.Type, uint32(scope.Role.ID()))
		if err != nil {
			return nil, err
		}
		array, err := configArray(in.Source.Columns[2].Usage.Type, config)
		if err != nil {
			return nil, err
		}
		rows = append(rows, []sqltype.Value{database, principal, array})
	}
	if err := in.Context.Err(); err != nil {
		return nil, err
	}
	return rows, nil
}
