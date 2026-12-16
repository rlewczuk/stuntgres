package exec

import (
	"context"
	"fmt"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/sqlstate"
	"stuntgres/internal/sqltype"
)

// ExtensionPathsRuntime evaluates the extension update paths snapshot,
// implemented by core's statementHost.
type ExtensionPathsRuntime interface {
	OpenExtensionPaths(ctx context.Context, n plan.ExtensionPathsExpr, name string) ([]sqltype.Value, error)
}

// OpenExtensionPaths lists every ordered version pair of the named extension
// with its update path (NULL when no path exists).
func (r installedRuntime) OpenExtensionPaths(n plan.ExtensionPathsExpr) ([]sqltype.Value, error) {
	c := r.c
	if err := EvaluationContext(c); err != nil {
		return nil, err
	}
	if err := n.Validate(); err != nil {
		return nil, err
	}
	value, err := n.Arg.Eval(c)
	if err != nil {
		return nil, err
	}
	if value.IsNull() {
		return nil, nil
	}
	name, err := value.Text()
	if err != nil {
		return nil, err
	}
	if detail := catalog.ExtensionNameDetail(name, false); detail != "" {
		return nil, &sqlstate.Error{
			Severity:            "ERROR",
			SeverityUnlocalized: "ERROR",
			Code:                "22023",
			Message:             fmt.Sprintf(`invalid extension name: "%s"`, name),
			Detail:              detail,
		}
	}
	host, ok := c.LiveHost().(ExtensionPathsRuntime)
	if !ok {
		return nil, fmt.Errorf("stuntgres: missing extension paths snapshot")
	}
	return host.OpenExtensionPaths(c.Context, n, name)
}

func (r installedRuntime) OpenDblinkGetPkey(n plan.InstalledDblinkGetPkeyExpr) (expr.SourceCursor, error) {
	c := r.c
	if err := EvaluationContext(c); err != nil {
		return expr.SourceCursor{}, err
	}
	host, ok := c.LiveHost().(DblinkRuntime)
	if !ok {
		return expr.SourceCursor{}, fmt.Errorf("stuntgres: dblink_get_pkey lacks statement scope")
	}
	if err := host.ValidateDblinkGetPkey(n); err != nil {
		return expr.SourceCursor{}, err
	}
	value, err := n.Arg.Eval(c)
	if err != nil {
		return expr.SourceCursor{}, err
	}
	if value.IsNull() {
		return expr.OwnedSource(n.Usage.Type, nil), nil
	}
	return expr.NewSourceCursor(expr.SourceCursor{Type: n.Usage.Type, Value: value, Position: -1, Advance: nextDblinkPkeySource}), nil
}
