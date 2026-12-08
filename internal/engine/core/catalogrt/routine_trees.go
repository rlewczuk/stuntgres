package catalogrt

import (
	"context"
	"fmt"
	"strings"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/extension"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/engine/routine"
	"stuntgres/internal/sqltype"
)

// RoutineTrees captures immutable declaration owners only. This capability does
// not authorize disclosure, compile a program, evaluate defaults or open a body.
func (r Runtime) RoutineTrees(
	ctx context.Context,
	capture catalog.Read,
	d *catalog.Procedure,
	typ *sqltype.Descriptor,
) (defaults, body sqltype.Value, err error) {
	if err = ctx.Err(); err != nil {
		return sqltype.Value{}, sqltype.Value{}, err
	}
	if capture.CatalogOwner() == nil || capture.State() == nil || r.catalogOwner() != nil && capture.CatalogOwner() != r.catalogOwner() ||
		d == nil || capture.Get(d.Address()) != d {
		return sqltype.Value{}, sqltype.Value{}, ids.ErrCatalogReplaced
	}
	if captured, ok := capture.LookupType(sqltype.PgNodeTree); !ok || captured != typ {
		return sqltype.Value{}, sqltype.Value{}, fmt.Errorf("stuntgres: foreign routine tree descriptor")
	}
	defaults, body = sqltype.Null(typ), sqltype.Null(typ)
	count := int(d.Installed.Defaults)
	if d.Builtin != nil {
		count = int(d.Builtin.Defaults)
	}
	if d.RoutineDefinition() != nil {
		count = d.RoutineDefinition().DefaultCount()
	}
	if count != 0 {
		if err = validateRoutineDefaultOwner(capture, d); err != nil {
			return sqltype.Value{}, sqltype.Value{}, err
		}
		inputs := 0
		if d.Signature != "" {
			inputs = strings.Count(string(d.Signature), ",") + 1
		}
		if count > inputs {
			return sqltype.Value{}, sqltype.Value{}, fmt.Errorf("stuntgres: invalid routine default count")
		}
		nodes := make([]expr.Expr, count)
		for i := range nodes {
			nodes[i], err = r.routineDefaultNode(ctx, capture, d, inputs-count+i)
			if err != nil {
				return sqltype.Value{}, sqltype.Value{}, err
			}
		}
		defaults, err = plan.CatalogExpressionList(typ, nodes)
		if err != nil {
			return sqltype.Value{}, sqltype.Value{}, err
		}
	}
	if d.SQL != nil && d.SQL.Standard {
		if d.SQLBody == nil || d.DeclarationBody != nil {
			return sqltype.Value{}, sqltype.Value{}, fmt.Errorf("stuntgres: missing checked routine body")
		}
		if err = d.SQLBody.ValidateDefinition(d); err != nil {
			return sqltype.Value{}, sqltype.Value{}, err
		}
		if err = d.SQLBody.ValidateMetadata(capture); err != nil {
			return sqltype.Value{}, sqltype.Value{}, err
		}
		body, err = sqltype.Tree(typ, d.SQLBody)
	} else if d.DeclarationBody != nil {
		if d.RoutineDefinition() != nil {
			return sqltype.Value{}, sqltype.Value{}, fmt.Errorf("stuntgres: invalid quoted routine body authority")
		}
		if d.Builtin != nil {
			err = routine.ValidateBuiltinDeclarationBody(d)
		} else {
			_, err = extension.ProcedureSymbol(capture, d)
		}
		if err != nil {
			return sqltype.Value{}, sqltype.Value{}, err
		}
		body, err = sqltype.Tree(typ, d.DeclarationBody)
	}
	if err != nil {
		return sqltype.Value{}, sqltype.Value{}, err
	}
	if err = ctx.Err(); err != nil {
		return sqltype.Value{}, sqltype.Value{}, err
	}
	return defaults, body, nil
}
