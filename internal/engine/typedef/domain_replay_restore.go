package typedef

import (
	"context"
	"fmt"

	"stuntgres/internal/engine/authorization"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqltype"
)

// DomainReplayEnv is what reconstructing a captured native replay cell needs:
// the statement context, the destination catalog, the evaluation input and
// output environments, and the scalar leaf. It is read-only during a walk.
//
// Scalar binds and evaluates the single target of a captured scalar
// "SELECT <expression>" for usage u. The engine implements it: it binds under
// Engine.mu and evaluates outside it, so RestoreDomainReplayNode and
// DomainReplayCells are called without Engine.mu. The walk has already
// checked the statement shape, and rejects a NULL or mistyped result itself.
type DomainReplayEnv struct {
	Context      context.Context
	Catalog      catalog.Read
	Roles        authorization.Read
	Input        sqltype.InputEnvironment
	Output       sqltype.OutputEnvironment
	ValidateType func(catalog.Read, catalog.Descriptor) error
	Scalar       func(raw parser.Expr, u sqltype.Usage) (sqltype.Value, error)
	// Predicate prepares a checked detached policy/rule display only.
	Predicate func(string, *catalog.Relation, string, parser.Expr, *sqltype.NodeTreePayload) (sqltype.StructuralTree, error)
	// StatisticsTree is populated only by the retained statistics adapter.
	// It confers no row-sidecar provenance.
	StatisticsTree func(sqltype.Usage, string) (sqltype.Value, error)
}

// DomainReplayProvenance is accumulated only after destination-owned
// reconstruction. Authentic domain NULLs and exact Seg cells admit distinct
// private replay shapes; constructor-only circles cannot authorize a sidecar.
type DomainReplayProvenance uint8

const DomainReplayDomainNull DomainReplayProvenance = 1
const DomainReplaySeg DomainReplayProvenance = 2
const domainReplayTimestampExact DomainReplayProvenance = 4
const DomainReplayExactTree DomainReplayProvenance = 8
const DomainReplayInline DomainReplayProvenance = 16

// RestoreDomainReplayNode rebuilds the value of n for usage u: domain and
// domain-NULL nodes against the domain's captured identity, NULL, array and
// composite shapes recursively, and scalar leaves through env.Scalar. It
// returns the provenance found below n.
func RestoreDomainReplayNode(env *DomainReplayEnv, u sqltype.Usage, n *DomainReplayNode) (sqltype.Value, DomainReplayProvenance, error) {
	bad := func() (sqltype.Value, DomainReplayProvenance, error) {
		return sqltype.Value{}, 0, fmt.Errorf("stuntgres: invalid native domain replay value")
	}
	if n == nil || !u.Valid() {
		return bad()
	}
	if err := env.Context.Err(); err != nil {
		return sqltype.Value{}, 0, err
	}
	if n.Inline != nil {
		payload := *n
		payload.Inline = nil
		value, provenance, err := RestoreDomainReplayNode(env, u, &payload)
		if err != nil {
			return sqltype.Value{}, 0, err
		}
		value, err = sqltype.RestoreInlineDatum(env.Context, value, *n.Inline)
		return value, provenance | DomainReplayInline, err
	}
	if n.Shape("domain_null") || n.Shape("domain") {
		identity, err := DomainReplayIdentity(env.Catalog, u.Type)
		if err != nil {
			return bad()
		}
		if len(*n.Type) != 2 || (*n.Type)[0] != identity[0] || (*n.Type)[1] != identity[1] {
			return bad()
		}
		if n.Kind == "domain_null" {
			// CHECK recipes may be replayed after data (including NOT VALID).
			// The authentic declared domain identity, not today's partial
			// constraint set, owns this already-domain NULL provenance.
			return sqltype.Null(u.Type), DomainReplayDomainNull, nil
		}
		base, count, err := RestoreDomainReplayNode(env, u.BaseUsage(), n.Base)
		if err != nil {
			return sqltype.Value{}, 0, err
		}
		if count&domainReplayTimestampExact != 0 {
			return bad()
		}
		if base.IsNull() {
			return bad()
		}
		coercion, err := sqltype.PlanCoercion(u.BaseUsage(), u, sqltype.Assignment)
		if err != nil {
			return sqltype.Value{}, 0, err
		}
		value, err := coercion.Apply(env.Context, base, env.Input, env.Output)
		return value, count, err
	}
	if n.Shape("null") {
		value := sqltype.Null(u.Type)
		if err := u.Type.CheckDomainInput(env.Context, value, env.Input); err != nil {
			return sqltype.Value{}, 0, err
		}
		return value, 0, nil
	}
	if u.Type.IsDomain() {
		return bad()
	}
	if n.Shape("timestamp_exact") {
		return restoreExactTimestamp(env, u, *n.Scalar)
	}
	if n.Shape("exact_tree") {
		return restoreDomainReplayTree(env, u, n.ExactTree)
	}
	if n.Shape("statistics_tree") {
		current, ok := env.Catalog.LookupType(sqltype.PgNodeTree)
		if !ok || current != u.Type || env.StatisticsTree == nil {
			return bad()
		}
		value, err := env.StatisticsTree(u, *n.StatisticsTree)
		if err != nil {
			return sqltype.Value{}, 0, err
		}
		if value.IsNull() || value.Type() != u.Type {
			return bad()
		}
		return value, 0, nil
	}
	if n.Shape("seg") {
		declared, ok := env.Catalog.Type(ids.ObjectAddress{ClassID: ids.TypeClassID, ObjectID: ids.OID(u.Type.ID())})
		if !ok || declared.SQLType != u.Type || !u.Type.IsSeg() {
			return bad()
		}
		installation, ok := catalog.OriginInstallation(declared)
		if !ok {
			return bad()
		}
		validator, ok := installation.Implementation.(catalog.ReplayTypeValidator)
		if !ok {
			return bad()
		}
		if err := validator.ValidateDomainReplayType(env.Catalog, declared); err != nil {
			return bad()
		}
		if env.ValidateType == nil {
			return bad()
		}
		if err := env.ValidateType(env.Catalog, declared); err != nil {
			return bad()
		}
		value, err := sqltype.SegValue(u.Type, *n.Seg)
		if err != nil {
			return bad()
		}
		return value, DomainReplaySeg, nil
	}
	if n.Shape("array") {
		if !u.Type.IsArray() {
			return bad()
		}
		element := u
		element.Type = u.Type.Element()
		elements := make([]sqltype.Value, len(*n.Elements))
		count := DomainReplayProvenance(0)
		for i := range elements {
			value, found, err := RestoreDomainReplayNode(env, element, &(*n.Elements)[i])
			if err != nil {
				return sqltype.Value{}, 0, err
			}
			if found&domainReplayTimestampExact != 0 {
				return bad()
			}
			elements[i] = value
			count |= found
		}
		dims := make([]sqltype.ArrayDimension, len(*n.Dimensions))
		for i, dimension := range *n.Dimensions {
			dims[i] = sqltype.ArrayDimension{Lower: dimension.Lower, Length: dimension.Length}
		}
		if len(dims) == 1 && dims[0] == (sqltype.ArrayDimension{Lower: 1, Length: 0}) && u.Type.ID() == sqltype.ACLItemArray && len(elements) == 0 {
			value, err := sqltype.EmptyACLArrayValue(u.Type)
			return value, count, err
		}
		value, err := sqltype.OwnedArrayValue(u.Type, dims, elements)
		return value, count, err
	}
	if n.Shape("composite") {
		if !u.Type.IsComposite() || len(*n.Members) != u.Type.CompositeLen() {
			return bad()
		}
		members := make([]sqltype.Value, len(*n.Members))
		count := DomainReplayProvenance(0)
		for i := range members {
			member := u.Type.CompositeMember(i)
			captured := (*n.Members)[i]
			if captured.Name != member.Name {
				return bad()
			}
			value, found, err := RestoreDomainReplayNode(env, member.Usage, captured.Value)
			if err != nil {
				return sqltype.Value{}, 0, err
			}
			if found&domainReplayTimestampExact != 0 {
				return bad()
			}
			members[i] = value
			count |= found
		}
		value, err := sqltype.OwnedCompositeValue(u.Type, members)
		return value, count, err
	}
	if !n.Shape("scalar") || env.Scalar == nil || u.Type.IsArray() || u.Type.IsComposite() || u.Type.ID() == sqltype.PgNodeTree || *n.Scalar == "" {
		return bad()
	}
	statements, err := parser.ParseWithOptions("SELECT "+*n.Scalar, parser.Options{Context: env.Context, StandardConformingStrings: true})
	if err != nil {
		return sqltype.Value{}, 0, err
	}
	if len(statements) != 1 {
		return bad()
	}
	selectStmt, ok := statements[0].(*parser.Select)
	if !ok || !domainReplayScalarSelect(selectStmt) {
		return bad()
	}
	value, err := env.Scalar(selectStmt.Targets[0], u)
	if err != nil {
		return sqltype.Value{}, 0, err
	}
	if value.IsNull() || value.Type() != u.Type {
		return bad()
	}
	return value, 0, nil
}

func domainReplayScalarSelect(s *parser.Select) bool {
	return len(s.Targets) == 1 && s.From == nil && s.Where == nil && s.Set == nil && len(s.With) == 0 && s.Into == nil &&
		s.Order == nil && s.Bounds == nil && s.GroupBy == nil && s.Having == nil && len(s.Windows) == 0 && len(s.Locking) == 0 && s.Distinct == nil
}

// DomainReplayLiteral is one admitted captured cell: the literal that
// replaces the emitted SQL item, typed by the destination column and placed
// at that item's source position.
type DomainReplayLiteral struct {
	expr.Info
	Value sqltype.Value
}

// DomainReplayCells admits the captured cells of a native replay INSERT s
// into relation, whose single VALUES row maps position i to column slot
// slots[i]. Each cell names a whole, non-generated column targeted exactly once.
// Domain-NULL and exact-tree provenance require an exact NULL placeholder.
// Seg provenance requires exact emitted canonical text; input-compatible Seg
// literals also bind independently.
func DomainReplayCells(
	env *DomainReplayEnv,
	s *parser.Insert,
	cells []DomainReplayCell,
	relation *catalog.Relation,
	slots []int,
) (map[int]DomainReplayLiteral, error) {
	if s == nil || relation == nil || len(s.Rows) != 1 || len(slots) != len(s.Rows[0]) || len(s.Targets) != 0 && len(s.Targets) != len(slots) {
		return nil, fmt.Errorf("stuntgres: invalid native replay target width")
	}
	admitted := make(map[int]DomainReplayLiteral, len(cells))
	for _, cell := range cells {
		slot, ok := relation.Index[cell.Column]
		if !ok {
			return nil, fmt.Errorf("stuntgres: unknown native replay column")
		}
		position := -1
		for i, mapped := range slots {
			if mapped == slot {
				if position != -1 {
					return nil, fmt.Errorf("stuntgres: duplicate native replay target")
				}
				position = i
			}
		}
		if position < 0 {
			return nil, fmt.Errorf("stuntgres: missing native replay column target")
		}
		if len(s.Targets) != 0 && len(s.Targets[position].Steps) != 0 {
			return nil, fmt.Errorf("stuntgres: native replay does not accept partial captured targets")
		}
		if _, duplicate := admitted[position]; duplicate {
			return nil, fmt.Errorf("stuntgres: duplicate native replay cell")
		}
		if _, generated := relation.ColumnMeta.Generations[relation.Attributes[slot]]; generated {
			return nil, fmt.Errorf("stuntgres: generated native replay cell")
		}
		raw, ok := s.Rows[0][position].(parser.LiteralExpr)
		seg := cell.Value.Shape("seg")
		timestamp := cell.Value.Shape("timestamp_exact")
		if !ok || !cell.Value.validShape(false) || !seg && !timestamp && raw.Value.Kind != parser.NullValue || (seg || timestamp) && raw.Value.Kind != parser.StringValue {
			return nil, fmt.Errorf("stuntgres: native replay requires its exact emitted literal")
		}
		usage := relation.Columns[slot].Usage
		value, count, err := RestoreDomainReplayNode(env, usage, cell.Value)
		if err != nil {
			return nil, err
		}
		if value.Type() != usage.Type ||
			!seg && !timestamp && (count&(DomainReplayDomainNull|DomainReplayExactTree|DomainReplayInline) == 0 || count&domainReplayTimestampExact != 0) ||
			seg && count != DomainReplaySeg ||
			timestamp && count != domainReplayTimestampExact {
			return nil, fmt.Errorf("stuntgres: native replay cell has no admitted provenance")
		}
		if timestamp {
			if raw.Value.Text != *cell.Value.Scalar {
				return nil, fmt.Errorf("stuntgres: mismatched canonical timestamp replay literal")
			}
		}
		if seg {
			exactText, err := usage.Type.OutputWithEnvironment(env.Context, value, env.Output)
			if err != nil {
				return nil, err
			}
			if raw.Value.Text != exactText {
				return nil, fmt.Errorf("stuntgres: mismatched canonical seg replay literal")
			}
			if cell.Value.Seg.Reinputtable() {
				ordinary, err := env.Scalar(raw, usage)
				if err != nil {
					return nil, err
				}
				if ordinary.Type() != usage.Type || ordinary.IsNull() {
					return nil, fmt.Errorf("stuntgres: invalid seg replay literal")
				}
				ordinaryText, err := usage.Type.OutputWithEnvironment(env.Context, ordinary, env.Output)
				if err != nil {
					return nil, err
				}
				if ordinaryText != exactText {
					return nil, fmt.Errorf("stuntgres: mismatched canonical seg replay literal")
				}
			}
		}
		admitted[position] = DomainReplayLiteral{Info: expr.Info{Usage: usage, Pos: raw.SourcePosition()}, Value: value}
	}
	return admitted, nil
}
