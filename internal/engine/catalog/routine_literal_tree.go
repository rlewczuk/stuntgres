package catalog

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"stuntgres/internal/sqltype"
)

// RoutineLiteralDefaultFact is one declared literal default.
// It retains typed operands and the selected conversion, not a callable owner.
type RoutineLiteralDefaultFact struct {
	Value                sqltype.Value
	Target               sqltype.Usage
	Conversion           sqltype.CoercionPlan
	Literal, ReleaseTree *sqltype.NodeTreePayload
}

func captureRoutineLiteral(ctx context.Context, read Read, raw RoutineLiteral, targetID sqltype.ID) (RoutineLiteralDefaultFact, error) {
	var result RoutineLiteralDefaultFact
	sourceID := sqltype.ID(raw.SourceType)
	switch sourceID {
	case sqltype.Bool, sqltype.Int4, sqltype.Int8, sqltype.Float8, sqltype.Numeric, sqltype.Text, sqltype.JSONB, 1009:
	default:
		return result, fmt.Errorf("invalid routine default literal type")
	}
	source, sourceOK := read.LookupType(sourceID)
	target, targetOK := read.LookupType(targetID)
	if !sourceOK || !targetOK || !source.IsBuiltin() || !target.IsBuiltin() {
		return result, fmt.Errorf("missing builtin routine default type")
	}
	val := sqltype.Null(source)
	if raw.Null {
		if raw.Text != "" {
			return result, fmt.Errorf("malformed routine NULL default")
		}
	} else {
		var err error
		val, err = source.Input(ctx, raw.Text, -1)
		if err != nil {
			return result, err
		}
	}
	literal, err := sqltype.NewNodeTreeConst(ctx, source.Usage(), val)
	if err != nil {
		return result, err
	}
	result = RoutineLiteralDefaultFact{Value: val, Target: target.Usage(), Literal: literal, ReleaseTree: literal}
	if source == target {
		return result, nil
	}
	plan, err := sqltype.PlanCoercion(source.Usage(), target.Usage(), sqltype.Assignment)
	if err != nil {
		return RoutineLiteralDefaultFact{}, err
	}
	var routine uint32
	if plan.FunctionExpression() {
		for i := range sqltype.CastMetadataCount() {
			cast, _ := sqltype.CastMetadataAt(i)
			if cast.Source == sourceID && cast.Target == targetID && cast.Method == 'f' {
				routine = cast.Function
				break
			}
		}
	}
	root, err := plan.CaptureNodeTreeCoercion(ctx, literal, nil, routine, result.Target, 2)
	if err != nil {
		return RoutineLiteralDefaultFact{}, err
	}
	result.Conversion, result.ReleaseTree = plan, root
	return result, nil
}

// RoutineLiteralDefault types one declared literal default of the actual
// published definition. The immutable recipe is the authority; nothing is
// evaluated, and the declared routine is not invoked.
func (d *Procedure) RoutineLiteralDefault(ctx context.Context, read Read, inputSlot int) (RoutineLiteralDefaultFact, error) {
	if err := ctx.Err(); err != nil {
		return RoutineLiteralDefaultFact{}, err
	}
	if d.RoutineDefinition() != nil || d.LiteralDefaults == nil || read.Get(d.Address()) != d {
		return RoutineLiteralDefaultFact{}, fmt.Errorf("stuntgres: foreign routine literal default")
	}
	count := int(d.Installed.Defaults)
	if d.Builtin != nil {
		count = int(d.Builtin.Defaults)
	}
	formals := strings.Split(string(d.Signature), ",")
	first := len(formals) - count
	if count == 0 || first < 0 || d.LiteralDefaults.Len() != count || inputSlot < first || inputSlot >= len(formals) {
		return RoutineLiteralDefaultFact{}, fmt.Errorf("stuntgres: invalid routine literal default layout")
	}
	id, err := strconv.ParseUint(formals[inputSlot], 10, 32)
	if err != nil || id == 0 {
		return RoutineLiteralDefaultFact{}, fmt.Errorf("stuntgres: invalid default input signature")
	}
	fact, err := captureRoutineLiteral(ctx, read, d.LiteralDefaults.At(inputSlot-first), sqltype.ID(id))
	if err != nil {
		return RoutineLiteralDefaultFact{}, fmt.Errorf("stuntgres: routine %s default %d: %w", d.Name(), inputSlot+1, err)
	}
	return fact, nil
}
