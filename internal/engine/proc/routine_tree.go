package proc

import (
	"context"
	"fmt"
	"strings"
	"sync"

	"stuntgres/internal/parser"
	"stuntgres/internal/sqltype"
)

// routineDeclarationBody privately owns parsed release declaration syntax. It is
// deliberately not a RoutineProgram: parsing grants no execution or dependency
// authority, and catalog reads never bind or prepare these statements.
type routineDeclarationBody struct {
	statements []parser.Statement
	recipe     DeclarationRecipe
	callParts  []int // Immutable parsed-expression preorder, not lexical part order.
	canonical  *routineDeclarationBody
	// capture builds the payload on first use. It is pure and runs at most once.
	capture func() (*sqltype.NodeTreePayload, error)
}

func NewRoutineDeclarationBody(recipe DeclarationRecipe) (sqltype.StructuralTree, error) {
	source := recipe.source()
	if recipe.Source != "" {
		source = recipe.Source
	}
	statements, err := parser.ParseRoutineDeclarationBody(source)
	if err != nil {
		return nil, err
	}
	if len(statements) != 1 || len(recipe.Parts) == 0 {
		return nil, fmt.Errorf("stuntgres: invalid routine declaration recipe")
	}
	recipe.Parts = append([]DeclarationPart(nil), recipe.Parts...)
	calls, err := declarationCallOrder(statements, recipe)
	if err != nil {
		return nil, err
	}
	return &routineDeclarationBody{statements: statements, recipe: recipe, callParts: calls}, nil
}

// declarationParts exposes immutable values without copying the retained list
// or leaking mutable parser syntax.
type declarationParts struct{ body *routineDeclarationBody }

func (p declarationParts) Return() bool             { return p.body.recipe.Return }
func (p declarationParts) Len() int                 { return len(p.body.recipe.Parts) }
func (p declarationParts) At(i int) DeclarationPart { return p.body.recipe.Parts[i] }
func (p declarationParts) CallCount() int           { return len(p.body.callParts) }
func (p declarationParts) CallPart(ordinal int) (int, DeclarationPart) {
	index := p.body.callParts[ordinal]
	return index, p.body.recipe.Parts[index]
}

func RoutineDeclarationRecipe(tree sqltype.StructuralTree) (declarationParts, bool) {
	body, ok := tree.(*routineDeclarationBody)
	return declarationParts{body: body}, ok && body != nil
}

// CaptureRoutineDeclaration attaches a checked payload to a genuine private
// canonical declaration. Parsed syntax is immutable and shared.
func CaptureRoutineDeclaration(ctx context.Context, canonical sqltype.StructuralTree, payload *sqltype.NodeTreePayload) (sqltype.StructuralTree, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if payload == nil {
		return nil, fmt.Errorf("stuntgres: invalid canonical declaration capture")
	}
	return DeferRoutineDeclaration(canonical, func() (*sqltype.NodeTreePayload, error) { return payload, nil })
}

// DeferRoutineDeclaration is CaptureRoutineDeclaration for a payload that is
// built when it is first read. build reads only immutable producer facts.
func DeferRoutineDeclaration(canonical sqltype.StructuralTree, build func() (*sqltype.NodeTreePayload, error)) (sqltype.StructuralTree, error) {
	body, ok := canonical.(*routineDeclarationBody)
	if !ok || body == nil || body.canonical != nil || build == nil {
		return nil, fmt.Errorf("stuntgres: invalid canonical declaration capture")
	}
	return &routineDeclarationBody{statements: body.statements, recipe: body.recipe, callParts: body.callParts, canonical: body, capture: sync.OnceValues(build)}, nil
}

// IsRoutineDeclarationCapture checks private canonical association, not equal
// SQL text or an arbitrary carrier's claimed shape.
func IsRoutineDeclarationCapture(tree, canonical sqltype.StructuralTree) bool {
	body, ok := tree.(*routineDeclarationBody)
	source, valid := canonical.(*routineDeclarationBody)
	return ok && valid && body != nil && source != nil && body.canonical == source && body.capture != nil
}

// SameRoutineDeclarationBody compares declaration identity. Two captures of one
// private canonical declaration are the same declaration in every installation;
// their retained payloads belong to their own catalog owners.
func SameRoutineDeclarationBody(current, captured sqltype.StructuralTree) bool {
	if current == captured {
		return true
	}
	body, ok := current.(*routineDeclarationBody)
	return ok && body != nil && body.canonical != nil && IsRoutineDeclarationCapture(current, body.canonical) && IsRoutineDeclarationCapture(captured, body.canonical)
}

func (b *routineDeclarationBody) PostgresNodeTree() *sqltype.NodeTreePayload {
	payload, _ := b.payload()
	return payload
}

func (b *routineDeclarationBody) payload() (*sqltype.NodeTreePayload, error) {
	if b == nil || b.capture == nil {
		return nil, nil
	}
	return b.capture()
}

// RemapRoutineDeclaration is an operation-owned typed ownership transfer. The
// mapper is borrowed during construction only, never retained or measured.
func RemapRoutineDeclaration(ctx context.Context, tree sqltype.StructuralTree, mapper sqltype.NodeTreeRemapper) (sqltype.StructuralTree, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	body, ok := tree.(*routineDeclarationBody)
	if !ok || body == nil {
		return nil, fmt.Errorf("stuntgres: foreign declaration remap")
	}
	payload, err := body.payload()
	if err != nil || payload == nil {
		// A canonical syntax prototype is not a published exact owner.
		return tree, err
	}
	next, err := mapper.Remap(ctx, payload)
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if next == payload {
		return tree, nil
	}
	return DeferRoutineDeclaration(body.canonical, func() (*sqltype.NodeTreePayload, error) { return next, nil })
}

// EarthDeclarationCubeSchema reads placement from the private parsed owner.
// It grants no lookup or execution authority and never exposes mutable syntax.
// Callers must independently establish the sealed released declaration identity.
func EarthDeclarationCubeSchema(tree sqltype.StructuralTree, op sqltype.EarthOperation) (string, error) {
	invalid := func() (string, error) { return "", fmt.Errorf("stuntgres: invalid Earth declaration placement") }
	body, ok := tree.(*routineDeclarationBody)
	if !ok || body == nil || len(body.statements) != 1 {
		return invalid()
	}
	query, ok := body.statements[0].(*parser.Select)
	if !ok || len(query.Targets) != 1 || query.From != nil || query.Values != nil || len(query.With) != 0 || query.Where != nil || query.Set != nil {
		return invalid()
	}
	if op == sqltype.EarthDistance || op == sqltype.EarthBox {
		// RETURN belongs to the declaration recipe. Its readonly expression
		// syntax is deliberately parsed as SELECT, not a user routine RETURN.
		if !body.recipe.Return ||
			query.GroupBy != nil ||
			query.Having != nil ||
			len(query.Windows) != 0 ||
			query.Order != nil ||
			query.Into != nil ||
			len(query.Locking) != 0 ||
			query.Bounds != nil ||
			query.Distinct != nil {
			return invalid()
		}
		return earthQueryDeclarationCubeSchema(query.Targets[0], op)
	}
	name, count := "cube_ll_coord", 0
	switch op {
	case sqltype.EarthLL:
		if _, ok := query.Targets[0].(parser.CastExpr); !ok {
			return invalid()
		}
		name, count = "cube", 3
	case sqltype.EarthLatitude:
		c, ok := query.Targets[0].(parser.CaseExpr)
		if !ok || c.Test != nil || len(c.Arms) != 2 || c.Else == nil {
			return invalid()
		}
		count = 3
	case sqltype.EarthLongitude:
		call, ok := query.Targets[0].(parser.FunctionExpr)
		if !ok || len(call.Name.Parts) != 1 || call.Name.Parts[0].Text != "degrees" || len(call.Args) != 1 {
			return invalid()
		}
		count = 2
	default:
		return invalid()
	}
	schema, calls, valid := "", 0, true
	var visit func(parser.Expr)
	visit = func(value parser.Expr) {
		if !valid {
			return
		}
		switch call := value.(type) {
		case parser.FunctionExpr:
			parts := call.Name.Parts
			if len(parts) == 0 {
				valid = false
				return
			}
			last := parts[len(parts)-1].Text
			if last == "cube" || last == "cube_ll_coord" {
				arity := 2
				if name == "cube" && calls == 2 {
					arity = 1
				}
				if last != name || len(parts) != 2 || parts[0].Text == "" || len(call.Args) != arity || call.ProcedureCall || call.Variadic || len(call.ArgNames) != 0 {
					valid = false
					return
				}
				if calls != 0 && schema != parts[0].Text {
					valid = false
					return
				}
				schema = parts[0].Text
				calls++
			} else {
				allowed := false
				switch op {
				case sqltype.EarthLL:
					allowed = last == "earth" || last == "cos" || last == "sin" || last == "radians"
				case sqltype.EarthLatitude:
					allowed = last == "earth" || last == "degrees" || last == "asin"
				case sqltype.EarthLongitude:
					allowed = last == "degrees" || last == "atan2"
				}
				if len(parts) != 1 || !allowed {
					valid = false
					return
				}
			}
			for _, arg := range call.Args {
				visit(arg)
			}
		case parser.CastExpr:
			visit(call.Child)
		case parser.OperatorExpr:
			if len(call.Name.Parts) != 1 || len(call.Args) != 2 {
				valid = false
				return
			}
			switch call.Name.Parts[0].Text {
			case "*", "/", "<", ">":
				for _, arg := range call.Args {
					visit(arg)
				}
			default:
				valid = false
			}
		case parser.CaseExpr:
			if op != sqltype.EarthLatitude || call.Test != nil || len(call.Arms) != 2 || call.Else == nil {
				valid = false
				return
			}
			for _, arm := range call.Arms {
				visit(arm.Condition)
				visit(arm.Result)
			}
			visit(call.Else)
		case parser.ParameterExpr:
			valid = call.Number == 1 || op == sqltype.EarthLL && call.Number == 2
		case parser.LiteralExpr:
		default:
			valid = false
		}
	}
	visit(query.Targets[0])
	if !valid || calls != count {
		return invalid()
	}
	return schema, nil
}

func earthQueryDeclarationCubeSchema(value parser.Expr, op sqltype.EarthOperation) (string, error) {
	invalid := func() (string, error) { return "", fmt.Errorf("stuntgres: invalid Earth query declaration placement") }
	call := func(value parser.Expr, name string, arity, qualification int) (parser.FunctionExpr, bool) {
		f, ok := value.(parser.FunctionExpr)
		return f, ok &&
			len(f.Name.Parts) == qualification &&
			f.Name.Parts[qualification-1].Text == name &&
			len(f.Args) == arity &&
			!f.ProcedureCall &&
			!f.Variadic &&
			!f.Star &&
			!f.Distinct &&
			!f.All &&
			len(f.Order) == 0 &&
			f.Filter == nil &&
			!f.Within &&
			f.Window == nil &&
			len(f.ArgNames) == 0 &&
			len(f.ColumnDefinitions) == 0
	}
	parameter := func(value parser.Expr, number int) bool {
		p, ok := value.(parser.ParameterExpr)
		return ok && p.Number == number
	}
	var cube parser.FunctionExpr
	var ok bool
	if op == sqltype.EarthDistance {
		outer, valid := call(value, "sec_to_gc", 1, 1)
		if !valid {
			return invalid()
		}
		cube, ok = call(outer.Args[0], "cube_distance", 2, 2)
		if !ok || !parameter(cube.Args[0], 1) || !parameter(cube.Args[1], 2) {
			return invalid()
		}
	} else {
		cube, ok = call(value, "cube_enlarge", 3, 2)
		if !ok || !parameter(cube.Args[0], 1) {
			return invalid()
		}
		helper, valid := call(cube.Args[1], "gc_to_sec", 1, 1)
		dimension, literal := cube.Args[2].(parser.LiteralExpr)
		if !valid || !parameter(helper.Args[0], 2) || !literal || dimension.Value.Kind != parser.IntegerValue || dimension.Value.Integer != 3 {
			return invalid()
		}
	}
	if cube.Name.Parts[0].Text == "" {
		return invalid()
	}
	return cube.Name.Parts[0].Text, nil
}

func (b *routineDeclarationBody) StructuralOutput(ctx context.Context) (string, error) {
	var out strings.Builder
	out.WriteString("{RoutineDeclarationBody")
	for _, statement := range b.statements {
		out.WriteByte(' ')
		if err := parser.AppendStructuralSyntax(ctx, &out, statement); err != nil {
			return "", err
		}
	}
	out.WriteByte('}')
	return out.String(), nil
}
