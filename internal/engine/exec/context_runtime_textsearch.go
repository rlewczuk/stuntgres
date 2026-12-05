package exec

import (
	"fmt"
	"stuntgres/internal/engine/extension"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/engine/routine"
	"stuntgres/internal/sqltype"
)

// EvalInstalledText checks the captured provider, then runs the kernel.
func (r installedRuntime) EvalInstalledText(n plan.InstalledTextExpr) (sqltype.Value, error) {
	c := r.c
	if err := EvaluationContext(c); err != nil {
		return sqltype.Value{}, err
	}
	if !preparation.ValidInstalledText(n) {
		return sqltype.Value{}, fmt.Errorf("stuntgres: invalid installed function expression")
	}
	if n.Function == "unaccent" {
		reference, err := c.validateUnaccent(n)
		if err != nil {
			return sqltype.Value{}, err
		}
		var dictionary sqltype.Value
		if n.Dictionary != nil {
			var err error
			dictionary, err = n.Dictionary.Eval(c)
			if err != nil {
				return sqltype.Value{}, err
			}
		}
		value, err := n.Arg.Eval(c)
		if err != nil {
			return sqltype.Value{}, err
		}
		if value.IsNull() || n.Dictionary != nil && dictionary.IsNull() {
			return sqltype.Null(n.Usage.Type), nil
		}
		arguments := [2]sqltype.Value{dictionary, value}
		count := 2
		if n.Dictionary == nil {
			arguments[0] = value
			count = 1
		}
		body, err := n.EnterRoutine(c, arguments[:count])
		if err != nil {
			return sqltype.Value{}, err
		}
		defer body.Leave()
		input, err := value.Text()
		if err != nil {
			return sqltype.Value{}, err
		}
		return c.FunctionHost().(interface {
			UnaccentText(ids.ObjectRef, sqltype.Value, string, *sqltype.Descriptor) (sqltype.Value, error)
		}).UnaccentText(reference, dictionary, input, n.Usage.Type)
	}
	return n.InstalledText.Eval(c)
}

// A captured shape is not current statement authority, including on NULL calls.
func (c *Context) validateUnaccent(n plan.InstalledTextExpr) (ids.ObjectRef, error) {
	if c.LiveHost() == nil {
		return ids.ObjectRef{}, fmt.Errorf("stuntgres: unaccent lacks statement authority")
	}
	view := preparation.DomainCatalog(c)
	if !preparation.StoredReferenceValid(view, c.RoutineConsumer, n.Ref) {
		return ids.ObjectRef{}, fmt.Errorf("stuntgres: invalid installed unaccent reference")
	}
	current, err := routine.ValidateStoredRoutineDescriptor(view, n.Procedure)
	if err != nil {
		return ids.ObjectRef{}, err
	}
	if _, err := extension.ProcedureSymbol(view, current); err != nil {
		return ids.ObjectRef{}, err
	}
	text, ok := view.LookupType(sqltype.Text)
	if !ok || n.Arg.ResultUsage().Type != text || n.Usage.Type != text {
		return ids.ObjectRef{}, fmt.Errorf("stuntgres: invalid installed unaccent types")
	}
	if n.Dictionary != nil {
		dictionary, ok := view.LookupType(sqltype.Regdictionary)
		if !ok || n.Dictionary.ResultUsage().Type != dictionary {
			return ids.ObjectRef{}, fmt.Errorf("stuntgres: invalid installed unaccent dictionary type")
		}
	}
	// The kernel consumes a current reference only after the original stored
	// manifest has proved its contextual lifetime. Never rewrite the carrier.
	return view.Domain().Ref(view.Epoch(), current.Address()), nil
}
