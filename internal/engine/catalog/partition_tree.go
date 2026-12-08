package catalog

import (
	"context"
	"fmt"

	"stuntgres/internal/parser"
	"stuntgres/internal/sqltype"
)

// CapturePartitionBoundTree freezes transformed membership and actual key usages.
// It does not bind or evaluate bound expressions. Callers publish only success.
func CapturePartitionBoundTree(ctx context.Context, bound *PartitionMembership, keys []PartitionKeyEntry) (*sqltype.NodeTreePayload, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if bound == nil || len(keys) == 0 {
		return nil, fmt.Errorf("stuntgres: missing partition bound metadata")
	}
	var strategy byte
	switch bound.Strategy {
	case parser.PartitionHash:
		strategy = 'h'
	case parser.PartitionList:
		strategy = 'l'
	case parser.PartitionRange:
		strategy = 'r'
	default:
		return nil, fmt.Errorf("stuntgres: invalid partition strategy metadata")
	}
	var list, lower, upper *sqltype.NodeTreePayload
	var err error
	if !bound.DefaultBound {
		switch bound.Strategy {
		case parser.PartitionHash:
			if bound.Modulus <= 0 || bound.Remainder < 0 || bound.Remainder >= bound.Modulus {
				return nil, fmt.Errorf("stuntgres: invalid hash bound metadata")
			}
		case parser.PartitionList:
			if len(keys) != 1 || len(bound.Values) == 0 {
				return nil, fmt.Errorf("stuntgres: invalid list bound metadata")
			}
			list, err = captureBoundDatums(ctx, bound.Values, keys, false)
		case parser.PartitionRange:
			if len(bound.Lower) != len(keys) || len(bound.Upper) != len(keys) {
				return nil, fmt.Errorf("stuntgres: invalid range bound metadata")
			}
			lower, err = captureBoundDatums(ctx, bound.Lower, keys, true)
			if err == nil {
				upper, err = captureBoundDatums(ctx, bound.Upper, keys, true)
			}
		}
	}
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return sqltype.NewNodeTreeNode(sqltype.NodeTreePartitionBoundSpec,
		sqltype.NodeTreeChar(strategy), sqltype.NodeTreeBool(bound.DefaultBound),
		sqltype.NodeTreeInt(int64(bound.Modulus)), sqltype.NodeTreeInt(int64(bound.Remainder)),
		sqltype.NodeTreeChild(list), sqltype.NodeTreeChild(lower), sqltype.NodeTreeChild(upper), sqltype.NodeTreeLocation())
}

func captureBoundDatums(ctx context.Context, datums []PartitionDatum, keys []PartitionKeyEntry, ranged bool) (*sqltype.NodeTreePayload, error) {
	nodes := make([]*sqltype.NodeTreePayload, len(datums))
	for i, datum := range datums {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if datum.Kind < -1 || datum.Kind > 1 || !ranged && datum.Kind != 0 {
			return nil, fmt.Errorf("stuntgres: invalid partition datum metadata")
		}
		var value *sqltype.NodeTreePayload
		var err error
		if datum.Kind == 0 {
			key := i
			if !ranged {
				key = 0
			}
			if !keys[key].Usage.Valid() || datum.Value.Type() != keys[key].Usage.Type {
				return nil, fmt.Errorf("stuntgres: foreign partition datum type")
			}
			value, err = sqltype.NewNodeTreeConst(ctx, keys[key].Usage, datum.Value)
			if err != nil {
				return nil, err
			}
		}
		if ranged {
			value, err = sqltype.NewNodeTreeNode(sqltype.NodeTreePartitionRangeDatum, sqltype.NodeTreeInt(int64(datum.Kind)), sqltype.NodeTreeChild(value), sqltype.NodeTreeLocation())
			if err != nil {
				return nil, err
			}
		}
		nodes[i] = value
	}
	return sqltype.NewNodeTreeList(nodes...)
}
