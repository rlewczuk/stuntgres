package exec

import (
	"fmt"
	"stuntgres/internal/engine/extension"
	"stuntgres/internal/engine/functions"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/fts"
	"stuntgres/internal/sqltype"
)

// EvalInstalledText checks the captured provider, then runs the kernel.
func (c *Context) EvalInstalledText(n plan.InstalledTextExpr) (sqltype.Value, error) {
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
		return c.LiveHost().TextSearch().UnaccentText(reference, dictionary, input, n.Usage.Type)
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
	current, err := ValidateStoredRoutineDescriptor(view, n.Procedure)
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

var _ functions.FTSQueryRuntime = (*Context)(nil)

func (c *Context) RewriteQuerySQL(query sqltype.Value, text string, result *sqltype.Descriptor) (sqltype.Value, error) {
	host := c.LiveHost()
	if host == nil {
		return sqltype.Value{}, fmt.Errorf("stuntgres: ts_rewrite lacks statement authority")
	}
	return host.TextSearch().RewriteQuerySQL(query, text, result)
}

var _ functions.DictionaryRuntime = (*Context)(nil)

func (c *Context) LexizeDictionary(dictionary sqltype.Value, text string, result *sqltype.Descriptor) (sqltype.Value, error) {
	host := c.LiveHost()
	if host == nil {
		return sqltype.Value{}, fmt.Errorf("stuntgres: ts_lexize lacks statement authority")
	}
	return host.TextSearch().LexizeDictionary(dictionary, text, result)
}

var _ functions.FTSConversionRuntime = (*Context)(nil)

func (c *Context) ConvertTextSearch(kind fts.ConversionKind, explicit bool, configuration sqltype.Value, text string, result *sqltype.Descriptor) (sqltype.Value, error) {
	host := c.LiveHost()
	if host == nil {
		return sqltype.Value{}, fmt.Errorf("stuntgres: text search conversion lacks statement authority")
	}
	return host.TextSearch().ConvertTextSearch(c.Context, kind, explicit, configuration, text, result)
}

func (c *Context) ConvertJSONTextSearch(explicit bool, configuration, document, filter sqltype.Value, filtered bool, result *sqltype.Descriptor) (sqltype.Value, error) {
	host := c.LiveHost()
	if host == nil {
		return sqltype.Value{}, fmt.Errorf("stuntgres: JSON text search conversion lacks statement authority")
	}
	return host.TextSearch().ConvertJSONTextSearch(c.Context, explicit, configuration, document, filter, filtered, result)
}

func (c *Context) CurrentTextSearchConfig(result *sqltype.Descriptor) (sqltype.Value, error) {
	host := c.LiveHost()
	if host == nil {
		return sqltype.Value{}, fmt.Errorf("stuntgres: current text search configuration lacks statement authority")
	}
	return host.TextSearch().CurrentTextSearchConfig(c.Context, result)
}

var _ functions.FTSHeadlineRuntime = (*Context)(nil)

func (c *Context) HeadlineTextSearch(explicit bool, configuration, document, query, options sqltype.Value, result *sqltype.Descriptor) (sqltype.Value, error) {
	host := c.LiveHost()
	if host == nil {
		return sqltype.Value{}, fmt.Errorf("stuntgres: headline lacks statement authority")
	}
	return host.TextSearch().HeadlineTextSearch(c.Context, explicit, configuration, document, query, options, result)
}
