package functions

import (
	"fmt"

	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqltype"
)

type AutoprewarmKind uint8

const (
	AutoprewarmStart AutoprewarmKind = iota + 1
	AutoprewarmDump
)

func (k AutoprewarmKind) resultType() sqltype.ID {
	switch k {
	case AutoprewarmStart:
		return sqltype.Void
	case AutoprewarmDump:
		return sqltype.Int8
	default:
		return 0
	}
}

// Autoprewarm is a zero-input scalar bound to one sealed pg_prewarm declaration.
type Autoprewarm struct {
	expr.Info
	Kind   AutoprewarmKind
	result *sqltype.Descriptor // Sealed binding generation; only catalog retagging can replace it.
}

var autoprewarmProperties = expr.Properties{Volatility: expr.Volatile, StageDependent: true}

func bindAutoprewarm(b Binder, raw parser.FunctionExpr) (expr.Expr, error) {
	if err := ValidateCallSyntax(b, raw); err != nil {
		return nil, err
	}
	routine, err := b.InstalledRoutine(raw.Name, PgPrewarmExtension, "")
	if err != nil {
		return nil, err
	}
	if routine == nil || raw.ResolutionOnly || raw.Variadic || len(raw.Args) != 0 {
		names, err := argumentTypeNames(b, raw)
		if err != nil {
			return nil, err
		}
		return nil, b.SignatureError(raw.Name, raw.Pos, names)
	}
	declaration, ok := routine.(interface {
		AutoprewarmDeclaration() (AutoprewarmKind, error)
	})
	if !ok {
		return nil, fmt.Errorf("stuntgres: missing autoprewarm declaration")
	}
	kind, err := declaration.AutoprewarmDeclaration()
	if err != nil {
		return nil, err
	}
	if err := CallDecorationError(raw); err != nil {
		return nil, err
	}
	if raw.Star {
		name := qualifiedName(raw.Name)
		return nil, expr.ErrorAt("42809", name+"(*) specified, but "+name+" is not an aggregate function", raw.Pos)
	}
	result := b.Type(kind.resultType())
	return routine.Attach(Autoprewarm{Info: b.Info(result.Usage(), raw.Pos, autoprewarmProperties), Kind: kind, result: result})
}

func (Autoprewarm) Eval(expr.Context) (sqltype.Value, error) {
	return sqltype.Value{}, fmt.Errorf("stuntgres: autoprewarm requires installed invocation authority")
}

func (n Autoprewarm) ValidateShape() error {
	id, typ := n.Kind.resultType(), n.Usage.Type
	if id == 0 || typ != n.result || !typ.IsBuiltin() || typ.ID() != id || n.Usage != typ.Usage() ||
		n.Property != autoprewarmProperties || n.UnknownNull || n.RegclassRef != (ids.ObjectRef{}) ||
		n.CollationConflict || n.CollationExplicit != (parser.Position{}) ||
		n.CollationLeft != (sqltype.CollationRef{}) || n.CollationRight != (sqltype.CollationRef{}) ||
		n.CollationConflictPos != (parser.Position{}) {
		return fmt.Errorf("stuntgres: invalid autoprewarm expression shape")
	}
	return nil
}

func (Autoprewarm) Children() []expr.Expr { return nil }

func (n Autoprewarm) Rebuild(info expr.Info, children []expr.Expr) (expr.Expr, error) {
	if len(children) != 0 {
		return nil, fmt.Errorf("stuntgres: autoprewarm takes no arguments")
	}
	if err := n.ValidateShape(); err != nil {
		return nil, err
	}
	n.Info = info
	if err := n.ValidateShape(); err != nil {
		return nil, err
	}
	return n, nil
}

// RetagInfo applies the destination generation of an already well-formed
// binding. The installed wrapper still has to authenticate that destination.
func (n Autoprewarm) RetagInfo(info expr.Info) (Autoprewarm, error) {
	if err := n.ValidateShape(); err != nil {
		return Autoprewarm{}, err
	}
	n.Info, n.result = info, info.Usage.Type
	return n, n.ValidateShape()
}

func (Autoprewarm) IntrinsicVolatility() expr.Volatility { return expr.Volatile }
func (Autoprewarm) PlanningFold() expr.Fold              { return expr.FoldNever }
func (Autoprewarm) PreflightFold() expr.Preflight        { return expr.PreflightChildren }
func (Autoprewarm) StrictNull() expr.Strict              { return expr.StrictAfterBare }
func (Autoprewarm) SourceAllowed() (bool, bool)          { return true, false }

func (Autoprewarm) Written(kind expr.WrittenKind) (expr.WrittenOperands, bool, error) {
	return expr.WrittenOperands{}, kind == expr.WrittenFunction, nil
}

func (n Autoprewarm) JumbleFields(s expr.StatementFields) {
	s.JumbleText("functions.Autoprewarm")
	s.JumbleUint64(uint64(n.Kind))
}
