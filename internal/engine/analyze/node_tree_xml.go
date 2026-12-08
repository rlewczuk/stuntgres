package analyze

import (
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqltype"
)

func releaseXML(op int64, name string, named, names, args *sqltype.NodeTreePayload, document, indent bool, usage sqltype.Usage) (*sqltype.NodeTreePayload, error) {
	label := sqltype.NodeTreeNullToken()
	if name != "" {
		label = sqltype.NodeTreeToken(name)
	}
	option := int64(1)
	if document {
		option = 0
	}
	return sqltype.NewNodeTreeNode(sqltype.NodeTreeXmlExpr, sqltype.NodeTreeInt(op), label,
		sqltype.NodeTreeChild(named), sqltype.NodeTreeChild(names), sqltype.NodeTreeChild(args), sqltype.NodeTreeInt(option),
		sqltype.NodeTreeBool(indent), sqltype.NodeTreeType(usage.Type), sqltype.NodeTreeInt(int64(usage.Typmod)), sqltype.NodeTreeLocation())
}

func (b *Binder) releaseXMLConstruct(raw parser.XMLConstructExpr, name string, names []string, children []expr.Expr, usage sqltype.Usage) (*sqltype.NodeTreePayload, error) {
	if !b.capturesReleaseScalar() {
		return nil, nil
	}
	namedRoots := make([]*sqltype.NodeTreePayload, len(names))
	namedLabels := make([]*sqltype.NodeTreePayload, len(names))
	var err error
	for i, label := range names {
		namedRoots[i], err = b.releaseUncontextualizedScalar(raw.Named[i].Expr, children[i])
		if err != nil || namedRoots[i] == nil {
			return nil, err
		}
		namedLabels[i], err = sqltype.NewNodeTreeString(label)
		if err != nil {
			return nil, err
		}
	}
	named, err := sqltype.NewNodeTreeList(namedRoots...)
	if err != nil {
		return nil, err
	}
	labels, err := sqltype.NewNodeTreeList(namedLabels...)
	if err != nil {
		return nil, err
	}
	var arguments *sqltype.NodeTreePayload
	if raw.Kind == parser.XMLRoot {
		xml := plan.ExpressionNodeTree(children[len(names)])
		if xml == nil {
			return nil, nil
		}
		var version *sqltype.NodeTreePayload
		if raw.Version == nil {
			text := b.Type(sqltype.Text)
			version, err = sqltype.NewNodeTreeConst(b.Ctx, text.Usage(), sqltype.Null(text))
			if err != nil {
				return nil, err
			}
		} else {
			version = plan.ExpressionNodeTree(children[len(children)-1])
			if version == nil {
				return nil, nil
			}
		}
		// XML standalone is YES=0, NO=1, NO VALUE=2, omitted=3.
		standalone, err := b.releaseInteger(sqltype.Int4, [...]int64{3, 2, 0, 1}[raw.Standalone])
		if err != nil {
			return nil, err
		}
		arguments, err = sqltype.NewNodeTreeList(xml, version, standalone)
		if err != nil {
			return nil, err
		}
	} else if raw.Kind == parser.XMLElement {
		roots := make([]*sqltype.NodeTreePayload, len(raw.Args))
		for i, operand := range raw.Args {
			roots[i], err = b.releaseUncontextualizedScalar(operand, children[len(names)+i])
			if err != nil || roots[i] == nil {
				return nil, err
			}
		}
		arguments, err = sqltype.NewNodeTreeList(roots...)
		if err != nil {
			return nil, err
		}
	} else {
		arguments, err = releaseArguments(children[len(names):]...)
		if err != nil || arguments == nil {
			return nil, err
		}
	}
	op := [...]int64{0, 1, 2, 4, 5}[raw.Kind]
	return releaseXML(op, name, named, labels, arguments, true, false, usage)
}
