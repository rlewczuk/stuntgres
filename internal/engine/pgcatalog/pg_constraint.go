package pgcatalog

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqltype"
)

var ConstraintTypeIDs = [28]sqltype.ID{
	sqltype.Oid, sqltype.Name, sqltype.Oid, sqltype.Char,
	sqltype.Bool, sqltype.Bool, sqltype.Bool, sqltype.Bool,
	sqltype.Oid, sqltype.Oid, sqltype.Oid, sqltype.Oid, sqltype.Oid,
	sqltype.Char, sqltype.Char, sqltype.Char, sqltype.Bool, sqltype.Int2,
	sqltype.Bool, sqltype.Bool, 1005, 1005, 1028, 1028, 1028, 1005, 1028, sqltype.PgNodeTree,
}

// Each capture projects the caller's immutable owner generation, including its
// transaction overlay. There is no independently mutable constraint registry.
func capturePGConstraint(in Input) ([][]sqltype.Value, error) {
	ctx := in.Context
	view := in.Catalog
	source := in.Source
	if err := in.validateTreeSource(2606); err != nil {
		return nil, err
	}
	var types [28]*sqltype.Descriptor
	for i := range types {
		types[i] = source.Columns[i].Usage.Type
	}
	count, err := pgConstraintRowCount(ctx, view)
	if err != nil {
		return nil, err
	}
	rows := make([][]sqltype.Value, count)
	values := make([]sqltype.Value, count*len(types))
	builder := pgConstraintBuilder{types: types}
	at := 0
	for _, descriptor := range view.Descriptors() {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if domain, ok := descriptor.(*catalog.Type); ok {
			if nn := domain.DomainNotNull; nn != nil {
				row := builder.allocateRow(rows, values, at)
				at++
				builder.initialize(row, domain.Namespace().ObjectID, 0, nn.OID, nn.Name, "n")
				builder.oid(row, 9, domain.Address().ObjectID)
				if builder.err != nil {
					return nil, builder.err
				}
			}
			for _, check := range domain.DomainChecks {
				row := builder.allocateRow(rows, values, at)
				at++
				builder.initialize(row, domain.ObjectNamespace.ObjectID, 0, check.OID, check.Name, "c")
				builder.oid(row, 9, domain.Address().ObjectID)
				builder.boolean(row, 7, !check.NotValid)
				var err error
				row[27], err = plan.CatalogTree(types[27], check.Expression)
				if err != nil {
					return nil, err
				}
				if builder.err != nil {
					return nil, builder.err
				}
			}
			continue
		}
		table, ok := descriptor.(*catalog.Relation)
		if !ok {
			continue
		}
		next := func(id ids.OID, name, kind string) ([]sqltype.Value, error) {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			if id == 0 || table.Address().ClassID != ids.RelationClassID || table.Address().ObjectID == 0 {
				return nil, fmt.Errorf("stuntgres: invalid constraint owner identity")
			}
			row := builder.allocateRow(rows, values, at)
			at++
			builder.initialize(row, table.Namespace().ObjectID, table.Address().ObjectID, id, name, kind)
			return row, builder.err
		}
		if err := table.VisitTriggers(func(t catalog.TriggerFact) error {
			c := t.Constraint
			if c.OID == 0 {
				return nil
			}
			row, err := next(c.OID, c.Name, "t")
			if err != nil {
				return err
			}
			builder.boolean(row, 4, c.Deferrable)
			builder.boolean(row, 5, c.InitiallyDeferred)
			builder.boolean(row, 18, true)
			return builder.err
		}); err != nil {
			return nil, err
		}
		for _, c := range table.Constraints.NotNull {
			row, err := next(c.OID, c.Name, "n")
			if err != nil {
				return nil, err
			}
			local, count := NonuniqueConstraintProvenance(view, table, c.Name, c.Attribute, false)
			builder.boolean(row, 7, !c.NotValid)
			builder.boolean(row, 16, local)
			builder.integer(row, 17, count)
			builder.boolean(row, 18, c.NoInherit)
			builder.keys(row, 20, []int32{c.Attribute})
		}
		for _, c := range table.Constraints.Check {
			row, err := next(c.OID, c.Name, "c")
			if err != nil {
				return nil, err
			}
			local, count := NonuniqueConstraintProvenance(view, table, c.Name, 0, true)
			builder.boolean(row, 6, !c.NotEnforced)
			builder.boolean(row, 7, !c.NotValid)
			builder.boolean(row, 16, local)
			builder.integer(row, 17, count)
			builder.boolean(row, 18, c.NoInherit)
			builder.checkKeys(ctx, in.Runtime, row, table, c.Expression)
			row[27], err = plan.CatalogTree(types[27], c.Expression)
			if err != nil {
				return nil, err
			}
		}
		for _, c := range table.Constraints.Unique {
			kind := "u"
			if c.Primary {
				kind = "p"
			}
			row, err := next(c.OID, c.Name, kind)
			if err != nil {
				return nil, err
			}
			if err := builder.uniqueFields(view, row, c); err != nil {
				return nil, err
			}
		}
		for _, c := range table.Constraints.ForeignKeys {
			row, err := next(c.OID, c.Name, "f")
			if err != nil {
				return nil, err
			}
			if err := builder.foreignKeyFields(ctx, in.Runtime, view, row, table, c); err != nil {
				return nil, err
			}
		}
		for _, c := range table.Constraints.Exclusion {
			row, err := next(c.OID, c.Name, "x")
			if err != nil {
				return nil, err
			}
			if err := builder.exclusionFields(ctx, in.Runtime, view, row, table, c); err != nil {
				return nil, err
			}
		}
		if builder.err != nil {
			return nil, builder.err
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return rows, nil
}

func pgConstraintRowCount(ctx context.Context, view catalog.Read) (int, error) {
	count := 0
	for _, descriptor := range view.Descriptors() {
		if err := ctx.Err(); err != nil {
			return 0, err
		}
		if table, ok := descriptor.(*catalog.Relation); ok {
			count += len(table.Constraints.NotNull) + len(table.Constraints.Check) + len(table.Constraints.Unique) + len(table.Constraints.ForeignKeys) + len(
				table.Constraints.Exclusion,
			)
			if table.Triggers != nil {
				for i := range table.Triggers.Len() {
					if table.Triggers.ConstraintOID(i) != 0 {
						count++
					}
				}
			}
		}
		if domain, ok := descriptor.(*catalog.Type); ok {
			count += len(domain.DomainChecks)
			if domain.DomainNotNull != nil {
				count++
			}
		}
	}
	return count, nil
}

type pgConstraintBuilder struct {
	types [28]*sqltype.Descriptor
	err   error
}

func (b *pgConstraintBuilder) allocateRow(rows [][]sqltype.Value, values []sqltype.Value, at int) []sqltype.Value {
	width := len(b.types)
	row := values[at*width : (at+1)*width : (at+1)*width]
	rows[at] = row
	return row
}

func (b *pgConstraintBuilder) initialize(row []sqltype.Value, namespace, relation, id ids.OID, name, kind string) {
	for i, typ := range b.types {
		switch ConstraintTypeIDs[i] {
		case sqltype.Oid:
			b.oid(row, i, 0)
		case sqltype.Bool:
			b.boolean(row, i, false)
		case sqltype.Int2:
			b.integer(row, i, 0)
		case sqltype.Char:
			row[i] = sqltype.String(typ, " ")
		default:
			row[i] = sqltype.Null(typ)
		}
	}
	b.oid(row, 0, id)
	row[1] = sqltype.String(b.types[1], name)
	b.oid(row, 2, namespace)
	row[3] = sqltype.String(b.types[3], kind)
	b.boolean(row, 6, true)
	b.boolean(row, 7, true)
	b.oid(row, 8, relation)
	b.boolean(row, 16, true)
}
func (b *pgConstraintBuilder) oid(row []sqltype.Value, i int, id ids.OID) {
	value, err := sqltype.OIDValue(b.types[i], uint32(id))
	row[i] = value
	if b.err == nil {
		b.err = err
	}
}
func (b *pgConstraintBuilder) integer(row []sqltype.Value, i int, n int64) {
	value, err := sqltype.Integer(b.types[i], n)
	row[i] = value
	if b.err == nil {
		b.err = err
	}
}
func (b *pgConstraintBuilder) boolean(row []sqltype.Value, i int, value bool) {
	row[i] = sqltype.Boolean(b.types[i], value)
}
func (b *pgConstraintBuilder) vector(row []sqltype.Value, i int, values []sqltype.Value) {
	if len(values) == 0 {
		return
	}
	value, err := sqltype.OwnedArrayValue(b.types[i], []sqltype.ArrayDimension{{Lower: 1, Length: int32(len(values))}}, values)
	row[i] = value
	if b.err == nil {
		b.err = err
	}
}
func (b *pgConstraintBuilder) keys(row []sqltype.Value, i int, attributes []int32) {
	if len(attributes) == 0 {
		return
	}
	values := make([]sqltype.Value, len(attributes))
	for at, attribute := range attributes {
		value, err := sqltype.Integer(b.types[i].Element(), int64(attribute))
		values[at] = value
		if b.err == nil {
			b.err = err
		}
	}
	b.vector(row, i, values)
}
func (b *pgConstraintBuilder) checkKeys(ctx context.Context, runtime Runtime, row []sqltype.Value, table *catalog.Relation, expression expr.Expr) {
	var values []sqltype.Value
	if b.err != nil {
		b.vector(row, 20, values)
		return
	}
	err := runtime.VisitCheckAttributes(ctx, table, expression, func(attribute int32) error {
		for _, value := range values {
			n, _ := value.Integer()
			if n == int64(attribute) {
				return nil
			}
		}
		value, err := sqltype.Integer(b.types[20].Element(), int64(attribute))
		values = append(values, value)
		return err
	})
	if b.err == nil {
		b.err = err
	}
	b.vector(row, 20, values)
}

func (b *pgConstraintBuilder) uniqueFields(view catalog.Read, row []sqltype.Value, c catalog.UniqueConstraint) error {
	b.boolean(row, 4, c.Deferrable)
	b.boolean(row, 5, c.InitiallyDeferred)
	b.oid(row, 10, c.Index.ObjectID)
	b.oid(row, 11, c.Parent)
	b.boolean(row, 16, c.IsLocal)
	b.boolean(row, 18, c.Parent == 0)
	b.boolean(row, 19, c.WithoutOverlaps)
	if c.Parent != 0 {
		b.integer(row, 17, 1)
	}
	b.keys(row, 20, c.Attributes)
	if !c.WithoutOverlaps {
		return nil
	}
	operators := make([]sqltype.Value, len(c.Operators))
	for i, op := range c.Operators {
		value, err := b.operatorValue(view, op)
		if err != nil {
			return err
		}
		operators[i] = value
	}
	b.vector(row, 26, operators)
	return nil
}

func (b *pgConstraintBuilder) foreignKeyFields(ctx context.Context, runtime Runtime, view catalog.Read, row []sqltype.Value, table *catalog.Relation, f catalog.ForeignKeyConstraint) error {
	b.boolean(row, 4, f.Deferrable)
	b.boolean(row, 5, f.InitiallyDeferred)
	b.boolean(row, 6, !f.NotEnforced)
	b.boolean(row, 7, !f.NotValid)
	b.boolean(row, 16, f.ParentOID == 0)
	b.boolean(row, 18, f.ParentOID == 0 && table.Partition == nil)
	b.boolean(row, 19, f.Period)
	if f.ParentOID != 0 {
		b.integer(row, 17, 1)
	}
	b.oid(row, 10, f.Index.ObjectID)
	b.oid(row, 11, f.ParentOID)
	b.oid(row, 12, f.Target.ObjectID)
	var err error
	row[13], err = constraintAction(b.types[13], f.UpdateAction)
	if err != nil {
		return err
	}
	row[14], err = constraintAction(b.types[14], f.DeleteAction)
	if err != nil {
		return err
	}
	match := "s"
	if f.Full {
		match = "f"
	}
	row[15] = sqltype.String(b.types[15], match)
	b.keys(row, 20, f.Attributes)
	b.keys(row, 21, f.Referenced)
	b.keys(row, 25, f.DeleteAttributes)
	return b.foreignOperators(ctx, runtime, view, row, table, f)
}

func (b *pgConstraintBuilder) exclusionFields(ctx context.Context, runtime Runtime, view catalog.Read, row []sqltype.Value, table *catalog.Relation, c catalog.ExclusionConstraint) error {
	b.oid(row, 10, c.Index.ObjectID)
	b.boolean(row, 4, c.Deferrable)
	b.boolean(row, 5, c.InitiallyDeferred)
	b.oid(row, 11, c.Parent)
	b.boolean(row, 16, c.IsLocal)
	if c.Parent != 0 {
		b.integer(row, 17, 1)
	}
	b.boolean(row, 18, c.NoInherit)
	index, ok := view.Relation(c.Index)
	if !ok || index.SQLIndex == nil || len(index.SQLIndex.Keys) != len(c.Operators) {
		return fmt.Errorf("stuntgres: missing exclusion metadata provider")
	}
	keys := make([]sqltype.Value, len(c.Operators))
	operators := make([]sqltype.Value, len(c.Operators))
	for i, key := range index.SQLIndex.Keys {
		if err := ctx.Err(); err != nil {
			return err
		}
		attribute, _, err := runtime.IndexKey(table, key)
		if err != nil {
			return err
		}
		keys[i], err = sqltype.Integer(b.types[20].Element(), int64(attribute))
		if err != nil {
			return err
		}
		operators[i], err = b.operatorValue(view, c.Operators[i])
		if err != nil {
			return err
		}
	}
	b.vector(row, 20, keys)
	b.vector(row, 26, operators)
	return nil
}

func (b *pgConstraintBuilder) operatorValue(view catalog.Read, op sqltype.ExclusionOperator) (sqltype.Value, error) {
	inputs, err := op.OperatorInputs()
	if err != nil {
		return sqltype.Value{}, err
	}
	id, err := ConstraintOperator(view, op.Name, inputs[0], inputs[1])
	if err != nil {
		return sqltype.Value{}, err
	}
	return sqltype.OIDValue(b.types[26].Element(), uint32(id))
}

func constraintAction(typ *sqltype.Descriptor, action parser.ForeignKeyAction) (sqltype.Value, error) {
	var code string
	switch action {
	case parser.ForeignKeyNoAction:
		code = "a"
	case parser.ForeignKeyRestrict:
		code = "r"
	case parser.ForeignKeyCascade:
		code = "c"
	case parser.ForeignKeySetNull:
		code = "n"
	case parser.ForeignKeySetDefault:
		code = "d"
	default:
		return sqltype.Value{}, fmt.Errorf("stuntgres: invalid foreign-key action metadata")
	}
	return sqltype.String(typ, code), nil
}

func ConstraintOperator(catalog catalog.Read, name string, left, right sqltype.ID) (ids.OID, error) {
	for _, operand := range []*sqltype.ID{&left, &right} {
		typ, ok := catalog.LookupType(*operand)
		if !ok {
			return 0, fmt.Errorf("stuntgres: missing constraint operator input")
		}
		if typ.IsEnum() {
			*operand = sqltype.AnyEnum
		}
	}
	namespace := ids.ObjectAddress{ClassID: ids.NamespaceClassID, ObjectID: ids.PGCatalogNamespaceOID}
	signature := strconv.FormatUint(uint64(left), 10) + "," + strconv.FormatUint(uint64(right), 10)
	address, ok := catalog.LookupName(ids.NameKey{ClassID: ids.OperatorClassID, Namespace: namespace, Name: name, Signature: signature})
	if !ok || address.ObjectID == 0 {
		return 0, fmt.Errorf("stuntgres: missing constraint operator identity")
	}
	op, ok := catalog.Operator(address)
	if !ok || op.Left != ids.OID(left) || op.Right != ids.OID(right) {
		return 0, fmt.Errorf("stuntgres: invalid constraint operator identity")
	}
	return address.ObjectID, nil
}

func (b *pgConstraintBuilder) foreignOperators(
	ctx context.Context,
	runtime Runtime,
	catalog catalog.Read,
	row []sqltype.Value,
	child *catalog.Relation,
	f catalog.ForeignKeyConstraint,
) error {
	if len(f.Attributes) == 0 || len(f.Attributes) != len(f.Referenced) {
		return fmt.Errorf("stuntgres: invalid foreign-key metadata keys")
	}
	parent, ok := catalog.Relation(f.Target)
	if !ok {
		return fmt.Errorf("stuntgres: missing foreign-key parent metadata")
	}
	index, ok := catalog.Relation(f.Index)
	if !ok || index.SQLIndex == nil {
		return fmt.Errorf("stuntgres: missing foreign-key index metadata")
	}
	comparisons, err := runtime.ForeignKeyComparisons(catalog, child, parent, index, f)
	if err != nil {
		return err
	}
	var operators [3][]sqltype.Value
	for i := range operators {
		operators[i] = make([]sqltype.Value, len(f.Attributes))
	}
	for i, attribute := range f.Attributes {
		if err := ctx.Err(); err != nil {
			return err
		}
		childSlot, parentSlot := slices.Index(child.Attributes, attribute), slices.Index(parent.Attributes, f.Referenced[i])
		matched := -1
		for at, comparison := range comparisons {
			if comparison.Child == childSlot && comparison.Parent == parentSlot {
				if matched != -1 {
					return fmt.Errorf("stuntgres: ambiguous foreign-key operator metadata")
				}
				matched = at
			}
		}
		if matched < 0 {
			return fmt.Errorf("stuntgres: missing foreign-key operator metadata")
		}
		inputs, err := comparisons[matched].Comparison.EqualityInputs()
		if err != nil {
			return err
		}
		opName := "="
		if f.Period && i == len(f.Attributes)-1 {
			opName = "&&"
		}
		for triple, pair := range inputs {
			id, err := ConstraintOperator(catalog, opName, pair[0], pair[1])
			if err != nil {
				return err
			}
			operators[triple][i], err = sqltype.OIDValue(b.types[22+triple].Element(), uint32(id))
			if err != nil {
				return err
			}
		}
	}
	for i, values := range operators {
		b.vector(row, 22+i, values)
	}
	return b.err
}

func NonuniqueConstraintProvenance(catalog catalog.Read, table *catalog.Relation, name string, attribute int32, check bool) (bool, int64) {
	if graph := table.Inheritance; graph != nil {
		provenance, exists := graph.NotNull[attribute]
		if check {
			provenance, exists = graph.Checks[name]
		}
		if exists {
			return provenance.Local, int64(provenance.Count())
		}
	}
	if check {
		for _, constraint := range table.Constraints.Check {
			if constraint.Name == name && constraint.PartitionOrigin != nil {
				return constraint.PartitionOrigin.Local, int64(constraint.PartitionOrigin.Count())
			}
		}
	} else {
		for _, constraint := range table.Constraints.NotNull {
			if constraint.Attribute == attribute && constraint.PartitionOrigin != nil {
				return constraint.PartitionOrigin.Local, int64(constraint.PartitionOrigin.Count())
			}
		}
	}
	return true, 0
}
