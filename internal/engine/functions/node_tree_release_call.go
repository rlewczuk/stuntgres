package functions

import (
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/sqltype"
)

func releaseRoot(node expr.Expr) *sqltype.NodeTreePayload {
	if carrier, ok := node.(interface {
		PostgresNodeTree() *sqltype.NodeTreePayload
	}); ok {
		return carrier.PostgresNodeTree()
	}
	return nil
}

func releaseCall(info expr.Info, format int64, inputCollation uint32, operands ...expr.Expr) (*sqltype.NodeTreePayload, error) {
	if info.RoutineReference == nil {
		return nil, nil
	}
	roots := make([]*sqltype.NodeTreePayload, len(operands))
	for i, operand := range operands {
		roots[i] = releaseRoot(operand)
		if roots[i] == nil {
			return nil, nil
		}
	}
	list, err := sqltype.NewNodeTreeList(roots...)
	if err != nil {
		return nil, err
	}
	return sqltype.NewNodeTreeNode(sqltype.NodeTreeFuncExpr, sqltype.NodeTreeUint(uint64(info.RoutineReference.RoutineOID())),
		sqltype.NodeTreeType(info.Usage.Type), sqltype.NodeTreeBool(false), sqltype.NodeTreeBool(false), sqltype.NodeTreeInt(format),
		sqltype.NodeTreeUint(uint64(info.Usage.Collation.ID)), sqltype.NodeTreeUint(uint64(inputCollation)),
		sqltype.NodeTreeChild(list), sqltype.NodeTreeLocation())
}
