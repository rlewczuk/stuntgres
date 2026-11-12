package exec

import (
	"errors"
	"fmt"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/functions"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/sqlstate"
	"stuntgres/internal/sqltype"
)

func (c *Context) InvokeIsnWeak(on, set bool, result *sqltype.Descriptor) (sqltype.Value, error) {
	host := c.LiveHost()
	if host == nil {
		return sqltype.Value{}, errors.New("stuntgres: ISN weak call lacks statement authority")
	}
	return host.InvokeIsnWeak(on, set, result)
}

func (c *Context) GenericFileList(kind functions.GenericFileListKind, dirname string) error {
	host := c.LiveHost()
	if host == nil {
		return fmt.Errorf("stuntgres: missing generic file listing host")
	}
	return host.Contrib().GenericFileList(kind, dirname)
}

func (c *Context) GenericFileRead(kind functions.GenericFileReadKind, filename string, length int64, hasLength bool) error {
	host := c.LiveHost()
	if host == nil {
		return fmt.Errorf("stuntgres: missing generic file read host")
	}
	return host.Contrib().GenericFileRead(kind, filename, length, hasLength)
}

func (c *Context) GenericFileTmpdir(oid uint32) error {
	host := c.LiveHost()
	if host == nil {
		return fmt.Errorf("stuntgres: missing temporary file listing host")
	}
	return host.Contrib().GenericFileTmpdir(oid)
}

// OpenExtensionPaths lists every ordered version pair of the named extension
// with its update path (NULL when no path exists).
func (c *Context) OpenExtensionPaths(n plan.ExtensionPathsExpr) ([]sqltype.Value, error) {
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
		return nil, &sqlstate.Error{Severity: "ERROR", SeverityUnlocalized: "ERROR", Code: "22023", Message: fmt.Sprintf(`invalid extension name: "%s"`, name), Detail: detail}
	}
	host := c.LiveHost()
	if host == nil {
		return nil, fmt.Errorf("stuntgres: missing extension paths snapshot")
	}
	return host.OpenExtensionPaths(c, n, name)
}

func (c *Context) Pgrowlocks(name string, result *sqltype.Descriptor) ([]sqltype.Value, error) {
	if err := EvaluationContext(c); err != nil {
		return nil, err
	}
	host := c.LiveHost()
	if host == nil {
		return nil, fmt.Errorf("stuntgres: pgrowlocks lacks statement scope")
	}
	return host.Contrib().Pgrowlocks(name, result)
}

func (c *Context) OpenPgrowlocks(n plan.InstalledPgrowlocksExpr) (expr.SourceCursor, error) {
	if err := EvaluationContext(c); err != nil {
		return expr.SourceCursor{}, err
	}
	host := c.LiveHost()
	if host == nil {
		return expr.SourceCursor{}, fmt.Errorf("stuntgres: pgrowlocks lacks statement scope")
	}
	if err := host.Contrib().ValidatePgrowlocks(n); err != nil {
		return expr.SourceCursor{}, err
	}
	return n.Pgrowlocks.OpenSource(c)
}

func (c *Context) OpenDblinkGetPkey(n plan.InstalledDblinkGetPkeyExpr) (expr.SourceCursor, error) {
	if err := EvaluationContext(c); err != nil {
		return expr.SourceCursor{}, err
	}
	host := c.LiveHost()
	if host == nil {
		return expr.SourceCursor{}, fmt.Errorf("stuntgres: dblink_get_pkey lacks statement scope")
	}
	if err := host.Contrib().ValidateDblinkGetPkey(n); err != nil {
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

func (c *Context) OpenPgpArmorHeaders(n plan.InstalledPgpArmorHeadersExpr) (expr.SourceCursor, error) {
	if err := EvaluationContext(c); err != nil {
		return expr.SourceCursor{}, err
	}
	host := c.LiveHost()
	if host == nil {
		return expr.SourceCursor{}, fmt.Errorf("stuntgres: pgp_armor_headers lacks statement scope")
	}
	if err := host.Contrib().ValidatePgpArmorHeaders(n); err != nil {
		return expr.SourceCursor{}, err
	}
	return n.PgpArmorHeaders.OpenSource(c)
}

func (c *Context) OpenTablefuncNormal(n plan.InstalledTablefuncNormalExpr) (expr.SourceCursor, error) {
	if err := EvaluationContext(c); err != nil {
		return expr.SourceCursor{}, err
	}
	host := c.LiveHost()
	if host == nil {
		return expr.SourceCursor{}, fmt.Errorf("stuntgres: normal_rand lacks statement scope")
	}
	if err := host.Contrib().ValidateTablefuncNormal(n); err != nil {
		return expr.SourceCursor{}, err
	}
	return n.TablefuncNormal.OpenSource(c)
}

func (c *Context) OpenConnectby(n plan.InstalledConnectbyExpr) (expr.SourceCursor, error) {
	if err := EvaluationContext(c); err != nil {
		return expr.SourceCursor{}, err
	}
	host := c.LiveHost()
	if host == nil {
		return expr.SourceCursor{}, fmt.Errorf("stuntgres: connectby lacks statement scope")
	}
	if err := host.Contrib().ValidateConnectby(n); err != nil {
		return expr.SourceCursor{}, err
	}
	return n.Connectby.OpenSource(c)
}
func (c *Context) Connectby(request functions.ConnectbyRequest) ([]sqltype.Value, error) {
	if err := EvaluationContext(c); err != nil {
		return nil, err
	}
	host := c.LiveHost()
	if host == nil {
		return nil, fmt.Errorf("stuntgres: connectby lacks statement scope")
	}
	request.Input, request.Output = c.FunctionJSONBRecordInput(), c.FunctionOutput()
	return host.Contrib().Connectby(request)
}

func (c *Context) TablefuncCrosstab(text, categories string, hash bool, result *sqltype.Descriptor) ([]sqltype.Value, error) {
	if err := EvaluationContext(c); err != nil {
		return nil, err
	}
	host := c.LiveHost()
	if host == nil {
		return nil, fmt.Errorf("stuntgres: crosstab lacks statement scope")
	}
	return host.Contrib().TablefuncCrosstab(text, categories, hash, result)
}

func (c *Context) OpenTablefuncCrosstab(n plan.InstalledTablefuncCrosstabExpr) (expr.SourceCursor, error) {
	if err := EvaluationContext(c); err != nil {
		return expr.SourceCursor{}, err
	}
	host := c.LiveHost()
	if host == nil {
		return expr.SourceCursor{}, fmt.Errorf("stuntgres: crosstab lacks statement scope")
	}
	if err := host.Contrib().ValidateTablefuncCrosstab(n); err != nil {
		return expr.SourceCursor{}, err
	}
	return n.TablefuncCrosstab.OpenSource(c)
}

func (c *Context) VerifyHeapam(args [6]sqltype.Value, result *sqltype.Descriptor) ([]sqltype.Value, error) {
	if err := EvaluationContext(c); err != nil {
		return nil, err
	}
	host := c.LiveHost()
	if host == nil {
		return nil, fmt.Errorf("stuntgres: verify_heapam lacks statement scope")
	}
	return host.Contrib().VerifyHeapam(args, result)
}

func (c *Context) OpenVerifyHeapam(n plan.InstalledVerifyHeapamExpr) (expr.SourceCursor, error) {
	if err := EvaluationContext(c); err != nil {
		return expr.SourceCursor{}, err
	}
	host := c.LiveHost()
	if host == nil {
		return expr.SourceCursor{}, fmt.Errorf("stuntgres: verify_heapam lacks statement scope")
	}
	if err := host.Contrib().ValidateVerifyHeapam(n); err != nil {
		return expr.SourceCursor{}, err
	}
	return n.VerifyHeapam.OpenSource(c)
}
